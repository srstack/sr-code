package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/hook"
)

// Runtime drives Antigravity CLI over ACP stdio, one worker per active
// session, and mirrors transcripts into a Claude-shaped shadow tree so
// discovery and the web renderer work identically to other backends.
type Runtime struct {
	cmd        string
	root       string // usher-owned shadow sessions dir
	logger     *slog.Logger
	models     *ModelCatalog
	hooks      *hook.Manager
	maxLive    int
	MCPServers []acp.MCPServer

	mu        sync.Mutex
	syncMu    sync.Mutex
	workers   map[string]*worker
	starting  int
	forgotten sync.Map // session id -> time.Time tombstone
	syncSeen  sync.Map // session id -> "updated|title" for blank native sessions
	lastSync  atomic.Int64
}

type worker struct {
	conn     *acp.Conn
	id       string
	cwd      string
	model    string // base model id
	effort   string // thought_level
	review   bool
	busy     bool
	lastUsed time.Time
}

func NewRuntime(cmd, root string, maxLive int, hooks *hook.Manager, logger *slog.Logger) *Runtime {
	if logger == nil {
		logger = slog.Default()
	}
	if maxLive <= 0 {
		maxLive = 8
	}
	return &Runtime{
		cmd: cmd, root: root, logger: logger,
		models: &ModelCatalog{Cmd: cmd}, hooks: hooks, maxLive: maxLive,
		workers: map[string]*worker{},
	}
}

func (r *Runtime) Models() *ModelCatalog { return r.models }

func (r *Runtime) releaseStart() {
	r.mu.Lock()
	r.starting--
	r.mu.Unlock()
}

func (r *Runtime) reserve() (*worker, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.workers)+r.starting < r.maxLive {
		r.starting++
		return nil, nil
	}
	var victimID string
	var victim *worker
	for id, w := range r.workers {
		if w.busy {
			continue
		}
		if victim == nil || w.lastUsed.Before(victim.lastUsed) {
			victimID, victim = id, w
		}
	}
	if victim == nil {
		return nil, fmt.Errorf("maximum live agy sessions (%d) are all busy", r.maxLive)
	}
	delete(r.workers, victimID)
	r.starting++
	return victim, nil
}

func (r *Runtime) closeWorker(w *worker) {
	if w == nil || w.conn == nil {
		return
	}
	if w.id != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = w.conn.SessionClose(ctx, w.id)
		cancel()
	}
	_ = w.conn.Close()
}

func (r *Runtime) hasWorker(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.workers[id]
	return ok
}

// hasLiveWorker reports whether a cached worker for id still has a running
// ACP child (busy or idle). Dead map entries from finished turns are ignored.
func (r *Runtime) hasLiveWorker(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return workerOwnsShadow(r.workers[id])
}

func workerOwnsShadow(w *worker) bool {
	if w == nil || w.conn == nil {
		return false
	}
	if w.busy {
		return true
	}
	select {
	case <-w.conn.Done():
		return false
	default:
		return true
	}
}

func (r *Runtime) spawn(ctx context.Context, id, cwd string) (*worker, error) {
	w := &worker{id: id, cwd: cwd, lastUsed: time.Now()}
	conn, err := acp.StartWorker(r.cmd, []string{"acp"}, cwd, r.hooks)
	if err != nil {
		return nil, err
	}
	w.conn = conn
	if err := conn.Initialize(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("agy acp initialize: %w", err)
	}
	return w, nil
}

func splitAgyModel(raw string) (base, effort string) {
	base, effort, _ = strings.Cut(raw, "#")
	if effort == "" {
		if m := agyVariantRE.FindStringSubmatch(base); len(m) == 3 {
			base, effort = m[1], m[2]
		}
	}
	return base, effort
}

func (w *worker) modelRef() string {
	if w.model == "" {
		return ""
	}
	if w.effort != "" {
		return w.model + "#" + w.effort
	}
	return w.model
}

