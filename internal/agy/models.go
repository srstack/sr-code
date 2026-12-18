package agy

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/backend"
)

const catalogTTL = 2 * time.Minute

// ModelCatalog resolves Antigravity CLI's model roster from `agy models`.
// agy prints identity variants (`gemini-4-hydrogen-high`, `-xhigh`, …), while
// ACP selects a base model plus a separate thought_level. Group variants into
// one model entry with thinking levels.
type ModelCatalog struct {
	Cmd string

	probeMu  sync.Mutex
	mu       sync.Mutex
	cached   []backend.Model
	cachedAt time.Time
}

var agyVariantRE = regexp.MustCompile(`^(.*)-(none|low|medium|high|xhigh|max)$`)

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
	models[0].DefaultEffort = defaultEffort
	return models, defaultModel, defaultEffort, true
}

// A startup probe can return a limited roster before account data is ready.
// Only picker reads refresh it. Sending a turn can keep using the last
// successful snapshot without waiting for a slow CLI probe.
func (c *ModelCatalog) snapshot() ([]backend.Model, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cached, c.cachedAt
}

func (c *ModelCatalog) probe(ctx context.Context, since time.Time) ([]backend.Model, error) {
	c.probeMu.Lock()
	defer c.probeMu.Unlock()
	cached, at := c.snapshot()
	if at.After(since) {
		return cached, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, c.Cmd, "models").Output()
	if err != nil {
		return cached, err
	}
	models, _, _, ok := parseModelCatalog(string(out))
	if !ok {
		return cached, errors.New("agy returned no models")
	}
	c.mu.Lock()
	c.cached, c.cachedAt = models, time.Now()
	c.mu.Unlock()
	return models, nil
}

func copyModels(models []backend.Model) []backend.Model {
	out := append([]backend.Model(nil), models...)
	for i := range out {
		out[i].ThinkingLevels = append([]string(nil), out[i].ThinkingLevels...)
	}
	return out
}

func (c *ModelCatalog) Models(ctx context.Context) ([]backend.Model, error) {
	models, err := c.probe(ctx, time.Now().Add(-catalogTTL))
	if len(models) > 0 {
		return copyModels(models), nil
	}
	return nil, err
}

// RefreshModels bypasses the startup cache for an explicit picker refresh.
func (c *ModelCatalog) RefreshModels(ctx context.Context) ([]backend.Model, error) {
	models, err := c.probe(ctx, time.Now())
	return copyModels(models), err
}

func (c *ModelCatalog) list(ctx context.Context) []backend.Model {
	models, _ := c.snapshot()
	if len(models) == 0 {
		models, _ = c.probe(ctx, time.Now().Add(-catalogTTL))
	}
	return models
}

func (c *ModelCatalog) ValidateModel(ctx context.Context, model string) error {
	base, effort := splitAgyModel(model)
	for _, m := range c.list(ctx) {
		if m.ID == base {
			return m.ValidateEffort(effort)
		}
	}
	return nil // permissive when offline/custom model
}

func (c *ModelCatalog) DefaultModel(ctx context.Context) (string, error) {
	if models := c.list(ctx); len(models) > 0 {
		return models[0].ID, nil
	}
	return "", nil
}

func (c *ModelCatalog) DefaultEffort(ctx context.Context, model string) (string, error) {
	base, _, _ := strings.Cut(model, "#")
	for _, m := range c.list(ctx) {
		if base == "" || m.ID == base {
			return m.DefaultEffort, nil
		}
	}
	return "", nil
}

func (c *ModelCatalog) ContextWindow(context.Context, string) int64 { return 0 }
