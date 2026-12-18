package acpsession

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
)

type Choice struct {
	Value   string   `json:"value"`
	Name    string   `json:"name"`
	Group   string   `json:"group"`
	Options []Choice `json:"options"`
}

type ConfigOption struct {
	ID      string   `json:"id"`
	Current string   `json:"currentValue"`
	Options []Choice `json:"options"`
}

type sessionConfig struct {
	model, effort string
	models        []backend.Model
	values        map[string]string
	levels        []string
}

func (profile Profile) parseConfig(options []ConfigOption) sessionConfig {
	cfg := sessionConfig{values: make(map[string]string)}
	for _, opt := range options {
		switch opt.ID {
		case "model":
			for _, group := range opt.Options {
				items := group.Options
				if group.Value != "" {
					items = []Choice{group}
				}
				for _, item := range items {
					m := backend.Model{ID: item.Value, DisplayName: item.Name}
					if profile.ModelChoice != nil {
						m = profile.ModelChoice(group, item)
					}
					if m.ID == "" {
						continue
					}
					if m.DisplayName == "" {
						m.DisplayName = m.ID
					}
					cfg.models = append(cfg.models, m)
					cfg.values[m.ID] = item.Value
					if opt.Current == item.Value {
						cfg.model = m.ID
					}
				}
			}
		case profile.EffortID:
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
// thinking levels for the *currently selected* model only.
func (w *worker) configure(ctx context.Context, method string, params map[string]any) error {
	raw, err := w.conn.Call(ctx, method, params)
	if err != nil {
		return fmt.Errorf("%s %s: %w", w.profile.Name, method, err)
	}
	var result struct {
		ID      string         `json:"sessionId"`
		Options []ConfigOption `json:"configOptions"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("%s %s: %w", w.profile.Name, method, err)
	}
	if method == "session/new" {
		if result.ID == "" {
			return fmt.Errorf("%s did not return a session id", w.profile.Name)
		}
		w.id = result.ID
	}
	w.config = w.profile.parseConfig(result.Options)
	return nil
}

func (w *worker) newSession(ctx context.Context, servers ...acp.MCPServer) error {
	return w.configure(ctx, "session/new", acp.SessionParams(w.cwd, "", servers...))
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
			return fmt.Errorf("%s model %q is not available for this session", w.profile.Name, model)
		}
		if err := w.setOption(ctx, "model", value); err != nil {
			return err
		}
		if w.config.model != model {
			return fmt.Errorf("%s did not confirm model %q", w.profile.Name, model)
		}
	}
	if effort != "" && effort != w.config.effort {
		if !slices.Contains(w.config.levels, effort) {
			return fmt.Errorf("%s model %q does not support effort %q", w.profile.Name, model, effort)
		}
		if err := w.setOption(ctx, w.profile.EffortID, effort); err != nil {
			return err
		}
		if w.config.model != model || w.config.effort != effort {
			return fmt.Errorf("%s did not confirm selection %q", w.profile.Name, requested)
		}
	}
	return nil
}

// ProbeModels switches each model on a disposable session to discover its
// supported effort levels. The caller must isolate the agent's storage.
func ProbeModels(ctx context.Context, profile Profile, conn *acp.Conn, dir string) ([]backend.Model, string, error) {
	w := worker{profile: profile, cwd: dir, conn: conn}
	if err := w.newSession(ctx); err != nil {
		return nil, "", err
	}
	defer conn.SessionClose(ctx, w.id)
	start := w.config
	if start.model == "" {
		return nil, "", fmt.Errorf("%s ACP did not advertise a model", profile.Name)
	}
	models := start.models
	for i, m := range models {
		cfg := start
		if m.ID != start.model {
			if err := w.applyModel(ctx, m.ID); err != nil {
				return nil, "", err
			}
			cfg = w.config
		}
		models[i].ThinkingLevels = cfg.levels
		models[i].DefaultEffort = cfg.effort
	}
	// ACP can inject an old profile default into the initial list even
	// though that route is no longer selectable after a switch.
	for i, m := range models {
		if m.ID == start.model && w.config.values[m.ID] == "" {
			models[i].CurrentOnly = true
		}
	}
	return models, start.model, nil
}
