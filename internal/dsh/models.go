package dsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
)

// ModelID keeps official model names readable in the picker and qualifies
// third-party routes. Escape separators used by the model#effort transport.
func ModelID(provider, model string) string {
	if model == "" {
		return ""
	}
	id := url.PathEscape(model)
	if provider == "" || provider == "deepseek-official" {
		return id
	}
	return url.PathEscape(provider) + "/" + id
}

type choice struct {
	Value   string   `json:"value"`
	Name    string   `json:"name"`
	Group   string   `json:"group"`
	Options []choice `json:"options"`
}

// DSH encodes the provider and model as a JSON pair. Always send the
// original ACP value back, including for flat catalogs with plain IDs.
func (c choice) id(provider string) string {
	var pair []string
	if json.Unmarshal([]byte(c.Value), &pair) == nil && len(pair) == 2 {
		return ModelID(pair[0], pair[1])
	}
	return ModelID(provider, c.Value)
}

type configOption struct {
	ID      string   `json:"id"`
	Current string   `json:"currentValue"`
	Options []choice `json:"options"`
}

type sessionConfig struct {
	model, effort string
	models        []backend.Model
	values        map[string]string
	levels        []string
}

func parseConfig(options []configOption) sessionConfig {
	cfg := sessionConfig{values: make(map[string]string)}
	for _, opt := range options {
		switch opt.ID {
		case "model":
			for _, group := range opt.Options {
				items := group.Options
				if group.Value != "" {
					items = []choice{group}
				}
				for _, item := range items {
					id := item.id(group.Group)
					if id == "" {
						continue
					}
					name := item.Name
					if name == "" {
						name = id
					}
					if group.Group != "" && group.Group != "deepseek-official" {
						name = group.Name + " / " + name
					}
					cfg.models = append(cfg.models, backend.Model{ID: id, DisplayName: name})
					cfg.values[id] = item.Value
					if opt.Current == item.Value {
						cfg.model = id
					}
				}
			}
		case "reasoning_effort":
			cfg.effort = opt.Current
			for _, opt := range opt.Options {
				if opt.Value != "" {
					cfg.levels = append(cfg.levels, opt.Value)
				}
			}
		}
	}
	return cfg
}

