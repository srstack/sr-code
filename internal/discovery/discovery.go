// Package discovery scans Claude Code's projects directory and watches it for
// changes, exposing the set of known sessions.
//
// Sessions are not "owned" by usher: discovery is purely observational. A
// session jsonl file appearing on disk is enough; usher does not need to have
// launched the Claude Code process.
package discovery

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/nexustar/usher/internal/core"
)

type Discovery struct {
	sources []Source
	logger  *slog.Logger
	watcher *fsnotify.Watcher

	mu               sync.RWMutex
	sessions         map[string]core.Session        // by id
	paths            map[string]string              // id -> path
	automationOwners map[string]map[string]struct{} // monitor key -> declaring sessions

	pendingMu      sync.Mutex
	pendingUpserts map[string]*time.Timer // debounced write-burst coalescing
}

// NewMulti builds a Discovery that scans and watches several backend layouts at
// once (Claude Code and Codex), merging them into one session view. Each session
// is tagged with the Backend of the Source that found it; the Source decides
// which files are sessions and how to read them, everything else — scanning,
// watching, caching — is backend-agnostic.
func NewMulti(logger *slog.Logger, sources ...Source) (*Discovery, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Discovery{
		sources:        sources,
		logger:         logger,
		watcher:        w,
		sessions:       map[string]core.Session{},
		paths:          map[string]string{},
		pendingUpserts: map[string]*time.Timer{},
	}, nil
}

// sourceFor returns the Source that owns path — the one whose Root contains it
// and whose IsSessionFile accepts it — or nil if path is not a session log.
func (d *Discovery) sourceFor(path string) Source {
	for _, s := range d.sources {
		root := s.Root()
		if path == root || strings.HasPrefix(path, root+string(os.PathSeparator)) {
			if s.IsSessionFile(path) {
				return s
			}
		}
	}
	return nil
}

// Start performs an initial scan, registers fsnotify watches on the root and
// every existing project subdirectory, and spawns the watch goroutine.
func (d *Discovery) Start(ctx context.Context) error {
	if err := d.scan(); err != nil {
		return err
	}
	if err := d.addWatches(); err != nil {
		return err
	}
	go d.run(ctx)
	return nil
}

// scan walks every source's root once and upserts each session file found.
func (d *Discovery) scan() error {
	for _, s := range d.sources {
		_ = filepath.Walk(s.Root(), func(path string, info os.FileInfo, err error) error {
			if err != nil {
				// Best-effort: skip unreadable subtrees.
				return nil
			}
			if info.IsDir() {
				return nil
			}
			if s.IsSessionFile(path) {
				d.upsert(path)
			}
			return nil
		})
	}
	return nil
}

// addWatches registers watches on each source's root and every existing subdir,
// so new files are seen no matter which project (or, for Codex, which date
// partition) they appear under. A missing root (e.g. Codex never used) is
// skipped, not fatal.
func (d *Discovery) addWatches() error {
	for _, s := range d.sources {
		root := s.Root()
		if err := d.watcher.Add(root); err != nil {
			d.logger.Warn("watch root", "path", root, "err", err)
			continue
		}
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if info.IsDir() && path != root {
				if err := d.watcher.Add(path); err != nil {
					d.logger.Warn("watch subdir", "path", path, "err", err)
				}
			}
			return nil
		})
	}
	return nil
}

// Upsert synchronously ingests the session file at path. fsnotify would pick
// it up anyway; callers that are about to hand out the session id (fork) call
// this so the id resolves immediately instead of racing the watcher.
func (d *Discovery) Upsert(path string) { d.upsert(path) }

// Refresh ingests a completed turn before the creation overlay disappears.
// A new session can finish before the first debounced write is observed.
func (d *Discovery) Refresh(backend, id string) {
	if path, ok := d.Path(id); ok {
		d.upsert(path)
		return
	}
	for _, s := range d.sources {
		if lookup, ok := s.(interface{ LookupSession(string) string }); ok && s.Backend() == backend {
			if path := lookup.LookupSession(id); path != "" {
				d.upsert(path)
				return
			}
		}
	}
}

// IsExternallyArchived reports whether a source's native metadata marks id as
// archived (e.g. dsh's workspace.json). It is read on demand so changes made
// in the native UI take effect without a usher restart.
func (d *Discovery) IsExternallyArchived(id string) bool {
	if id == "" {
		return false
	}
	for _, s := range d.sources {
		if ea, ok := s.(ExternalArchiver); ok && ea.IsExternallyArchived(id) {
			return true
		}
	}
	return false
}

