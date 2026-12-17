package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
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

	mu       sync.Mutex
	cached   *Snapshot
	cachedAt time.Time
}

func NewKimi(cmd string) *Kimi { return &Kimi{Cmd: cmd} }

func (p *Kimi) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return defaultCacheTTL
}

func (p *Kimi) Quota(ctx context.Context) (Snapshot, error) {
	p.mu.Lock()
	if p.cached != nil && time.Since(p.cachedAt) < p.ttl() {
		s := cloneSnapshot(*p.cached)
		p.mu.Unlock()
		return s, nil
	}
	p.mu.Unlock()

	s, err := p.fetch(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	p.mu.Lock()
	cp := cloneSnapshot(s)
	p.cached = &cp
	p.cachedAt = time.Now()
	p.mu.Unlock()
	return s, nil
}

type kimiCredentials struct {
	AccessToken string `json:"access_token"`
	ExpiresAt   int64  `json:"expires_at"`
}

func kimiHome(override string) string {
	if override != "" {
		return override
	}
	if v := strings.TrimSpace(os.Getenv("KIMI_CODE_HOME")); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".kimi-code")
	}
	return ".kimi-code"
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

func (p *Kimi) fetch(ctx context.Context) (Snapshot, error) {
	home := kimiHome(p.Home)
	raw, err := os.ReadFile(filepath.Join(home, "credentials", "kimi-code.json"))
	if err != nil {
		// Older kimi-cli layouts used ~/.kimi.
		if p.Home == "" {
			if userHome, herr := os.UserHomeDir(); herr == nil {
				alt := filepath.Join(userHome, ".kimi", "credentials", "kimi-code.json")
				if b, aerr := os.ReadFile(alt); aerr == nil {
					home = filepath.Join(userHome, ".kimi")
					raw, err = b, nil
				}
			}
		}
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("kimi credentials unavailable: %w", err)
	}
	var creds kimiCredentials
	if err := json.Unmarshal(raw, &creds); err != nil || creds.AccessToken == "" {
		return Snapshot{}, fmt.Errorf("kimi credentials unreadable")
	}
	base := kimiBaseURL(home, p.BaseURL)
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	body, err := kimiGet(ctx, client, base+"/usages", creds.AccessToken)
	if err != nil {
		return Snapshot{}, err
	}
	snap, err := parseKimiUsage(body)
	if err == nil {
		return snap, nil
	}

	// Free / unentitled accounts can answer {} from /usages. Still show the
	// signed-in plan name rather than silently hiding the provider.
	if meBody, merr := kimiGet(ctx, client, base+"/me", creds.AccessToken); merr == nil {
		var me struct {
			LevelName string `json:"user_level_name"`
			Nickname  string `json:"nickname"`
		}
		if json.Unmarshal(meBody, &me) == nil && me.LevelName != "" {
			return Snapshot{
				Title:     "Kimi Code",
				Plan:      me.LevelName,
				Note:      "No quota data reported",
				UpdatedAt: time.Now(),
			}, nil
		}
	}
	return Snapshot{}, err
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kimi usage HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func parseKimiUsage(body []byte) (Snapshot, error) {
	var doc struct {
		Usages map[string]struct {
			UsedRatio *float64 `json:"used_ratio"`
			ResetTime string   `json:"reset_time"`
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
		u, ok := doc.Usages[it.key]
		if !ok || u.UsedRatio == nil {
			continue
		}
		pct := clampPercent(*u.UsedRatio * 100)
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
		return Snapshot{}, fmt.Errorf("kimi usage had no quota windows")
	}
	return Snapshot{
		Title:     "Kimi Code",
		Windows:   windows,
		UpdatedAt: time.Now(),
	}, nil
}