func (r *Runtime) defaultModelEffort(ctx context.Context) (string, string) {
	m, _ := r.models.DefaultModel(ctx)
	e, _ := r.models.DefaultEffort(ctx, m)
	return m, e
}

func (r *Runtime) applyModel(ctx context.Context, w *worker, model string) error {
	if model == "" || model == "default" {
		return nil
	}
	base, effort := splitAgyModel(model)
	if base != "" && base != "default" && base != w.model {
		settings, err := w.conn.SessionSetConfigOption(ctx, w.id, "model", base)
		if err != nil {
			return fmt.Errorf("agy set model %q: %w", base, err)
		}
		w.model, w.effort = base, settings["thought_level"]
	}
	if effort != "" && effort != w.effort {
		settings, err := w.conn.SessionSetConfigOption(ctx, w.id, "thought_level", effort)
		if err != nil {
			return fmt.Errorf("agy set effort %q: %w", effort, err)
		}
		if settings["model"] != "" && settings["model"] != w.model {
			return fmt.Errorf("agy did not confirm selection %q", model)
		}
		w.effort = effort
	}
	return nil
}

func (r *Runtime) workerFor(ctx context.Context, id, cwd string) (*worker, error) {
	for {
		r.mu.Lock()
		w := r.workers[id]
		if w != nil {
			select {
			case <-w.conn.Done():
				delete(r.workers, id)
			default:
				if w.busy {
					r.mu.Unlock()
					return nil, errors.New("agy session already running")
				}
				w.busy = true
				w.lastUsed = time.Now()
				r.mu.Unlock()
				return w, nil
			}
		}
		r.mu.Unlock()

		victim, err := r.reserve()
		if err != nil {
			return nil, err
		}
		if victim != nil {
			r.closeWorker(victim)
		}
		w, err = r.spawn(ctx, id, cwd)
		if err != nil {
			r.releaseStart()
			return nil, err
		}
		raw, err := w.conn.SessionLoadResult(ctx, id, cwd, r.MCPServers...)
		if err != nil {
			r.releaseStart()
			w.conn.Close()
			return nil, fmt.Errorf("agy resume %s: %w", id, err)
		}
		w.review = currentMode(raw) == "auto"
		model, effort := parseLoadConfig(raw)
		if model == "" {
			model, _ = r.models.DefaultModel(ctx)
		}
		if effort == "" {
			effort, _ = r.models.DefaultEffort(ctx, model)
		}
		w.model, w.effort = model, effort
		r.mu.Lock()
		r.starting--
		if existing := r.workers[id]; existing != nil {
			r.mu.Unlock()
			r.closeWorker(w)
			continue
		}
		w.busy = true
		r.workers[id] = w
		r.mu.Unlock()
		return w, nil
	}
}

func (r *Runtime) Start(ctx context.Context, req backend.StartRequest) (string, <-chan backend.Event, error) {
	if req.Cwd == "" {
		var err error
		req.Cwd, err = os.Getwd()
		if err != nil {
			return "", nil, err
		}
	}
	victim, err := r.reserve()
	if err != nil {
		return "", nil, err
	}
	if victim != nil {
		r.closeWorker(victim)
	}
	w, err := r.spawn(ctx, "", req.Cwd)
	if err != nil {
		r.releaseStart()
		return "", nil, err
	}
	id, settings, err := w.conn.SessionNewWithMeta(ctx, req.Cwd, nil, r.MCPServers...)
	if err != nil || id == "" {
		r.releaseStart()
		w.conn.Close()
		if err == nil {
			err = errors.New("agy did not return a session id")
		}
		return "", nil, err
	}
	w.id = id
	w.review = settings["mode"] == "auto"
	w.model, w.effort = settings["model"], settings["thought_level"]
	if err := r.configure(ctx, w, req.Model, req.AutoReview); err != nil {
		r.releaseStart()
		w.conn.Close()
		return "", nil, err
	}
	if w.model == "" {
		w.model, w.effort = r.defaultModelEffort(ctx)
	}
	r.mu.Lock()
	r.starting--
	w.busy = true
	r.workers[id] = w
	r.mu.Unlock()
	req.PrepareSession(id)
	return id, r.runTurn(ctx, w, req.Prompt, true), nil
}

