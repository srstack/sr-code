package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Agy reads Antigravity CLI's structured quota from `agy usage --json`.
type Agy struct {
	Cmd string
	TTL time.Duration

	mu       sync.Mutex
	cached   *Snapshot
	cachedAt time.Time
}

func NewAgy(cmd string) *Agy { return &Agy{Cmd: cmd} }

func (p *Agy) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return defaultCacheTTL
}

func (p *Agy) Quota(ctx context.Context) (Snapshot, error) {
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

func (p *Agy) fetch(ctx context.Context) (Snapshot, error) {
	if p.Cmd == "" {
		return Snapshot{}, fmt.Errorf("agy binary unavailable")
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, p.Cmd, "usage", "--json").Output()
	if err != nil {
		return Snapshot{}, err
	}
	return parseAgyUsage(out)
}

type agyUsageDoc struct {
	Command struct {
		Data struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID                string   `json:"id"`
					Name              string   `json:"name"`
					Window            string   `json:"window"`
					ResetTime         string   `json:"reset_time"`
					RemainingFraction *float64 `json:"remaining_fraction"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func parseAgyUsage(raw []byte) (Snapshot, error) {
	var doc agyUsageDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Snapshot{}, fmt.Errorf("agy usage json: %w", err)
	}
	var windows []Window
	for _, g := range doc.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.RemainingFraction == nil {
				continue
			}
			remaining := *b.RemainingFraction
			usedPct := 0.0
			if remaining <= 1 {
				usedPct = (1 - remaining) * 100
			} else {
				usedPct = remaining
			}
			label := strings.TrimSpace(g.Name)
			if b.Window != "" {
				win := strings.ToUpper(b.Window[:1]) + b.Window[1:]
				if label != "" {
					label += " · " + win
				} else {
					label = win
				}
			} else if b.Name != "" {
				if label != "" {
					label += " · " + b.Name
				} else {
					label = b.Name
				}
			}
			win := Window{
				ID:          b.ID,
				Label:       label,
				UsedPercent: clampPercent(usedPct),
				ResetsAt:    parseQuotaReset(b.ResetTime),
			}
			remainPct := 100 - usedPct
			if remainPct < 0 {
				remainPct = 0
			}
			win.Used = floatPtr(usedPct)
			win.Limit = floatPtr(100)
			win.Remaining = floatPtr(remainPct)
			win.Unit = "%"
			windows = append(windows, win)
		}
	}
	if len(windows) == 0 {
		return Snapshot{}, fmt.Errorf("agy usage had no quota buckets")
	}
	return Snapshot{
		Title:     "Antigravity",
		Plan:      "Gemini",
		Windows:   windows,
		UpdatedAt: time.Now(),
	}, nil
}
