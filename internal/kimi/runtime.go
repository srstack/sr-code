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
	"strings"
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
		Name: "Kimi Code", Args: []string{"acp"}, EffortID: "thinking", TextDeltas: true, Steering: true,
		AfterPrompt: r.afterPrompt,
	}, cmd, hooks, maxLive, logger)
	return r
}

func (r *Runtime) afterPrompt(ctx context.Context, conn *acp.Conn, id string, fresh bool, started time.Time) error {
	home, err := Home()
	if err != nil || !filepath.IsLocal(id) || filepath.Base(id) != id {
		return nil
	}
	background, err := waitForIdle(ctx, home, id, conn.PID(), conn.Done(), started)
	if err != nil {
		return err
	}
	conn.SetBackgroundInteractions(id, background)
	if fresh && r.Web != nil && ctx.Err() == nil {
		if err := importSession(ctx, r.Web, id); err != nil {
			r.logger.Warn("Kimi Web session import failed", "session", id, "err", err)
		}
	}
	return nil
}

// A successful prompt RPC can be followed by an immediate task notification
// turn. Keep streaming that continuation. A detached process can also keep
// the same lock indefinitely after the foreground prompt is complete.
func waitForIdle(ctx context.Context, home, id string, pid int, exited <-chan struct{}, started time.Time) (bool, error) {
	path := filepath.Join(home, "locks", "sessions", id+".lock")
	var wire string
	var checked int64 = -1
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(path)
		var holder struct{ PID int }
		if err != nil || json.Unmarshal(data, &holder) != nil || holder.PID != pid {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-exited:
			return false, errors.New("Kimi ACP exited before the session became idle")
		case <-ticker.C:
		}
		if wire == "" {
			wire = MainWire(filepath.Join(home, "sessions"), id)
		}
		// Wire logs are append-only. During a long notification turn
		// recheck the tail only when new records arrive.
		if st, err := os.Stat(wire); err == nil && st.Size() != checked {
			checked = st.Size()
			if backgroundOnly(wire, started) {
				return true, nil
			}
		}
	}
}

// MainWire locates a Kimi session without guessing its generated project
// directory or interpreting the session ID as a glob.
func MainWire(root, id string) string {
	if !filepath.IsLocal(id) || filepath.Base(id) != id || !strings.HasPrefix(id, "session_") {
		return ""
	}
	projects, _ := os.ReadDir(root)
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		path := filepath.Join(root, project.Name(), id, "agents", "main", "wire.jsonl")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// Require both terminal records for this prompt, never an earlier reply.
// "turn" means another model turn is imminent. A new prompt, task exit or
// incomplete record invalidates the pair while the writer still holds the lock.
func backgroundOnly(path string, started time.Time) bool {
	var ended, complete bool
	err := scan(path, 16<<10, func(line []byte) {
		var e struct {
			Type, AgentID, Reason, Continuation string
			Time                                int64
		}
		if json.Unmarshal(line, &e) != nil || e.Time < started.UnixMilli() || (e.AgentID != "" && e.AgentID != "main") {
			ended, complete = false, false
			return
		}
		complete = ended && e.Type == "prompt.completed" && e.Reason == "completed"
		ended = e.Type == "turn.ended" && e.Reason == "completed" && e.Continuation == "background"
	})
	return err == nil && complete
}