func (r *Runtime) Send(ctx context.Context, id, prompt, cwd string) (<-chan backend.Event, error) {
	return r.SendWithModel(ctx, id, prompt, cwd, "")
}

func (r *Runtime) SendWithModel(ctx context.Context, id, prompt, cwd, model string) (<-chan backend.Event, error) {
	w, err := r.workerFor(ctx, id, cwd)
	if err != nil {
		return nil, err
	}
	if err := r.configure(ctx, w, model, r.hooks != nil && r.hooks.IsAutoReview(id)); err != nil {
		r.mu.Lock()
		w.busy = false
		r.mu.Unlock()
		return nil, err
	}
	return r.runTurn(ctx, w, prompt, false), nil
}

// liveTurn writes Claude-shaped shadow lines while a turn streams and emits
// the equivalent raw events to the router's live assembler.
type liveTurn struct {
	sessionID    string
	cwd          string
	modelRef     string
	title        string
	ts           time.Time
	pendingThink strings.Builder
	pendingText  strings.Builder
	tools        map[string]acp.Update
	emitted      map[string]bool
	writeLine    func(raw json.RawMessage)
}

func newLiveTurn(sessionID, cwd, modelRef string, writeLine func(json.RawMessage)) *liveTurn {
	return &liveTurn{
		sessionID: sessionID, cwd: cwd, modelRef: modelRef,
		ts: time.Now().UTC(), tools: map[string]acp.Update{}, emitted: map[string]bool{},
		writeLine: writeLine,
	}
}

func (t *liveTurn) flushThought() {
	if t.pendingThink.Len() == 0 {
		return
	}
	text := t.pendingThink.String()
	t.pendingThink.Reset()
	raw := assistantLine(t.sessionID, thinkingBlocks(text), t.modelRef, time.Now().UTC(), "")
	if raw != nil {
		t.writeLine(raw)
	}
}

func (t *liveTurn) flushText() {
	if t.pendingText.Len() == 0 {
		return
	}
	text := t.pendingText.String()
	t.pendingText.Reset()
	raw := assistantLine(t.sessionID, textBlocks(text), t.modelRef, time.Now().UTC(), "")
	if raw != nil {
		t.writeLine(raw)
	}
}

func (t *liveTurn) flushAssistant() {
	t.flushThought()
	t.flushText()
}

func (t *liveTurn) emitTool(id string) {
	if id == "" || t.emitted[id] {
		return
	}
	u, ok := t.tools[id]
	if !ok {
		return
	}
	t.emitted[id] = true
	ts := time.Now().UTC()
	if raw := assistantLine(t.sessionID, toolBlocks(u), t.modelRef, ts, ""); raw != nil {
		t.writeLine(raw)
	}
	if raw := toolResultLine(t.sessionID, t.cwd, u, ts, ""); raw != nil {
		t.writeLine(raw)
	}
}