// upsert reads and caches a jsonl file's metadata. Known sessions are re-read
// when the file changes so cumulative usage stays current in the projection.
func (d *Discovery) upsert(path string) {
	src := d.sourceFor(path)
	if src == nil {
		return
	}
	id := src.SessionID(path)
	if id == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		return
	}

	d.mu.RLock()
	existing, known := d.sessions[id]
	bound := d.paths[id]
	d.mu.RUnlock()

	if known {
		// If two mirrors ever report the same id, the binding follows the
		// newest file so the transcript (and send routing, via Backend) tracks
		// the active copy; events from an older mirror are ignored entirely so
		// they can't contaminate the cached metadata.
		if bound != "" && path != bound {
			if bfi, statErr := os.Stat(bound); statErr == nil && !info.ModTime().After(bfi.ModTime()) {
				return
			}
			d.mu.Lock()
			d.paths[id] = path
			d.mu.Unlock()
			existing.Backend = src.Backend()
		}
		existing.LastEventAt = info.ModTime()
		// cwd/prompt/title land in jsonl written after the file appears; re-read
		// while any is empty. Codex has no ai-title, so exclude it from the
		// title re-read. Placeholder titles ("New session", written by
		// opencode before it generates the real one) also force the full read
		// so the real title replaces them when it lands.
		needTitle := (existing.Title == "" || isPlaceholderTitle(existing.Title)) && existing.Backend != "codex"
		// Fully-known sessions need only the file's TAIL on each burst: last
		// activity + the latest usage. A full re-parse of a large transcript
		// on every write burst is what made the UI feel slow.
		if !needTitle && existing.Cwd != "" && existing.Prompt != "" {
			if tr, ok := src.(TailMetaReader); ok {
				if meta, err := tr.ReadMetaTail(path); err == nil {
					applySubagentMeta(&existing, meta)
					if meta.LastEventAt.After(existing.LastEventAt) {
						existing.LastEventAt = meta.LastEventAt
					}
					existing.Runtime.MergeModel(meta.Runtime.Model, meta.Runtime.Effort)
					if meta.Runtime.ContextTokens > 0 {
						existing.Runtime.ContextTokens = meta.Runtime.ContextTokens
					}
					if meta.Runtime.ContextWindow > 0 {
						existing.Runtime.ContextWindow = meta.Runtime.ContextWindow
					}
					d.mu.Lock()
					d.sessions[id] = existing
					d.mu.Unlock()
					return
				}
			}
		}
		meta, err := src.ReadMeta(path)
		if errors.Is(err, ErrSkipSession) {
			return
		}
		if err == nil {
			// The first user event can arrive after the rollout header.
			if existing.IsAutomation || meta.IsAutomation {
				existing.ParentID = meta.ParentID
			}
			existing.IsAutomation = meta.IsAutomation
			existing.AutomationKey = meta.AutomationKey
			// Claude's status-line callback is the authoritative source for the
			// context window because it includes the effective max — a later
			// fsnotify scan must not erase a captured window. That guard
			// covers ONLY the window: model/effort/tokens still merge, or a
			// turn whose runtime event arrived first would never show usage.
			// MERGE rather than replace: a runtime event (e.g. opencode's
			// step_finish) carries fresher usage than a meta read taken before
			// the turn settled, and wholesale replacement erased it.
			protectWindow := existing.Backend == "claude" && existing.Runtime.ContextWindow > 0
			existing.Runtime.MergeModel(meta.Runtime.Model, meta.Runtime.Effort)
			if meta.Runtime.ContextTokens > 0 {
				existing.Runtime.ContextTokens = meta.Runtime.ContextTokens
			}
			if !protectWindow && meta.Runtime.ContextWindow > 0 {
				existing.Runtime.ContextWindow = meta.Runtime.ContextWindow
			}
			if existing.Cwd == "" || existing.Prompt == "" || existing.LastInputAt.IsZero() || needTitle {
				if existing.Cwd == "" {
					existing.Cwd = meta.Cwd
				}
				if existing.Title == "" {
					existing.Title = meta.Title
				} else if meta.Title != "" && meta.Title != existing.Title {
					// ai-title is the backend's own session title and it
					// legitimately changes after creation (opencode writes a
					// "New session" placeholder first, generates the real
					// title after the first turn). Follow those updates;
					// user renames still win via sessionmeta's custom title.
					existing.Title = meta.Title
				}
				if existing.Prompt == "" {
					existing.Prompt = meta.Prompt
				}
				if existing.StartedAt.IsZero() {
					existing.StartedAt = meta.StartedAt
				}
				if existing.LastInputAt.IsZero() {
					existing.LastInputAt = meta.LastInputAt
				}
			}
			applySubagentMeta(&existing, meta)
		}
		d.mu.Lock()
		d.sessions[id] = existing
		if err == nil {
			d.setAutomationJobs(id, meta.AutomationJobs)
		}
		d.mu.Unlock()
		return
	}

	meta, err := src.ReadMeta(path)
	if errors.Is(err, ErrSkipSession) {
		return
	}
	if err != nil {
		d.logger.Warn("read session meta", "path", path, "err", err)
		return
	}
	sess := core.Session{
		ID:            id,
		ParentID:      meta.ParentID,
		IsSubagent:    meta.IsSubagent,
		IsAutomation:  meta.IsAutomation,
		AutomationKey: meta.AutomationKey,
		AgentName:     meta.AgentName,
		Cwd:           meta.Cwd,
		Title:         meta.Title,
		Prompt:        meta.Prompt,
		Status:        core.StatusIdle,
		StartedAt:     meta.StartedAt,
		LastEventAt:   info.ModTime(),
		LastInputAt:   meta.LastInputAt,
		Backend:       src.Backend(),
		Runtime:       meta.Runtime,
	}
	if sess.StartedAt.IsZero() {
		sess.StartedAt = info.ModTime()
	}
	applySubagentMeta(&sess, meta)

	d.mu.Lock()
	d.sessions[id] = sess
	d.setAutomationJobs(id, meta.AutomationJobs)
	d.paths[id] = path
	d.mu.Unlock()
}

