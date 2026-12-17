package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/acp"
)

const syncInterval = 15 * time.Second

// SyncLoop mirrors conversations created outside usher (the agy TUI or other
// ACP clients) into the shadow tree by reading ACP session/list and replaying
// changed sessions through session/load.
func SyncLoop(ctx context.Context, rt *Runtime, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	syncOnce(ctx, rt, logger, "")
	tick := time.NewTicker(syncInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			syncOnce(ctx, rt, logger, "")
		}
	}
}

// markSynced records a successful list pass for RefreshSession throttling.
func (r *Runtime) markSynced() {
	r.lastSync.Store(time.Now().UnixNano())
}

type agySessionEntry struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
}

func parseAgySessions(raw []byte) ([]agySessionEntry, error) {
	var doc struct {
		Sessions []agySessionEntry `json:"sessions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Sessions, nil
}

func (e agySessionEntry) updatedTime() time.Time {
	if t, err := time.Parse(time.RFC3339, e.UpdatedAt); err == nil {
		return t
	}
	return time.Now().UTC()
}

func parseLoadConfig(raw json.RawMessage) (model, effort string) {
	var doc struct {
		ConfigOptions []struct {
			ID           string `json:"id"`
			CurrentValue string `json:"currentValue"`
		} `json:"configOptions"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return "", ""
	}
	for _, co := range doc.ConfigOptions {
		switch co.ID {
		case "model":
			model = co.CurrentValue
		case "thought_level", "effortLevel":
			effort = co.CurrentValue
		}
	}
	return model, effort
}

func validSessionID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	return !strings.ContainsAny(id, `/\\.`)
}

// syncOnce lists native agy conversations and imports stale ones. When
// onlyID is non-empty, only that session is refreshed.
func syncOnce(ctx context.Context, rt *Runtime, logger *slog.Logger, onlyID string) {
	if rt == nil || rt.cmd == "" {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	conn, err := acp.Start(cctx, rt.cmd, []string{"acp"}, os.TempDir(), nil, nil)
	if err != nil {
		logger.Warn("agy sync: start failed", "err", err)
		return
	}
	defer conn.Close()
	if err := conn.Initialize(cctx); err != nil {
		logger.Warn("agy sync: initialize failed", "err", err)
		return
	}
	raw, err := conn.Call(cctx, "session/list", map[string]any{})
	if err != nil {
		logger.Warn("agy sync: session/list failed", "err", err)
		return
	}
	sessions, err := parseAgySessions(raw)
	if err != nil {
		logger.Warn("agy sync: bad session list", "err", err)
		return
	}
	rt.markSynced()
	for _, s := range sessions {
		if cctx.Err() != nil {
			return
		}
		if !validSessionID(s.SessionID) || s.Cwd == "" {
			continue
		}
		if onlyID != "" && s.SessionID != onlyID {
			continue
		}
		if rt.forgottenHas(s.SessionID) || rt.hasLiveWorker(s.SessionID) {
			continue
		}
		updated := s.updatedTime()
		path := logPath(rt.root, s.Cwd, s.SessionID)
		if meta, ok := readShadowSyncMeta(path); ok && meta.updated == updated.Unix() && meta.title == s.Title {
			continue
		}
		seenKey := fmt.Sprintf("%d|%s", updated.Unix(), s.Title)
		if v, ok := rt.syncSeen.Load(s.SessionID); ok && v.(string) == seenKey {
			continue
		}
		if err := syncOneSession(cctx, rt, conn, s, path, updated); err != nil {
			logger.Warn("agy sync: load failed", "session", s.SessionID, "err", err)
			continue
		}
		rt.syncSeen.Store(s.SessionID, seenKey)
	}
}

func syncOneSession(ctx context.Context, rt *Runtime, conn *acp.Conn, s agySessionEntry, path string, updated time.Time) error {
	var updates []acp.Update
	conn.SetUpdateHandler(func(u acp.Update) {
		if u.SessionID == s.SessionID {
			updates = append(updates, u)
		}
	})
	defer conn.SetUpdateHandler(nil)
	raw, err := conn.SessionLoadResult(ctx, s.SessionID, s.Cwd)
	if err != nil {
		return err
	}
	model, effort := parseLoadConfig(raw)
	if model == "" {
		model, _ = rt.models.DefaultModel(ctx)
	}
	if effort == "" {
		effort, _ = rt.models.DefaultEffort(ctx, model)
	}
	modelRef := model
	if effort != "" && model != "" {
		modelRef = model + "#" + effort
	}
	data := buildShadowFromReplay(s.SessionID, s.Cwd, s.Title, modelRef, updated, updates)
	if len(data) > 0 {
		data = append(data, syncMetaLine(s.SessionID, updated.Unix(), s.Title, updated)...)
		data = append(data, '\n')
	} else {
		// Blank native conversation: still record meta so we don't reload it
		// every sync tick. Do not create a visible shadow unless there is
		// actual content.
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RefreshSession re-mirrors one session at point-of-use when the UI opens it.
// agy has no cheap local list API (a sync spawns an ACP child), so this is
// throttled: the background SyncLoop already keeps the tree fresh and a recent
// list pass means the requested shadow is at most a few seconds old.
func (r *Runtime) RefreshSession(id string) error {
	if r.hasLiveWorker(id) || r.forgottenHas(id) {
		return nil
	}
	if last := r.lastSync.Load(); last > 0 && time.Since(time.Unix(0, last)) < 8*time.Second {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	syncOnce(ctx, r, r.logger, id)
	return nil
}

// DeleteNative removes the conversation from agy's store (best-effort) and
// records a tombstone so a sync tick cannot resurrect the shadow.
func (r *Runtime) DeleteNative(id string) error {
	r.forgotten.Store(id, time.Now())
	r.persistTombstones()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, r.cmd, "conversations", "clean", "--yes", id).CombinedOutput()
	if err != nil {
		return fmt.Errorf("agy delete %s: %w: %s", id, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (r *Runtime) tombstonePath() string {
	return filepath.Join(r.root, ".tombstones.json")
}

func (r *Runtime) forgottenHas(id string) bool {
	v, ok := r.forgotten.Load(id)
	if !ok {
		return false
	}
	if time.Since(v.(time.Time)) > 24*time.Hour {
		r.forgotten.Delete(id)
		return false
	}
	return true
}

func (r *Runtime) LoadTombstones() {
	raw, err := os.ReadFile(r.tombstonePath())
	if err != nil {
		return
	}
	var entries map[string]time.Time
	if json.Unmarshal(raw, &entries) != nil {
		return
	}
	for id, ts := range entries {
		r.forgotten.Store(id, ts)
	}
}

func (r *Runtime) persistTombstones() {
	entries := map[string]time.Time{}
	r.forgotten.Range(func(k, v any) bool {
		entries[k.(string)] = v.(time.Time)
		return true
	})
	raw, err := json.Marshal(entries)
	if err != nil {
		return
	}
	_ = os.WriteFile(r.tombstonePath(), raw, 0o644)
}
