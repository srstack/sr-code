package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DeepSeek reads the DeepSeek API account balance used by dsh's
// `deepseek-official` provider. Credential lookup follows dsh's own
// credentials-local precedence: the stored file wins, then the launch
// environment, then the project .env, then $DSH_HOME/.env.
type DeepSeek struct {
	Home       string // override for tests; default $DSH_HOME or ~/.dsh
	ProjectDir string // dsh project working directory (for .env lookup)
	BaseURL    string // override for tests; default $DEEPSEEK_BASE_URL or api.deepseek.com
	Client     *http.Client
	TTL        time.Duration

	mu       sync.Mutex
	cached   *Snapshot
	cachedAt time.Time
}

func NewDeepSeek(projectDir string) *DeepSeek {
	return &DeepSeek{ProjectDir: projectDir}
}

func (p *DeepSeek) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return defaultCacheTTL
}

func (p *DeepSeek) Quota(ctx context.Context) (Snapshot, error) {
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

func dshHome(override string) string {
	if override != "" {
		return override
	}
	if v := strings.TrimSpace(os.Getenv("DSH_HOME")); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".dsh")
	}
	return ".dsh"
}

func (p *DeepSeek) apiKey() string {
	home := dshHome(p.Home)
	if v := credentialsRefValue(filepath.Join(home, ".credentials.yaml"), "DEEPSEEK_API_KEY"); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")); v != "" {
		return v
	}
	var paths []string
	if p.ProjectDir != "" {
		paths = append(paths, filepath.Join(p.ProjectDir, ".env"))
	}
	paths = append(paths, filepath.Join(home, ".env"))
	for _, path := range paths {
		if v := dotenvValue(path, "DEEPSEEK_API_KEY"); v != "" {
			return v
		}
	}
	return ""
}

func yamlScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

// credentialsRefValue reads one entry under `refs:` in dsh's credentials
// YAML without pulling in a YAML dependency. Values are plain scalars in the
// store's generated format.
func credentialsRefValue(path, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	inRefs := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "refs:") {
			inRefs = true
			continue
		}
		if inRefs {
			if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			if !strings.HasPrefix(line, " ") {
				break // next top-level section
			}
			if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") {
				kv := strings.SplitN(strings.TrimSpace(line), ":", 2)
				if len(kv) == 2 && strings.TrimSpace(kv[0]) == name {
					return yamlScalar(kv[1])
				}
			}
		}
	}
	return ""
}

func dotenvValue(path, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 || strings.TrimSpace(kv[0]) != name {
			continue
		}
		val := strings.TrimSpace(kv[1])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		} else if i := strings.Index(val, " #"); i >= 0 {
			val = strings.TrimSpace(val[:i])
		}
		return val
	}
	return ""
}

func deepseekBaseURL(override string) string {
	if override != "" {
		return strings.TrimRight(override, "/")
	}
	if v := strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.deepseek.com"
}

func (p *DeepSeek) fetch(ctx context.Context) (Snapshot, error) {
	key := p.apiKey()
	if key == "" {
		return Snapshot{}, fmt.Errorf("deepseek api key unavailable")
	}
	base := deepseekBaseURL(p.BaseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/user/balance", nil)
	if err != nil {
		return Snapshot{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Snapshot{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Snapshot{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Snapshot{}, fmt.Errorf("deepseek balance HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return parseDeepSeekBalance(body)
}

type deepSeekBalanceInfo struct {
	Currency        string `json:"currency"`
	TotalBalance    string `json:"total_balance"`
	GrantedBalance  string `json:"granted_balance"`
	ToppedUpBalance string `json:"topped_up_balance"`
}

func parseDeepSeekBalance(body []byte) (Snapshot, error) {
	var doc struct {
		IsAvailable  bool                  `json:"is_available"`
		BalanceInfos []deepSeekBalanceInfo `json:"balance_infos"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return Snapshot{}, fmt.Errorf("deepseek balance response malformed: %w", err)
	}
	if len(doc.BalanceInfos) == 0 {
		return Snapshot{}, fmt.Errorf("deepseek balance had no wallets")
	}
	first := doc.BalanceInfos[0]
	total, err := strconv.ParseFloat(strings.TrimSpace(first.TotalBalance), 64)
	if err != nil {
		return Snapshot{}, fmt.Errorf("deepseek total balance unreadable: %w", err)
	}
	extra := &Extra{
		Label:     "Balance",
		Remaining: floatPtr(total),
		Currency:  first.Currency,
	}
	notes := []string{}
	if !doc.IsAvailable {
		notes = append(notes, "account unavailable")
	}
	if first.ToppedUpBalance != "" || first.GrantedBalance != "" {
		note := "Topped up " + first.ToppedUpBalance + " " + first.Currency
		if first.GrantedBalance != "" {
			note += " · Granted " + first.GrantedBalance + " " + first.Currency
		}
		notes = append(notes, note)
	}
	for _, b := range doc.BalanceInfos[1:] {
		notes = append(notes, "Also "+b.TotalBalance+" "+b.Currency)
	}
	return Snapshot{
		Title:     "DeepSeek Harness",
		Plan:      "API key",
		Extra:     extra,
		Note:      strings.Join(notes, " · "),
		UpdatedAt: time.Now(),
	}, nil
}