// applySubagentMeta fills structural metadata that may arrive after the file's
// Create event. Never clear an already-known relationship on a partial read.
func applySubagentMeta(sess *core.Session, meta core.SessionMeta) {
	if !meta.IsSubagent {
		return
	}
	sess.IsSubagent = true
	sess.IsAutomation = false
	if meta.ParentID != "" {
		sess.ParentID = meta.ParentID
	}
	if meta.AgentName != "" {
		sess.AgentName = meta.AgentName
	}
	// Human names (Codex nicknames, Claude attributionAgent) beat the task
	// prompt. Opaque agent-<hash> ids deliberately fall through to Prompt.
	if sess.AgentName != "" && !strings.HasPrefix(sess.AgentName, "agent-") {
		sess.Title = sess.AgentName
	}
}

func (d *Discovery) remove(path string) {
	src := d.sourceFor(path)
	if src == nil {
		return
	}
	// Codex ≥0.137 compresses rollouts in place: it writes X.jsonl.zst (skipped
	// while the plain sibling exists) and then deletes X.jsonl. No event fires
	// for the surviving .zst, so removing outright would unlist the session
	// until the next scan — rebind to the alternate form instead.
	if strings.HasSuffix(path, ".jsonl") {
		if twin := path + ".zst"; src.IsSessionFile(twin) {
			if _, err := os.Stat(twin); err == nil {
				d.upsert(twin)
				return
			}
		}
	}
	d.Remove(src.SessionID(path))
}

// Remove forgets a session by id. fsnotify would pick a file deletion up
// anyway; callers that delete the jsonl themselves call this so the id stops
// resolving immediately instead of racing the watcher (mirror of Upsert).
func (d *Discovery) Remove(id string) {
	if id == "" {
		return
	}
	d.mu.Lock()
	delete(d.sessions, id)
	d.setAutomationJobs(id, nil)
	delete(d.paths, id)
	d.mu.Unlock()
}

// MarkInput advances a session's input clock to t without reading the file, so
// ordering reflects "last talked to" the instant usher sends. No-op for an
// unknown id (seeded from content at first-sight) and never moves backwards.
func (d *Discovery) MarkInput(id string, t time.Time) {
	if id == "" || t.IsZero() {
		return
	}
	d.mu.Lock()
	if s, ok := d.sessions[id]; ok && t.After(s.LastInputAt) {
		s.LastInputAt = t
		d.sessions[id] = s
	}
	d.mu.Unlock()
}

// UpdateRuntime merges newly observed model/context fields into the cached
// snapshot. It returns false when discovery has not seen the session yet.
func (d *Discovery) UpdateRuntime(id string, runtime core.SessionRuntime) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.sessions[id]
	if !ok {
		return false
	}
	s.Runtime.MergeModel(runtime.Model, runtime.Effort)
	if runtime.ContextTokens > 0 {
		s.Runtime.ContextTokens = runtime.ContextTokens
	}
	if runtime.ContextWindow > 0 {
		s.Runtime.ContextWindow = runtime.ContextWindow
	}
	d.sessions[id] = s
	return true
}

func (d *Discovery) run(ctx context.Context) {
	defer d.watcher.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-d.watcher.Events:
			if !ok {
				return
			}
			d.handle(ev)
		case err, ok := <-d.watcher.Errors:
			if !ok {
				return
			}
			d.logger.Warn("fsnotify error", "err", err)
		}
	}
}

