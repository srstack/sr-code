package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kiro reads plan credits through Kiro CLI's own non-interactive /usage
// command. Kiro 3.x treats slash commands in the v3 engine as prompts, so the
// command explicitly selects the v2 engine for this one-shot probe.
type Kiro struct {
	Cmd          string
	SessionsRoot string // kiro sessions root (~/.kiro/sessions); used to remove /usage probe session
	TTL          time.Duration

	mu       sync.Mutex
	cached   *Snapshot
	cachedAt time.Time
}

func NewKiro(cmd, sessionsRoot string) *Kiro {
	return &Kiro{Cmd: cmd, SessionsRoot: sessionsRoot}
}

func (p *Kiro) ttl() time.Duration {
	if p.TTL > 0 {
		return p.TTL
	}
	return defaultCacheTTL
}

func (p *Kiro) Quota(ctx context.Context) (Snapshot, error) {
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

func (p *Kiro) cliSessionsDir() string {
	if p.SessionsRoot != "" {
		return filepath.Join(p.SessionsRoot, "cli")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".kiro", "sessions", "cli")
}

func legacySessionFile(path string) string {
	if strings.HasSuffix(path, ".jsonl") {
		return strings.TrimSuffix(path, ".jsonl") + ".json"
	}
	return path
}

func legacySessionCWD(path string) string {
	raw, err := os.ReadFile(legacySessionFile(path))
	if err != nil {
		return ""
	}
	var meta struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return ""
	}
	return meta.Cwd
}

func (p *Kiro) existingLegacySessions() map[string]bool {
	dir := p.cliSessionsDir()
	ids := map[string]bool{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ids
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			ids[strings.TrimSuffix(e.Name(), ".json")] = true
		}
	}
	return ids
}

// cleanupProbeSessions removes the blank legacy session that Kiro CLI's
// non-interactive /usage command creates. Only newly created sessions whose
// cwd matches our private probe directory are removed, so concurrent user
// sessions are never touched.
func (p *Kiro) cleanupProbeSessions(before map[string]bool, probeDir string) {
	dir := p.cliSessionsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cleanProbe := filepath.Clean(probeDir)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if before[id] {
			continue
		}
		path := filepath.Join(dir, e.Name())
		if filepath.Clean(legacySessionCWD(path)) != cleanProbe {
			continue
		}
		_ = os.Remove(path)
		_ = os.Remove(filepath.Join(dir, id+".jsonl"))
		_ = os.Remove(filepath.Join(dir, id+".history"))
	}
}

