package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/appserver"
)

const defaultCacheTTL = 60 * time.Second

// Codex reads ChatGPT account rate limits through the official app-server
// account/rateLimits/read method.
type Codex struct {
	Cmd        string
	ConfigPath string
	TTL        time.Duration

	mu       sync.Mutex
	cached   *Snapshot
	cachedAt time.Time
}

func NewCodex(cmd, configPath string) *Codex {
	return &Codex{Cmd: cmd, ConfigPath: configPath}
}

func (p *Codex) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return defaultCacheTTL
}

func (p *Codex) Quota(ctx context.Context) (Snapshot, error) {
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

func (p *Codex) fetch(ctx context.Context) (Snapshot, error) {
	if p.Cmd == "" {
		return Snapshot{}, fmt.Errorf("codex binary unavailable")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var env []string
	if p.ConfigPath != "" {
		env = []string{"CODEX_HOME=" + filepath.Dir(p.ConfigPath)}
	}
	client := appserver.New(p.Cmd, nil, nil, nil, env, nil)
	defer client.Shutdown()
	res, err := client.RateLimits(cctx)
	if err != nil {
		return Snapshot{}, err
	}
	return codexSnapshot(res)
}

func codexSnapshot(res *appserver.RateLimitsResult) (Snapshot, error) {
	if res == nil {
		return Snapshot{}, fmt.Errorf("no rate limit result")
	}
	rl := res.RateLimits
	if rl == nil {
		if v, ok := res.RateLimitsByLimitID["codex"]; ok {
			rl = &v
		}
	}
	if rl == nil {
		return Snapshot{}, fmt.Errorf("no rate limit bucket")
	}
	var windows []Window
	addWindow := func(id, fallbackLabel string, w *appserver.RateLimitWindow) {
		if w == nil {
			return
		}
		label := rateLimitWindowLabel(w.WindowDurationMins, fallbackLabel)
		win := Window{
			ID:          id,
			Label:       label,
			UsedPercent: clampPercent(w.UsedPercent),
		}
		if w.ResetsAt != nil && *w.ResetsAt > 0 {
			win.ResetsAt = time.Unix(*w.ResetsAt, 0).UTC().Format(time.RFC3339)
		}
		windows = append(windows, win)
	}
	addWindow("primary", "Primary", rl.Primary)
	addWindow("secondary", "Secondary", rl.Secondary)

	var extra *Extra
	if rl.Credits != nil && rl.Credits.HasCredits && !rl.Credits.Unlimited {
		if bal, ok := codexCreditBalance(rl.Credits.Balance); ok {
			extra = &Extra{Label: "Credits", Remaining: floatPtr(bal), Currency: "credits"}
		}
	}
	if len(windows) == 0 && extra == nil {
		return Snapshot{}, fmt.Errorf("no quota windows reported")
	}
	plan := ""
	if rl.PlanType != nil {
		plan = codexPlanName(*rl.PlanType)
	}
	note := ""
	if rl.SpendControlReached {
		note = "Spend control reached"
	} else if rl.RateLimitReachedType != nil && *rl.RateLimitReachedType != "" {
		note = "Limit reached: " + *rl.RateLimitReachedType
	}
	return Snapshot{
		Title:     "Codex",
		Plan:      plan,
		Windows:   windows,
		Extra:     extra,
		Note:      note,
		UpdatedAt: time.Now(),
	}, nil
}

func rateLimitWindowLabel(durationMins *int64, fallback string) string {
	if durationMins == nil || *durationMins <= 0 {
		return fallback
	}
	mins := *durationMins
	switch {
	case mins == 300:
		return "5h"
	case mins == 7*24*60:
		return "Weekly"
	case mins == 24*60:
		return "Daily"
	case mins%60 == 0:
		return fmt.Sprintf("%dh", mins/60)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

func codexPlanName(raw string) string {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "self_serve_")
	s = strings.ReplaceAll(s, "_", " ")
	if s == "" {
		return ""
	}
	words := strings.Fields(s)
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

func codexCreditBalance(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var num float64
	if json.Unmarshal(raw, &num) == nil {
		return num, true
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(str), 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

func clampPercent(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}