func (d *Discovery) handle(ev fsnotify.Event) {
	switch {
	case ev.Op.Has(fsnotify.Create):
		info, err := os.Stat(ev.Name)
		if err != nil {
			return
		}
		if info.IsDir() {
			// Walk the new tree: MkdirAll may have created nested dirs
			// (e.g. 2026/07/01/) before fsnotify delivered this event,
			// so we must watch subdirs and ingest files that already exist.
			_ = filepath.Walk(ev.Name, func(path string, fi os.FileInfo, err error) error {
				if err != nil {
					return nil
				}
				if fi.IsDir() {
					if err := d.watcher.Add(path); err != nil {
						d.logger.Warn("watch new subdir", "path", path, "err", err)
					}
				} else {
					d.upsert(path)
				}
				return nil
			})
			return
		}
		d.upsert(ev.Name) // upsert resolves the owning source, no-ops if none
	case ev.Op.Has(fsnotify.Write):
		// Writes arrive in bursts during streaming (every few hundred ms per
		// active turn, and each append is one event). Re-reading the whole
		// transcript per append is the hot path that makes the UI feel slow —
		// coalesce each file's burst into a single upsert after it settles.
		d.scheduleUpsert(ev.Name)
	case ev.Op.Has(fsnotify.Remove), ev.Op.Has(fsnotify.Rename):
		d.remove(ev.Name)
	}
}

// scheduleUpsert debounces per-path upserts: resets a short timer on every
// write so a stream of appends costs one re-read, not one per append.
func (d *Discovery) scheduleUpsert(path string) {
	d.pendingMu.Lock()
	defer d.pendingMu.Unlock()
	if t, ok := d.pendingUpserts[path]; ok {
		t.Stop()
	}
	d.pendingUpserts[path] = time.AfterFunc(350*time.Millisecond, func() {
		d.pendingMu.Lock()
		delete(d.pendingUpserts, path)
		d.pendingMu.Unlock()
		d.upsert(path)
	})
}

// List returns root sessions sorted by most recent activity. Subagents are
// discoverable by id but hidden from default listings.
func (d *Discovery) List() []core.Session {
	all := d.ListAll()
	out := all[:0]
	for _, s := range all {
		if !s.IsSubagent {
			out = append(out, s)
		}
	}
	return out
}

// A watcher may predate its parent's discovery or outlive it. Index only
// recorded setup calls, so listing many runs never rescans all transcripts.
// Caller holds d.mu. A conflicting declaration leaves the run independent.
func (d *Discovery) setAutomationJobs(id string, jobs []string) {
	for key, owners := range d.automationOwners {
		delete(owners, id)
		if len(owners) == 0 {
			delete(d.automationOwners, key)
		}
	}
	for _, key := range jobs {
		if d.automationOwners == nil {
			d.automationOwners = make(map[string]map[string]struct{})
		}
		if d.automationOwners[key] == nil {
			d.automationOwners[key] = make(map[string]struct{})
		}
		d.automationOwners[key][id] = struct{}{}
	}
}

// Resolve on the returned copy. Do not turn an inferred link into a
// persistent parent ID when a subsequent scan removes the declaration.
func (d *Discovery) resolveSession(s *core.Session) {
	resolveTitle(s)
	if !s.IsAutomation || s.ParentID != "" || s.AutomationKey == "" {
		return
	}
	owners := d.automationOwners[s.AutomationKey]
	if len(owners) == 1 {
		for id := range owners {
			s.ParentID = id
		}
	}
}

// ListAll includes read-only subagent transcripts.
func (d *Discovery) ListAll() []core.Session {
	d.mu.RLock()
	out := make([]core.Session, 0, len(d.sessions))
	for _, s := range d.sessions {
		d.resolveSession(&s)
		out = append(out, s)
	}
	d.mu.RUnlock()
	core.SortByActivity(out)
	return out
}

// Get returns a session by ID. The bool is false if not found.
func (d *Discovery) Get(id string) (core.Session, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	s, ok := d.sessions[id]
	if ok {
		d.resolveSession(&s)
	}
	return s, ok
}

// isPlaceholderTitle reports backend-written placeholder titles that must
// not stick: opencode labels fresh sessions "New session" until its first
// turn completes and the real title is generated.
func isPlaceholderTitle(t string) bool {
	return t == "" || t == "New session" || t == "Untitled" || t == "(untitled)"
}

// resolveTitle fills Title from Prompt when no ai-title has been seen yet.
func resolveTitle(s *core.Session) {
	if s.Title == "" && s.Prompt != "" {
		s.Title = s.Prompt
	}
}

// Path returns the on-disk jsonl path for a session ID.
func (d *Discovery) Path(id string) (string, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	p, ok := d.paths[id]
	return p, ok
}