func (t *liveTurn) feed(u acp.Update) {
	switch u.SessionUpdate {
	case "agent_thought_chunk":
		t.flushText()
		if txt := u.Text(); txt != "" {
			t.pendingThink.WriteString(txt)
		}
	case "agent_message_chunk":
		t.flushThought()
		if txt := u.Text(); txt != "" {
			t.pendingText.WriteString(txt)
		}
	case "tool_call":
		t.flushAssistant()
		cur := t.tools[u.ToolCallID]
		cur.MergeTool(u)
		t.tools[u.ToolCallID] = cur
		if cur.Status == "completed" || cur.Status == "failed" {
			t.emitTool(u.ToolCallID)
		}
	case "tool_call_update":
		t.flushAssistant()
		cur := t.tools[u.ToolCallID]
		cur.MergeTool(u)
		t.tools[u.ToolCallID] = cur
		if cur.Status == "completed" || cur.Status == "failed" {
			t.emitTool(u.ToolCallID)
		}
	case "session_info_update":
		if u.Title != "" && u.Title != t.title {
			t.title = u.Title
			ts := time.Now().UTC()
			raw := mustJSON(map[string]any{
				"type":      "ai-title",
				"aiTitle":   u.Title,
				"sessionId": t.sessionID,
				"timestamp": ts,
				"uuid":      stableUUID("agy-title", t.sessionID, u.Title),
			})
			if raw != nil {
				t.writeLine(raw)
			}
		}
	}
}

func (r *Runtime) runTurn(ctx context.Context, w *worker, prompt string, fresh bool) <-chan backend.Event {
	out := make(chan backend.Event, 64)
	go func() {
		defer close(out)
		emit := func(ev backend.Event) bool {
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		finished := false
		defer func() {
			r.mu.Lock()
			w.busy = false
			w.lastUsed = time.Now()
			r.mu.Unlock()
			if finished {
				// The router can start the next queued prompt as soon as
				// it receives this event. Release the worker first.
				emit(backend.Event{Type: backend.EventProcessExit, Raw: json.RawMessage(`{"code":0}`)})
			}
		}()
		emitErr := func(msg string, unconfirmed bool) {
			r.logger.Warn("agy turn error", "session", w.id, "err", msg)
			raw, _ := json.Marshal(backend.ErrorPayload{Message: msg})
			emit(backend.Event{Type: backend.EventError, Raw: raw, Unconfirmed: unconfirmed})
		}

		path := logPath(r.root, w.cwd, w.id)
		appendLine := func(raw json.RawMessage) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.workers[w.id] == w {
				if err := appendShadow(path, raw); err != nil {
					r.logger.Warn("agy shadow append failed", "session", w.id, "err", err)
				}
			}
		}
		started, _ := json.Marshal(backend.ProcessStartedPayload{Cwd: w.cwd, Fresh: fresh})
		if !emit(backend.Event{Type: backend.EventProcessStarted, Raw: started}) {
			return
		}
		userRaw := userLine(w.id, w.cwd, prompt, time.Now().UTC(), "")
		if userRaw != nil {
			appendLine(userRaw)
			if !emit(backend.Event{Type: "user", Raw: userRaw}) {
				return
			}
		}

		emitLine := func(raw json.RawMessage) {
			if len(raw) == 0 {
				return
			}
			appendLine(raw)
			var head struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(raw, &head)
			if head.Type == "" {
				head.Type = "assistant"
			}
			emit(backend.Event{Type: head.Type, Raw: raw})
		}
		lt := newLiveTurn(w.id, w.cwd, w.modelRef(), emitLine)

		var used, size int64
		var usage *core.TokenUsage
		pending := jobs{}
		finish := func(observed bool, err error) {
			lt.flushAssistant()
			// Emit any tool call that never produced a completion update.
			for id, u := range lt.tools {
				if !lt.emitted[id] {
					if u.Status == "" {
						u.Status = "failed"
						lt.tools[id] = u
					}
					lt.emitTool(id)
				}
			}
			now := time.Now().UTC()
			if usage != nil {
				appendLine(usageLine(w.id, usage, now))
			}
			complete := turnCompleteLine(w.id, now, "")
			appendLine(complete)
			appendLine(syncMetaLine(w.id, now.Unix(), "", now))
			if err != nil && ctx.Err() == nil {
				emitErr("agy turn failed: "+err.Error(), !observed)
			}
			rt := core.SessionRuntime{Model: w.model, Effort: w.effort, ContextTokens: used, ContextWindow: size}
			raw, _ := json.Marshal(rt)
			emit(backend.Event{Type: backend.EventRuntime, Raw: raw})
			finished = true
		}

		observed, err := w.conn.StreamPrompt(ctx, w.id, prompt, func(u acp.Update) {
			if u.SessionUpdate == "plan" {
				emit(backend.Event{Type: backend.EventPlan, Raw: u.Entries})
				return
			}
			if u.SessionUpdate == "config_option_update" {
				if model, effort := parseOptions(u.ConfigOptions); model != "" {
					w.model, w.effort = model, effort
					lt.modelRef = w.modelRef()
				}
				return
			}
			if u.SessionUpdate == "usage_update" {
				if u.Used > 0 || u.Size > 0 {
					used, size = u.Used, u.Size
				}
				if latest := turnUsage(u.Meta); latest != nil {
					usage = latest
				}
				lt.flushAssistant()
				emit(backend.Progress(pending.status(true)))
				return
			}
			lt.feed(u)
			switch u.SessionUpdate {
			case "tool_call":
				// Show the pending call now. Only the completed call and
				// its result are persisted by emitTool.
				if !lt.emitted[u.ToolCallID] && u.ToolCallID != "" {
					raw := assistantLine(w.id, toolBlocks(u), lt.modelRef, time.Now().UTC(), "")
					emit(backend.Event{Type: "assistant", Raw: raw})
				}
			case "agent_thought_chunk":
				emit(backend.ThinkingStatus())
			case "agent_message_chunk":
				if text := u.Text(); text != "" {
					emit(backend.TextDelta(text))
				}
			}
			if u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update" {
				pending.observe(lt.tools[u.ToolCallID], time.Now())
				emit(backend.Progress(pending.status(false)))
			}
		})
		if ctx.Err() == nil {
			finish(observed, err)
		}
	}()
	return out
}

