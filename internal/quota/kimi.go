package quota

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Kimi reads Kimi Code managed-subscription usage from the same /usages
// endpoint the Kimi Code CLI's /usage command consumes.
type Kimi struct {
	Cmd     string
	Home    string // override for tests; default $KIMI_CODE_HOME or ~/.kimi-code
	BaseURL string // override for tests; default env/config/platform
	Client  *http.Client
	TTL     time.Duration

	mu         sync.Mutex
	cached     Snapshot
	cacheKey   [sha256.Size]byte
	cacheUntil time.Time
}

func NewKimi(cmd string) *Kimi { return &Kimi{Cmd: cmd} }

func (p *Kimi) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return defaultCacheTTL
}

var (
	errKimiUnauthorized = errors.New("kimi usage HTTP 401")
	errKimiForbidden    = errors.New("kimi usage HTTP 403")
	errNoKimiWindows    = errors.New("kimi usage had no quota windows")
)

func (p *Kimi) Quota(ctx context.Context) (Snapshot, error) {
	// Serialize cache misses so simultaneous page loads can't race CLI renewal.
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	home, legacy := kimiHome(p.Home)
	token, err := kimiToken(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && p.cacheUntil.IsZero() {
			return Snapshot{}, err // No managed login (e.g. API-key-only).
		}
		return Snapshot{Title: "Kimi Code", Note: "Run kimi login to connect your account.", UpdatedAt: time.Now()}, nil
	}

	// A newly signed-in account must never see a previous account's quota.
	key := sha256.Sum256([]byte(token))
	if key == p.cacheKey && time.Now().Before(p.cacheUntil) {
		return cloneSnapshot(p.cached), nil
	}
	s, err := p.fetch(ctx, home, token)
	if errors.Is(err, errKimiUnauthorized) && !legacy && p.Cmd != "" && ctx.Err() == nil {
		p.refreshLogin(ctx, home)
		if fresh, e := kimiToken(home); e == nil && fresh != token {
			key = sha256.Sum256([]byte(fresh))
			s, err = p.fetch(ctx, home, fresh)
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return Snapshot{}, ctx.Err()
	}
	ttl := p.ttl()
	if err != nil {
		ttl = min(ttl, time.Minute)
		note := "Quota temporarily unavailable. Try again shortly."
		switch {
		case errors.Is(err, errKimiUnauthorized):
			note = "Sign in again with kimi login to view quota."
		case errors.Is(err, errKimiForbidden):
			note = "Your account does not have access to quota details."
		}
		s = Snapshot{Title: "Kimi Code", Note: note, UpdatedAt: time.Now()}
	}
	p.cached, p.cacheKey, p.cacheUntil = cloneSnapshot(s), key, time.Now().Add(ttl)
	return s, nil
}

// Kimi Code 2.x checks its managed login on startup. Let the CLI perform
// renewal under its own lock. Listing an empty directory starts no session
// and sends no prompt. Discard output and only trust a changed credential.
func (p *Kimi) refreshLogin(ctx context.Context, home string) {
	absHome, err := filepath.Abs(home)
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "usher-kimi-quota-*")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.Cmd, "session", "list", "--json", "--limit", "1")
	if cmd.Err == nil && !filepath.IsAbs(cmd.Path) {
		cmd.Path, err = filepath.Abs(cmd.Path)
		if err != nil {
			return
		}
	}
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "KIMI_CODE_HOME="+absHome, "KIMI_DISABLE_TELEMETRY=1")
	_ = cmd.Run()
}

func kimiToken(home string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(home, "credentials", "kimi-code.json"))
	if err != nil {
		return "", err
	}
	var creds struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &creds); err != nil || creds.AccessToken == "" {
		return "", errors.New("kimi credentials unreadable")
	}
	return creds.AccessToken, nil
}