func (p *Kiro) fetch(ctx context.Context) (Snapshot, error) {
	if p.Cmd == "" {
		return Snapshot{}, fmt.Errorf("kiro binary unavailable")
	}
	probeDir, err := os.MkdirTemp("", "usher-kiro-quota-")
	if err != nil {
		probeDir = os.TempDir()
	} else {
		defer os.RemoveAll(probeDir)
	}
	before := p.existingLegacySessions()
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, p.Cmd, "chat", "--no-interactive", "--v2", "/usage")
	cmd.Dir = probeDir
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	p.cleanupProbeSessions(before, probeDir)
	if err != nil {
		return Snapshot{}, fmt.Errorf("kiro usage probe: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return parseKiroUsage(string(out))
}

var (
	ansiRE           = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	kiroCreditsRE    = regexp.MustCompile(`Credits\s*\(([0-9]+(?:\.[0-9]+)?)\s+of\s+([0-9]+(?:\.[0-9]+)?)\s+covered in plan\)\s*,?\s*([0-9]+(?:\.[0-9]+)?)%`)
	kiroResetsISO    = regexp.MustCompile(`resets on ([0-9]{4}-[0-9]{2}-[0-9]{2})`)
	kiroResetsShort  = regexp.MustCompile(`resets on ([0-9]{1,2}/[0-9]{1,2})`)
	kiroBonusRE      = regexp.MustCompile(`Bonus credits:\s*([0-9]+(?:\.[0-9]+)?)/([0-9]+(?:\.[0-9]+)?)\s+credits used`)
	kiroCreditsAltRE = regexp.MustCompile(`\(([0-9]+(?:\.[0-9]+)?)\s+of\s+([0-9]+(?:\.[0-9]+)?)\s+covered in plan\)`)
	kiroPctRE        = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)%`)
)

func stripANSI(s string) string { return ansiRE.ReplaceAllString(s, "") }

func parseKiroUsage(raw string) (Snapshot, error) {
	text := stripANSI(raw)
	plan := ""
	resetRaw := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "Estimated Usage") || strings.Contains(line, "Plan:") {
			parts := strings.Split(line, "|")
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if strings.HasPrefix(part, "resets on ") {
					resetRaw = strings.TrimSpace(strings.TrimPrefix(part, "resets on "))
				}
			}
			if len(parts) > 0 {
				plan = strings.TrimSpace(parts[len(parts)-1])
			}
		}
		if m := kiroResetsISO.FindStringSubmatch(line); len(m) > 1 {
			resetRaw = m[1]
		} else if m := kiroResetsShort.FindStringSubmatch(line); len(m) > 1 {
			resetRaw = m[1]
		}
	}

	windows := []Window{}
	if m := kiroCreditsRE.FindStringSubmatch(text); len(m) == 4 {
		used, _ := strconv.ParseFloat(m[1], 64)
		limit, _ := strconv.ParseFloat(m[2], 64)
		pct, _ := strconv.ParseFloat(m[3], 64)
		remaining := limit - used
		if remaining < 0 {
			remaining = 0
		}
		windows = append(windows, Window{
			ID:          "credits",
			Label:       "Monthly credits",
			UsedPercent: clampPercent(pct),
			Used:        floatPtr(used),
			Limit:       floatPtr(limit),
			Remaining:   floatPtr(remaining),
			Unit:        "credits",
			ResetsAt:    parseQuotaReset(resetRaw),
		})
	} else if m := kiroCreditsAltRE.FindStringSubmatch(text); len(m) == 3 {
		used, _ := strconv.ParseFloat(m[1], 64)
		limit, _ := strconv.ParseFloat(m[2], 64)
		pct := 0.0
		if limit > 0 {
			pct = used / limit * 100
		} else if pm := kiroPctRE.FindStringSubmatch(text); len(pm) > 1 {
			pct, _ = strconv.ParseFloat(pm[1], 64)
		}
		remaining := limit - used
		if remaining < 0 {
			remaining = 0
		}
		windows = append(windows, Window{
			ID:          "credits",
			Label:       "Monthly credits",
			UsedPercent: clampPercent(pct),
			Used:        floatPtr(used),
			Limit:       floatPtr(limit),
			Remaining:   floatPtr(remaining),
			Unit:        "credits",
			ResetsAt:    parseQuotaReset(resetRaw),
		})
	}
	if m := kiroBonusRE.FindStringSubmatch(text); len(m) == 3 {
		used, _ := strconv.ParseFloat(m[1], 64)
		limit, _ := strconv.ParseFloat(m[2], 64)
		pct := 0.0
		if limit > 0 {
			pct = used / limit * 100
		}
		remaining := limit - used
		if remaining < 0 {
			remaining = 0
		}
		windows = append(windows, Window{
			ID:          "bonus",
			Label:       "Bonus credits",
			UsedPercent: clampPercent(pct),
			Used:        floatPtr(used),
			Limit:       floatPtr(limit),
			Remaining:   floatPtr(remaining),
			Unit:        "credits",
		})
	}
	if len(windows) == 0 {
		return Snapshot{}, fmt.Errorf("kiro usage output had no credit line")
	}
	if plan == "" {
		plan = "Kiro"
	}
	note := ""
	if strings.Contains(text, "Overages: Enabled") {
		note = "Overages enabled"
	}
	return Snapshot{
		Title:     "Kiro",
		Plan:      plan,
		Windows:   windows,
		Note:      note,
		UpdatedAt: time.Now(),
	}, nil
}

func parseQuotaReset(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	if t, err := time.Parse("1/2", raw); err == nil {
		now := time.Now()
		t = time.Date(now.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		if t.Before(time.Now().AddDate(0, 0, -1)) {
			t = t.AddDate(1, 0, 0)
		}
		return t.Format(time.RFC3339)
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}
