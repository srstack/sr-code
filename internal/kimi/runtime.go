// Package kimi integrates Kimi Code 2.x. ACP drives turns, while session
// discovery and historical messages use only the agent's native wire log.
package kimi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/acpsession"
	"github.com/nexustar/usher/internal/hook"
)

func Home() (string, error) {
	if home := os.Getenv("KIMI_CODE_HOME"); home != "" {
		return filepath.Abs(home)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".kimi-code"), nil
}

type Runtime struct {
	*acpsession.Runtime
	// Set once at startup when the optional Kimi web child is enabled.
	Web    WebProcess
	logger *slog.Logger
}

func NewRuntime(cmd string, hooks *hook.Manager, maxLive int, logger *slog.Logger) *Runtime {
	if logger == nil {
		logger = slog.Default()
	}
	r := &Runtime{logger: logger}
	r.Runtime = acpsession.NewRuntime(acpsession.Profile{
		Name: "Kimi Code", Args: []string{"acp"}, EffortID: "thinking", TextDeltas: true,
		AfterPrompt: r.afterPrompt,
	}, cmd, hooks, maxLive, logger)
	return r
}

func (r *Runtime) afterPrompt(ctx context.Context, conn *acp.Conn, id string, fresh bool) error {
	home, err := Home()
	if err != nil || !filepath.IsLocal(id) || filepath.Base(id) != id {
		return nil
	}
	path := filepath.Join(home, "locks", "sessions", id+".lock")
	if err := waitForIdle(ctx, path, conn.PID(), conn.Done()); err != nil {
		return err
	}
	if fresh && r.Web != nil && ctx.Err() == nil {
		if err := importSession(ctx, r.Web, id); err != nil {
			r.logger.Warn("Kimi Web session import failed", "session", id, "err", err)
		}
	}
	return nil
}

// Kimi 2.x resolves session/prompt at the end of the user turn. It can
// immediately start one or more task notification turns on the same worker.
// Kimi's run gate releases its writer lock only after all work goes idle
// and the wire log has flushed. Never wait on a different client's lock.
func waitForIdle(ctx context.Context, path string, pid int, exited <-chan struct{}) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(path)
		var holder struct{ PID int }
		if err != nil || json.Unmarshal(data, &holder) != nil || holder.PID != pid {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errors.New("Kimi ACP exited before the session became idle")
		case <-ticker.C:
		}
	}
}
