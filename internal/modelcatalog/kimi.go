package modelcatalog

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/backend"
)

// Kimi queries the configured CLI without creating a throwaway session.
// The provider document also contains provider configuration. Never log it
// or forward anything other than the model projection to clients.
type Kimi struct {
	Cmd, ConfigPath string
	mu              sync.Mutex
	updated         time.Time
	models          []backend.Model
}

func (c *Kimi) Models(ctx context.Context) ([]backend.Model, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	info, _ := os.Stat(c.ConfigPath)
	if info != nil && info.ModTime().Equal(c.updated) && c.models != nil {
		return c.models, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, c.Cmd, "provider", "list", "--json").Output()
	if err != nil {
		return nil, fmt.Errorf("Kimi Code model catalog: %w", err)
	}
	var config struct {
		Models map[string]struct {
			DisplayName                  string
			Capabilities, SupportEfforts []string
			DefaultEffort                string
		}
	}
	if json.Unmarshal(data, &config) != nil {
		return nil, fmt.Errorf("invalid Kimi Code model catalog")
	}
	def, _ := c.DefaultModel(ctx)
	models := make([]backend.Model, 0, len(config.Models))
	for alias, entry := range config.Models {
		if alias == "" || strings.Contains(alias, "#") {
			continue
		}
		m := backend.Model{ID: alias, DisplayName: entry.DisplayName}
		if m.DisplayName == "" {
			m.DisplayName = alias
		}
		always := slices.Contains(entry.Capabilities, "always_thinking")
		if always || slices.Contains(entry.Capabilities, "thinking") || len(entry.SupportEfforts) > 0 {
			if !always {
				m.ThinkingLevels = []string{"off"}
			}
			if len(entry.SupportEfforts) > 0 {
				m.ThinkingLevels = append(m.ThinkingLevels, entry.SupportEfforts...)
			} else {
				m.ThinkingLevels = append(m.ThinkingLevels, "on")
			}
			if slices.Contains(m.ThinkingLevels, entry.DefaultEffort) {
				m.DefaultEffort = entry.DefaultEffort
			} else if len(m.ThinkingLevels) == 1 {
				m.DefaultEffort = m.ThinkingLevels[0]
			}
		}
		models = append(models, m)
	}
	slices.SortFunc(models, func(a, b backend.Model) int {
		if a.ID != b.ID {
			if a.ID == def {
				return -1
			}
			if b.ID == def {
				return 1
			}
		}
		return strings.Compare(a.ID, b.ID)
	})
	if info != nil {
		c.updated = info.ModTime()
		c.models = models
	}
	return models, nil
}

// The CLI's provider list omits the top-level default_model setting.
func (c *Kimi) DefaultModel(context.Context) (string, error) {
	f, err := os.Open(c.ConfigPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == "default_model" {
			return tomlScalar(v), nil
		}
	}
	return "", sc.Err()
}

func (c *Kimi) DefaultEffort(ctx context.Context, id string) (string, error) {
	if id == "" {
		id, _ = c.DefaultModel(ctx)
	}
	models, err := c.Models(ctx)
	for _, m := range models {
		if m.ID == id {
			return m.DefaultEffort, nil
		}
	}
	return "", err
}

func (c *Kimi) ValidateModel(ctx context.Context, selection string) error {
	if selection == "" || selection == "default" {
		return nil
	}
	id, effort, has := strings.Cut(selection, "#")
	models, err := c.Models(ctx)
	if err != nil {
		return err
	}
	for _, m := range models {
		if m.ID == id && (!has || slices.Contains(m.ThinkingLevels, effort)) {
			return nil
		}
	}
	return fmt.Errorf("unknown Kimi Code model or thinking level %q", selection)
}
