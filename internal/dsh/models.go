package dsh

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/acpsession"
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

// DSH advertises a JSON provider/model pair or a flat model alias.
func modelChoice(group, item acpsession.Choice) backend.Model {
	provider, model := group.Group, item.Value
	var pair []string
	if json.Unmarshal([]byte(item.Value), &pair) == nil && len(pair) == 2 {
		provider, model = pair[0], pair[1]
	}
	id := ModelID(provider, model)
	name := item.Name
	if name == "" {
		name = id
	}
	if group.Group != "" && group.Group != "deepseek-official" {
		name = group.Name + " / " + name
	}
	return backend.Model{ID: id, DisplayName: name}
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
	models, initial, err := acpsession.ProbeModels(ctx, profile, conn, dir)
	return catalog{models: models, defaultModel: initial}, err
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