// Only fall back to the legacy CLI if the default Kimi Code home is absent.
// Never start a Kimi Code 2.x CLI in a legacy credentials directory.
func kimiHome(override string) (path string, legacy bool) {
	if override != "" {
		return override, false
	}
	if v := strings.TrimSpace(os.Getenv("KIMI_CODE_HOME")); v != "" {
		return v, false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".kimi-code", false
	}
	current := filepath.Join(home, ".kimi-code")
	if _, err := os.Stat(current); errors.Is(err, os.ErrNotExist) {
		return filepath.Join(home, ".kimi"), true
	}
	return current, false
}

func kimiBaseURL(home, override string) string {
	if override != "" {
		return strings.TrimRight(override, "/")
	}
	if v := strings.TrimSpace(os.Getenv("KIMI_CODE_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if raw, err := os.ReadFile(filepath.Join(home, "config.toml")); err == nil {
		section := ""
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasPrefix(line, "[") {
				section = strings.TrimSpace(strings.Trim(line, "[]"))
				continue
			}
			if strings.Trim(section, `"`) != "providers.managed:kimi-code" &&
				section != `providers."managed:kimi-code"` {
				continue
			}
			kv := strings.SplitN(line, "=", 2)
			if len(kv) == 2 && strings.TrimSpace(kv[0]) == "base_url" {
				v := strings.Trim(strings.TrimSpace(kv[1]), `"'`)
				if v != "" {
					return strings.TrimRight(v, "/")
				}
			}
		}
	}
	return "https://api.kimi.com/coding/v1"
}

func (p *Kimi) fetch(ctx context.Context, home, token string) (Snapshot, error) {
	base := kimiBaseURL(home, p.BaseURL)
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	body, err := kimiGet(ctx, client, base+"/usages", token)
	if err != nil {
		return Snapshot{}, err
	}
	snap, err := parseKimiUsage(body)
	if !errors.Is(err, errNoKimiWindows) {
		return snap, err
	}

	// Free / unentitled accounts can answer {} from /usages. Still show the
	// signed-in plan name rather than silently hiding the provider.
	meBody, err := kimiGet(ctx, client, base+"/me", token)
	if err != nil {
		return Snapshot{}, err
	}
	var me struct {
		LevelName string `json:"user_level_name"`
	}
	if err := json.Unmarshal(meBody, &me); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		Title:     "Kimi Code",
		Plan:      me.LevelName,
		Note:      "No quota data reported",
		UpdatedAt: time.Now(),
	}, nil
}

func kimiGet(ctx context.Context, client *http.Client, url, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kimi-code-cli/2.10.1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	case http.StatusUnauthorized:
		return nil, errKimiUnauthorized
	case http.StatusForbidden:
		return nil, errKimiForbidden
	default:
		return nil, fmt.Errorf("kimi usage HTTP %d", resp.StatusCode)
	}
}

func parseKimiUsage(body []byte) (Snapshot, error) {
	var doc struct {
		Usages map[string]struct {
			UsedRatio json.Number `json:"used_ratio"`
			ResetTime string      `json:"reset_time"`
		} `json:"usages"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Snapshot{}, fmt.Errorf("kimi usage response malformed: %w", err)
	}
	order := []struct {
		key, label string
	}{
		{"limit_5h", "5h"},
		{"limit_7d", "Weekly"},
		{"limit_month_total", "Monthly"},
		{"limit_month_code", "Monthly (Code)"},
	}
	var windows []Window
	for _, it := range order {
		u := doc.Usages[it.key]
		ratio, err := u.UsedRatio.Float64() // Kimi accepts numbers and numeric strings.
		if err != nil {
			continue
		}
		pct := clampPercent(ratio * 100)
		if it.key == "limit_month_code" {
			if _, ok := doc.Usages["limit_month_total"]; ok {
				continue // code share of the monthly total, not a separate allowance
			}
		}
		win := Window{
			ID:          it.key,
			Label:       it.label,
			UsedPercent: pct,
			ResetsAt:    parseQuotaReset(u.ResetTime),
		}
		windows = append(windows, win)
	}
	if len(windows) == 0 {
		return Snapshot{}, errNoKimiWindows
	}
	return Snapshot{
		Title:     "Kimi Code",
		Windows:   windows,
		UpdatedAt: time.Now(),
	}, nil
}
