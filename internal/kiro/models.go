package kiro

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
)

// ModelCatalog resolves kiro's model list from the v3 ACP session config
// options (the authoritative list: model ids, display names, and effort
// levels/defaults) enriched with `kiro-cli chat --list-models --format json`
// for context-window sizes. The CLI list is also the fallback when no ACP
// probe is possible (e.g. not logged in yet). Cached for the process lifetime
// in practice — model rosters change rarely.
type ModelCatalog struct {
	Cmd string

	mu           sync.Mutex
	cached       []kiroModel
	defaultModel string
	cachedAt     time.Time
}

type kiroModel struct {
	ID            string `json:"model_id"`
	Name          string `json:"model_name"`
	ContextWindow int64  `json:"context_window_tokens"`

	EffortLevels  []string `json:"-"`
	DefaultEffort string   `json:"-"`
}

const catalogTTL = 24 * time.Hour

func parseModelCatalog(out []byte) ([]kiroModel, string, bool) {
	var doc struct {
		Models       []kiroModel `json:"models"`
		DefaultModel string      `json:"default_model"`
	}
	if json.Unmarshal(out, &doc) != nil || len(doc.Models) == 0 {
		return nil, "", false
	}
	return doc.Models, doc.DefaultModel, true
}

// parseACPModelOptions extracts the model roster from a v3 session/new
// response's configOptions. The model option's _meta.kiro carries each
// model's effort schema/default; the top-level effortLevel option carries the
// session's current/default effort.
func parseACPModelOptions(raw []byte) ([]kiroModel, string, bool) {
	var doc struct {
		ConfigOptions []struct {
			ID           string `json:"id"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value       string `json:"value"`
				Name        string `json:"name"`
				Description string `json:"description"`
				Meta        struct {
					Kiro struct {
						EffortLevels       []string `json:"effortLevels"`
						DefaultEffortLevel string   `json:"defaultEffortLevel"`
						IsDefaultModel     bool     `json:"isDefaultModel"`
					} `json:"kiro"`
				} `json:"_meta"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil, "", false
	}
	var out []kiroModel
	def, currentEffort := "", ""
	for _, co := range doc.ConfigOptions {
		switch co.ID {
		case "model":
			def = co.CurrentValue
			for _, o := range co.Options {
				if o.Value == "" {
					continue
				}
				m := kiroModel{ID: o.Value, Name: o.Name}
				if m.Name == "" {
					m.Name = o.Value
				}
				k := o.Meta.Kiro
				m.EffortLevels = append([]string(nil), k.EffortLevels...)
				m.DefaultEffort = k.DefaultEffortLevel
				if k.IsDefaultModel && def == "" {
					def = o.Value
				}
				out = append(out, m)
			}
		case "effortLevel":
			currentEffort = co.CurrentValue
		}
	}
	if len(out) == 0 {
		return nil, "", false
	}
	if currentEffort != "" {
		for i := range out {
			if out[i].ID == def && out[i].DefaultEffort == "" && len(out[i].EffortLevels) > 0 {
				out[i].DefaultEffort = currentEffort
			}
		}
	}
	return out, def, true
}

func cliListModels(ctx context.Context, cmd string) ([]kiroModel, string, bool) {
	out, err := exec.CommandContext(ctx, cmd, "chat", "--list-models", "--format", "json").Output()
	if err != nil {
		return nil, "", false
	}
	return parseModelCatalog(out)
}

func probeACPModels(ctx context.Context, cmd string) ([]kiroModel, string, bool) {
	cwd, err := os.MkdirTemp("", "usher-kiro-catalog-")
	if err == nil {
		defer os.RemoveAll(cwd)
	} else {
		cwd = os.TempDir()
	}
	conn, err := acp.Start(ctx, cmd, []string{"acp", "--agent-engine", "v3", "--auth-method", "cli"}, cwd, nil, nil)
	if err != nil {
		return nil, "", false
	}
	defer conn.Close()
	if err := conn.Initialize(ctx); err != nil {
		return nil, "", false
	}
	raw, err := conn.Call(ctx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
	if err != nil {
		return nil, "", false
	}
	models, def, ok := parseACPModelOptions(raw)
	// The probe creates a blank session; remove it so it never litters the
	// user's store (discovery hides blank sessions, but deletion is cleaner).
	var res struct {
		SessionID string `json:"sessionId"`
		Meta      struct {
			ID string `json:"id"`
		} `json:"_meta"`
	}
	if json.Unmarshal(raw, &res) == nil {
		sid := res.SessionID
		if sid == "" {
			sid = res.Meta.ID
		}
		if sid != "" {
			dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = conn.Call(dctx, "session/delete", map[string]any{"sessionId": sid})
			cancel()
		}
	}
	return models, def, ok
}

func (c *ModelCatalog) list(ctx context.Context) []kiroModel {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached != nil && time.Since(c.cachedAt) < catalogTTL {
		return c.cached
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Run the CLI and ACP probes sequentially: concurrent kiro-cli launches
	// contend on kiro's local state/auth locks and both can stall.
	cliModels, cliDef, cliOK := cliListModels(cctx, c.Cmd)
	acpModels, acpDef, acpOK := probeACPModels(cctx, c.Cmd)

	var models []kiroModel
	def := ""
	switch {
	case acpOK && len(acpModels) > 0:
		models, def = acpModels, acpDef
		byID := map[string]kiroModel{}
		for _, m := range cliModels {
			byID[m.ID] = m
		}
		for i := range models {
			if cm, ok := byID[models[i].ID]; ok {
				models[i].ContextWindow = cm.ContextWindow
				if models[i].Name == "" {
					models[i].Name = cm.Name
				}
			}
		}
		if def == "" {
			def = cliDef
		}
	case cliOK && len(cliModels) > 0:
		models, def = cliModels, cliDef
	default:
		return c.cached
	}
	c.cached = models
	if def != "" {
		c.defaultModel = def
	}
	c.cachedAt = time.Now()
	return c.cached
}

func (c *ModelCatalog) Models(ctx context.Context) ([]backend.Model, error) {
	var out []backend.Model
	for _, m := range c.list(ctx) {
		if m.ID != "" {
			bm := backend.Model{ID: m.ID, DisplayName: m.Name, DefaultEffort: m.DefaultEffort}
			if len(m.EffortLevels) > 0 {
				bm.ThinkingLevels = append([]string(nil), m.EffortLevels...)
			}
			out = append(out, bm)
		}
	}
	return out, nil
}

// ValidateModel is permissive: the catalog probe can fail offline, and a wrong
// id fails at spawn with a visible error in the session.
func (c *ModelCatalog) ValidateModel(ctx context.Context, model string) error {
	base, effort, _ := strings.Cut(model, "#")
	for _, m := range c.list(ctx) {
		if m.ID == base {
			return (backend.Model{ID: base, ThinkingLevels: m.EffortLevels}).ValidateEffort(effort)
		}
	}
	return nil
}

// DefaultEffort returns the model's advertised default effort level (from the
// ACP model config metadata), or "" when the model has no effort selector.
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
			return m.DefaultEffort, nil
		}
	}
	return "", nil
}

// DefaultModel reports the CLI's configured default model (the ACP model
// config's currentValue, falling back to default_model in the list-models
// payload), so pickers can name it instead of bare "Default".
func (c *ModelCatalog) DefaultModel(ctx context.Context) (string, error) {
	c.list(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.defaultModel, nil
}

// ContextWindow returns the model's context limit from the catalog (0 unknown).
func (c *ModelCatalog) ContextWindow(ctx context.Context, model string) int64 {
	model = strings.TrimSpace(model)
	if model == "" {
		return 0
	}
	for _, m := range c.list(ctx) {
		if m.ID == model {
			return m.ContextWindow
		}
	}
	return 0
}