func (r *Runtime) Has(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.workers[sessionID]
	return ok && w.busy
}

func (r *Runtime) LiveSessions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.workers))
	for id, w := range r.workers {
		if w.busy {
			out = append(out, id)
		}
	}
	return out
}

func (r *Runtime) Interrupt(sessionID string) error {
	r.mu.Lock()
	w := r.workers[sessionID]
	r.mu.Unlock()
	if w == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return w.conn.Cancel(ctx, sessionID)
}

func (r *Runtime) Kill(sessionID string) error {
	r.mu.Lock()
	w := r.workers[sessionID]
	delete(r.workers, sessionID)
	r.mu.Unlock()
	if w != nil {
		r.closeWorker(w)
	}
	return nil
}

func (r *Runtime) Shutdown() {
	r.mu.Lock()
	workers := make([]*worker, 0, len(r.workers))
	for _, w := range r.workers {
		workers = append(workers, w)
	}
	r.workers = map[string]*worker{}
	r.mu.Unlock()
	for _, w := range workers {
		r.closeWorker(w)
	}
}

func currentMode(raw json.RawMessage) string {
	var doc struct {
		Modes         struct{ CurrentModeID string }
		ConfigOptions []struct {
			ID           string
			CurrentValue any
		}
	}
	json.Unmarshal(raw, &doc)
	for _, o := range doc.ConfigOptions {
		if o.ID == "mode" {
			v, _ := o.CurrentValue.(string)
			return v
		}
	}
	return doc.Modes.CurrentModeID
}

func (r *Runtime) configure(ctx context.Context, w *worker, model string, review bool) error {
	if err := r.applyModel(ctx, w, model); err != nil {
		return err
	}
	if w.review == review {
		return nil
	}
	mode := "default"
	if review {
		if !w.conn.AutoReview {
			return errors.New("Antigravity does not advertise automatic review")
		}
		mode = "auto"
	}
	if _, err := w.conn.SessionSetConfigOption(ctx, w.id, "mode", mode); err != nil {
		return fmt.Errorf("set Antigravity review mode: %w", err)
	}
	w.review = review
	return nil
}
