// Package opencode adapts OpenCode 2 (`opencode2`) to usher's backend
// contract. The live runtime talks to the background service over HTTP; this
// file holds the shared shadow-store helpers, model-window cache, and sync
// state used alongside it.
package opencode

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Runtime owns OpenCode 2's shadow-store metadata: sync state, tombstones,
// and the model context-window cache. Live turns are driven by APIRuntime.
type Runtime struct {
	cmd    string
	root   string
	logger *slog.Logger

	cwMu  sync.Mutex
	cwMap map[string]int64
	cwAt  time.Time

	forgotten sync.Map // tombstoned session id -> deletion time
	failures  *failedSync
	live      func(string) bool // wired to APIRuntime.Has
}

// NewRuntimeV2 builds the OpenCode 2 shadow/sync state for cmd and root.
func NewRuntimeV2(cmd, root string, logger *slog.Logger) *Runtime {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runtime{
		cmd:      cmd,
		root:     root,
		logger:   logger,
		failures: &failedSync{entries: map[string]failedEntry{}},
	}
}

// Root exposes the shadow directory for the sync loop.
func (r *Runtime) Root() string { return r.root }

// Cmd exposes the opencode2 binary path for the sync loop.
func (r *Runtime) Cmd() string { return r.cmd }

// Has reports whether a live turn currently owns sessionID. APIRuntime wires
// this to its inflight map so the sync loop leaves active turns alone.
func (r *Runtime) Has(sessionID string) bool {
	return r.live != nil && r.live(sessionID)
}

// tokenTotals is the step_finish accounting we emit as ctx usage at turn end.
// The stream reports the components (input/output/cache); contextTokens sums
// them into the context occupancy shown in the usage pie.
type tokenTotals struct {
	Total     int64 `json:"total"`
	Input     int64 `json:"input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
	Cache     struct {
		Write int64 `json:"write"`
		Read  int64 `json:"read"`
	} `json:"cache"`
}

func (t *tokenTotals) contextTokens() int64 {
	if t.Total > 0 {
		return t.Total
	}
	return t.Input + t.Output + t.Cache.Read + t.Cache.Write
}

// partPayload is the union of streamed part shapes we translate.
type partPayload struct {
	ID     string     `json:"id"`
	Tool   string     `json:"tool"`
	CallID string     `json:"callID"`
	State  *toolState `json:"state"`
}

// contextWindow returns the model's context limit, cached for the process
// lifetime in practice (model limits change rarely). 0 when unknown — the
// usage pie just hides without a window.
func (r *Runtime) contextWindow(model string) int64 {
	if model == "" || model == "default" {
		return 0
	}
	model, _, _ = strings.Cut(model, "#") // strip any effort variant suffix
	r.cwMu.Lock()
	defer r.cwMu.Unlock()
	if r.cwMap != nil && time.Since(r.cwAt) < 24*time.Hour {
		return r.cwMap[model]
	}
	if m, err := v2ContextWindows(context.Background(), r.cmd); err == nil {
		r.cwMap = m
		r.cwAt = time.Now()
	}
	return r.cwMap[model]
}

// Locate finds the shadow transcript for id under root, "" when absent.
func Locate(root, id string) string {
	var found string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if filepath.Base(path) == id+".jsonl" {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func logPath(root, cwd, id string) string {
	return filepath.Join(root, projectKey(cwd), id+".jsonl")
}

func projectKey(cwd string) string {
	clean := filepath.Clean(cwd)
	if runtime.GOOS == "windows" {
		clean = strings.TrimSuffix(filepath.VolumeName(clean), ":") + strings.TrimPrefix(clean, filepath.VolumeName(clean))
	}
	clean = strings.Trim(clean, string(os.PathSeparator))
	if clean == "" || clean == "." {
		return "root"
	}
	replacer := strings.NewReplacer(
		string(os.PathSeparator), "-",
		":", "-",
		" ", "-",
	)
	return replacer.Replace(clean)
}

func appendLogLine(path string, raw json.RawMessage) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(raw); err != nil {
		return err
	}
	_, err = f.Write([]byte("\n"))
	return err
}

func eventTime(ms int64) time.Time {
	if ms > 0 {
		return time.UnixMilli(ms).UTC()
	}
	return time.Now().UTC()
}
