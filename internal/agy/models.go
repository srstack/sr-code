package agy

import (
	"context"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/backend"
)

const catalogTTL = 24 * time.Hour

// ModelCatalog resolves Antigravity CLI's model roster from `agy models`.
// agy prints identity variants (`gemini-4-hydrogen-high`, `-xhigh`, …), while
// ACP selects a base model plus a separate thought_level. Group variants into
// one model entry with thinking levels.
type ModelCatalog struct {
	Cmd string

	mu            sync.Mutex
	cached        []backend.Model
	defaultModel  string
	defaultEffort string
	cachedAt      time.Time
}

var agyVariantRE = regexp.MustCompile(`^(.*)-(low|medium|high|xhigh)$`)

func parseModelCatalog(out string) ([]backend.Model, string, string, bool) {
	type entry struct {
		name    string
		levels  map[string]bool
		firstAt int
	}
	byID := map[string]*entry{}
	var order []string
	defaultModel, defaultEffort := "", ""
	firstVariantID := ""
	firstVariantBase, firstVariantEffort := "", ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "\t") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		id, name := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if id == "" {
			continue
		}
		base, level := id, ""
		if m := agyVariantRE.FindStringSubmatch(id); len(m) == 3 {
			base, level = m[1], m[2]
			if firstVariantID == "" {
				firstVariantID = id
				firstVariantBase, firstVariantEffort = base, level
			}
		}
		e := byID[base]
		if e == nil {
			display := name
			if level != "" {
				display = strings.TrimSpace(regexp.MustCompile(`\s*\([^)]*\)\s*$`).ReplaceAllString(display, ""))
			}
			if display == "" {
				display = base
			}
			e = &entry{name: display, levels: map[string]bool{}, firstAt: len(order)}
			byID[base] = e
			order = append(order, base)
		}
		if level != "" {
			e.levels[level] = true
		}
	}
	if len(order) == 0 {
		return nil, "", "", false
	}
	levelRank := map[string]int{"none": 0, "low": 1, "medium": 2, "high": 3, "xhigh": 4, "max": 5}
	var models []backend.Model
	for _, id := range order {
		e := byID[id]
		var levels []string
		for l := range e.levels {
			levels = append(levels, l)
		}
		sort.Slice(levels, func(i, j int) bool {
			ri, iok := levelRank[levels[i]]
			rj, jok := levelRank[levels[j]]
			if iok && jok {
				return ri < rj
			}
			return levels[i] < levels[j]
		})
		models = append(models, backend.Model{ID: id, DisplayName: e.name, ThinkingLevels: levels})
	}
	defaultModel = order[0]
	if firstVariantBase == defaultModel {
		defaultEffort = firstVariantEffort
	} else if len(models[0].ThinkingLevels) > 0 {
		defaultEffort = models[0].ThinkingLevels[len(models[0].ThinkingLevels)-1]
	}
	return models, defaultModel, defaultEffort, true
}

func (c *ModelCatalog) list(ctx context.Context) []backend.Model {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && time.Since(c.cachedAt) < catalogTTL {
		return c.cached
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, c.Cmd, "models").Output()
	if err != nil {
		return c.cached
	}
	models, def, effort, ok := parseModelCatalog(string(out))
	if !ok {
		return c.cached
	}
	c.cached = models
	c.defaultModel = def
	c.defaultEffort = effort
	c.cachedAt = time.Now()
	return c.cached
}

func (c *ModelCatalog) Models(ctx context.Context) ([]backend.Model, error) {
	var out []backend.Model
	for _, m := range c.list(ctx) {
		if m.ID != "" {
			out = append(out, backend.Model{
				ID:             m.ID,
				DisplayName:    m.DisplayName,
				ThinkingLevels: append([]string(nil), m.ThinkingLevels...),
			})
		}
	}
	return out, nil
}

func (c *ModelCatalog) ValidateModel(ctx context.Context, model string) error {
	base, _, _ := strings.Cut(model, "#")
	for _, m := range c.list(ctx) {
		if m.ID == base {
			return nil
		}
	}
	return nil // permissive when offline/custom model
}

func (c *ModelCatalog) DefaultModel(ctx context.Context) (string, error) {
	c.list(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.defaultModel, nil
}

func (c *ModelCatalog) DefaultEffort(ctx context.Context, model string) (string, error) {
	c.list(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	base, _, _ := strings.Cut(model, "#")
	if base == "" {
		base = c.defaultModel
	}
	for _, m := range c.cached {
		if m.ID == base {
			if c.defaultEffort != "" {
				return c.defaultEffort, nil
			}
			if len(m.ThinkingLevels) > 0 {
				return m.ThinkingLevels[len(m.ThinkingLevels)-1], nil
			}
		}
	}
	return c.defaultEffort, nil
}

func (c *ModelCatalog) ContextWindow(context.Context, string) int64 { return 0 }