// Each of these methods returns the full set of configOptions, including
// reasoning levels for the *currently selected* model only.
func (w *worker) configure(ctx context.Context, method string, params map[string]any) error {
	raw, err := w.conn.Call(ctx, method, params)
	if err != nil {
		return fmt.Errorf("dsh %s: %w", method, err)
	}
	var result struct {
		ID      string         `json:"sessionId"`
		Options []configOption `json:"configOptions"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("dsh %s: %w", method, err)
	}
	if method == "session/new" {
		if result.ID == "" {
			return errors.New("dsh did not return a session id")
		}
		w.id = result.ID
	}
	w.config = parseConfig(result.Options)
	return nil
}

func (w *worker) newSession(ctx context.Context) error {
	return w.configure(ctx, "session/new", map[string]any{"cwd": w.cwd, "mcpServers": []any{}})
}

func (w *worker) setOption(ctx context.Context, id, value string) error {
	return w.configure(ctx, "session/set_config_option", map[string]any{
		"sessionId": w.id, "configId": id, "value": value,
	})
}

// A failed selection must never silently dispatch the prompt to another model.
func (w *worker) applyModel(ctx context.Context, requested string) error {
	if requested == "" || requested == "default" {
		return nil
	}
	model, effort, _ := strings.Cut(requested, "#")
	if model != w.config.model {
		value, ok := w.config.values[model]
		if !ok {
			return fmt.Errorf("dsh model %q is not available for this session", model)
		}
		if err := w.setOption(ctx, "model", value); err != nil {
			return err
		}
		if w.config.model != model {
			return fmt.Errorf("dsh did not confirm model %q", model)
		}
	}
	if effort != "" && effort != w.config.effort {
		if !slices.Contains(w.config.levels, effort) {
			return fmt.Errorf("dsh model %q does not support effort %q", model, effort)
		}
		if err := w.setOption(ctx, "reasoning_effort", effort); err != nil {
			return err
		}
		if w.config.model != model || w.config.effort != effort {
			return fmt.Errorf("dsh did not confirm selection %q", requested)
		}
	}
	return nil
}

type catalog struct {
	models       []backend.Model
	defaultModel string
}

// Probe the installed ACP profile in a disposable store. session/new and
// model changes write durable events even without a prompt. Redirect both
// the log and projection cache, leaving the user's providers intact.
func probeModels(ctx context.Context, cmd string) (catalog, error) {
	dir, err := os.MkdirTemp("", "srcode-dsh-catalog-")
	if err != nil {
		return catalog{}, err
	}
	defer os.RemoveAll(dir)
	patch := filepath.Join(dir, "catalog.yml")
	overlay := fmt.Sprintf("- id: session-persistence-jsonl\n  config:\n    root: %q\n- id: storage-json\n  config:\n    root: %q\n",
		filepath.Join(dir, "sessions"), filepath.Join(dir, "storages"))
	if err := os.WriteFile(patch, []byte(overlay), 0600); err != nil {
		return catalog{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	conn, err := acp.Start(ctx, cmd, []string{"--profile", "acp", "--patch", patch}, dir, nil, nil)
	if err != nil {
		return catalog{}, err
	}
	defer func() {
		conn.Close()
		select {
		case <-conn.Done():
		case <-ctx.Done():
		}
	}()
	if err := conn.Initialize(ctx); err != nil {
		return catalog{}, err
	}
	w := worker{cwd: dir, conn: conn}
	if err := w.newSession(ctx); err != nil {
		return catalog{}, err
	}
	defer conn.SessionClose(ctx, w.id)
	start := w.config
	if start.model == "" {
		return catalog{}, errors.New("dsh ACP did not advertise a model")
	}
	cat := catalog{models: start.models, defaultModel: start.model}
	for i, m := range cat.models {
		cfg := start
		if m.ID != start.model {
			if err := w.applyModel(ctx, m.ID); err != nil {
				return catalog{}, err
			}
			cfg = w.config
		}
		cat.models[i].ThinkingLevels = cfg.levels
		cat.models[i].DefaultEffort = cfg.effort
	}
	// ACP can inject an old profile default into the initial list even
	// though that route is no longer selectable after a switch.
	for i, m := range cat.models {
		if m.ID == start.model && w.config.values[m.ID] == "" {
			cat.models[i].CurrentOnly = true
		}
	}
	return cat, nil
}

type ModelCatalog struct {
	Cmd    string
	mu     sync.Mutex
	cached catalog
	err    error
	next   time.Time
}

func (c *ModelCatalog) load(ctx context.Context) (catalog, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().After(c.next) {
		c.cached, c.err = probeModels(ctx, c.Cmd)
		c.next = time.Now().Add(24 * time.Hour)
		if c.err != nil {
			c.next = time.Now().Add(time.Minute)
		}
	}
	return c.cached, c.err
}

func (c *ModelCatalog) Models(ctx context.Context) ([]backend.Model, error) {
	cat, err := c.load(ctx)
	return cat.models, err
}

func (c *ModelCatalog) DefaultModel(ctx context.Context) (string, error) {
	cat, err := c.load(ctx)
	return cat.defaultModel, err
}

func (c *ModelCatalog) DefaultEffort(ctx context.Context, model string) (string, error) {
	cat, err := c.load(ctx)
	if model == "" {
		model = cat.defaultModel
	}
	for _, m := range cat.models {
		if m.ID == model {
			return m.DefaultEffort, err
		}
	}
	return "", err
}

func (c *ModelCatalog) ValidateModel(ctx context.Context, requested string) error {
	if requested == "" || requested == "default" {
		return nil
	}
	model, effort, hasEffort := strings.Cut(requested, "#")
	models, err := c.Models(ctx)
	if err != nil {
		return err
	}
	for _, m := range models {
		if m.ID == model {
			if hasEffort && !slices.Contains(m.ThinkingLevels, effort) {
				return fmt.Errorf("unsupported reasoning effort %q", effort)
			}
			return nil
		}
	}
	return fmt.Errorf("unknown DSH model %q", model)
}
