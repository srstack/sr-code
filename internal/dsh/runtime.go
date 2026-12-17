package dsh

// ACP runtime for dsh: one `dsh --profile acp` child per active session.
// dsh's session store is single-writer — a session open in the embedded web
// UI holds a write handle, and ACP resume then fails with "already owned by
// an active write handle"; the error is surfaced verbatim so the user knows
// to close it there first. The transcript of record stays the on-disk event
// log (Transcript); ACP updates feed only the live view.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/core"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/hook"
)

type Runtime struct {
	cmd     string
	logger  *slog.Logger
	hooks   *hook.Manager
	maxLive int

	mu       sync.Mutex
	workers  map[string]*worker
	starting int
}

type worker struct {
	conn     *acp.Conn
	id       string
	cwd      string
	busy     bool
	lastUsed time.Time
}

func NewRuntime(cmd string, hooks *hook.Manager, logger *slog.Logger) *Runtime {
	return NewRuntimeWithMaxLive(cmd, hooks, 8, logger)
}

// NewRuntimeWithMaxLive builds a runtime bounded to maxLive idle-or-busy ACP
// child processes; the least-recently-used idle worker is evicted on demand.
func NewRuntimeWithMaxLive(cmd string, hooks *hook.Manager, maxLive int, logger *slog.Logger) *Runtime {
	if logger == nil {
		logger = slog.Default()
	}
	if maxLive <= 0 {
		maxLive = 8
	}
	return &Runtime{cmd: cmd, logger: logger, hooks: hooks, maxLive: maxLive, workers: map[string]*worker{}}
}

func (r *Runtime) releaseStart() {
	r.mu.Lock()
	r.starting--
	r.mu.Unlock()
}

// reserve makes room for a new ACP worker, evicting the least-recently-used
// idle one when at capacity. The returned victim has already been removed
// from the map and must be closed by the caller.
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
		return nil, fmt.Errorf("maximum live dsh sessions (%d) are all busy", r.maxLive)
	}
	delete(r.workers, victimID)
	r.starting++
	return victim, nil
}

// closeWorker closes one ACP session cleanly (flush + descendant teardown) and
// then terminates its child process.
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

func (r *Runtime) spawn(ctx context.Context, id, cwd string) (*worker, error) {
	w := &worker{id: id, cwd: cwd, lastUsed: time.Now()}
	conn, err := acp.Start(ctx, r.cmd, []string{"--profile", "acp"}, cwd, nil, func(reqID json.RawMessage, m acp.ServerRequest) {
		r.handleServerRequest(w, reqID, m)
	})
	if err != nil {
		return nil, err
	}
	w.conn = conn
	if err := conn.Initialize(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("dsh acp initialize: %w", err)
	}
	return w, nil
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
		if err := w.conn.SessionResume(ctx, id, cwd); err != nil {
			r.releaseStart()
			w.conn.Close()
			return nil, fmt.Errorf("dsh resume %s: %w", id, err)
		}
		r.mu.Lock()
		r.starting--
		if existing := r.workers[id]; existing != nil {
			r.mu.Unlock()
			r.closeWorker(w)
			return existing, nil
		}
		r.workers[id] = w
		r.mu.Unlock()
		return w, nil
	}
}

// Start creates a new dsh session and runs the first turn.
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
	id, err := w.conn.SessionNew(ctx, req.Cwd)
	if err != nil || id == "" {
		r.releaseStart()
		w.conn.Close()
		if err == nil {
			err = errors.New("dsh did not return a session id")
		}
		return "", nil, err
	}
	w.id = id
	r.mu.Lock()
	r.starting--
	r.workers[id] = w
	r.mu.Unlock()
	return id, r.runTurn(ctx, w, req.Prompt, true), nil
}

func (r *Runtime) Send(ctx context.Context, id, prompt, cwd string) (<-chan backend.Event, error) {
	w, err := r.workerFor(ctx, id, cwd)
	if err != nil {
		return nil, err
	}
	return r.runTurn(ctx, w, prompt, false), nil
}

// runTurn executes one prompt and streams display events until it ends. dsh
// writes its own event log; deltas, tool cards, and usage are emitted live,
// and the disk transcript is the truth at turn end.
func (r *Runtime) runTurn(ctx context.Context, w *worker, prompt string, fresh bool) <-chan backend.Event {
	out := make(chan backend.Event, 64)
	r.mu.Lock()
	w.busy = true
	w.lastUsed = time.Now()
	r.mu.Unlock()
	tr := newUpdateTranslator()

	updates := make(chan acp.Update, 256)
	w.conn.SetUpdateHandler(func(u acp.Update) {
		if u.SessionID == w.id {
			select {
			case updates <- u:
			default:
			}
		}
	})

	go func() {
		defer close(out)
		defer w.conn.SetUpdateHandler(nil)
		defer func() {
			r.mu.Lock()
			w.busy = false
			w.lastUsed = time.Now()
			r.mu.Unlock()
		}()

		emit := func(ev backend.Event) bool {
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		emitErr := func(msg string) {
			raw, _ := json.Marshal(backend.ErrorPayload{Message: msg})
			select {
			case out <- backend.Event{Type: backend.EventError, Raw: raw}:
			default:
			}
		}

		started, _ := json.Marshal(backend.ProcessStartedPayload{Cwd: w.cwd, Fresh: fresh})
		if !emit(backend.Event{Type: backend.EventProcessStarted, Raw: started}) {
			return
		}

		promptDone := make(chan error, 1)
		go func() {
			_, err := w.conn.Prompt(ctx, w.id, prompt)
			promptDone <- err
		}()
		for {
			select {
			case u := <-updates:
				for _, ev := range tr.translate(u) {
					if !emit(ev) {
						return
					}
				}
			case err := <-promptDone:
				if err != nil && ctx.Err() == nil {
					emitErr("dsh turn failed: " + err.Error())
				}
				exited, _ := json.Marshal(map[string]any{"code": 0})
				emit(backend.Event{Type: backend.EventProcessExit, Raw: exited})
				return
			case <-ctx.Done():
				return
			case <-w.conn.Done():
				emitErr("dsh acp process exited")
				return
			}
		}
	}()
	return out
}

// updateTranslator tracks in-flight tool calls within one turn so ACP's
// generic tool lifecycle can be rendered live as the same tool parts the
// disk transcript produces.
type updateTranslator struct {
	tools map[string]core.TurnPart
}

func newUpdateTranslator() *updateTranslator {
	return &updateTranslator{tools: map[string]core.TurnPart{}}
}

func (t *updateTranslator) translate(u acp.Update) []backend.Event {
	switch u.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk":
		if u.Text() == "" {
			return nil
		}
		raw, _ := json.Marshal(backend.PartDeltaPayload{Delta: u.Text()})
		return []backend.Event{{Type: backend.EventPartDelta, Raw: raw}}
	case "tool_call":
		name := u.Title
		if name == "" {
			name = "tool"
		}
		part := core.TurnPart{
			Type:       "tool",
			ToolName:   name,
			ToolTarget: toolTarget(name, string(u.RawInput)),
			ToolUseID:  u.ToolCallID,
			Time:       time.Now().UTC(),
		}
		if u.ToolCallID != "" {
			t.tools[u.ToolCallID] = part
		}
		return []backend.Event{partEvent(part)}
	case "tool_call_update":
		part, ok := t.tools[u.ToolCallID]
		if !ok {
			part = core.TurnPart{Type: "tool", ToolName: u.Title, ToolUseID: u.ToolCallID, Time: time.Now().UTC()}
			if part.ToolName == "" {
				part.ToolName = "tool"
			}
		}
		part.Content = u.ToolOutputText()
		part.Failed = u.Status == "failed"
		if part.Content == "" {
			if u.Status == "failed" {
				part.Content = "failed"
			} else {
				part.Content = "(no output)"
			}
		}
		delete(t.tools, u.ToolCallID)
		return []backend.Event{partEvent(part)}
	case "usage_update":
		if u.Used <= 0 && u.Size <= 0 {
			return nil
		}
		raw, _ := json.Marshal(core.SessionRuntime{ContextTokens: u.Used, ContextWindow: u.Size})
		return []backend.Event{{Type: backend.EventRuntime, Raw: raw}}
	}
	return nil
}

func partEvent(p core.TurnPart) backend.Event {
	raw, _ := json.Marshal(map[string]any{"role": "assistant", "ts": p.Time, "part": p})
	return backend.Event{Type: backend.EventPart, Raw: raw}
}

// handleServerRequest relays session/request_permission to usher's
// interaction UI and answers with the chosen option.
func (r *Runtime) handleServerRequest(w *worker, reqID json.RawMessage, m acp.ServerRequest) {
	if m.Method != "session/request_permission" {
		_ = w.conn.RespondError(reqID, -32601, "unsupported request: "+m.Method)
		return
	}
	var p acp.PermissionParams
	if json.Unmarshal(m.Params, &p) != nil {
		_ = w.conn.RespondError(reqID, -32602, "invalid permission params")
		return
	}
	allowAlways := false
	for _, o := range p.Options {
		if o.Kind == "allow_always" {
			allowAlways = true
		}
	}
	input := p.ToolCall.RawInput
	if len(input) == 0 {
		input, _ = json.Marshal(map[string]any{"title": p.ToolCall.Title, "kind": p.ToolCall.Kind})
	}
	resp, err := r.hooks.Submit(context.Background(), hook.Event{
		SessionID:   w.id,
		ToolUseID:   p.ToolCall.ToolCallID,
		Event:       "PermissionRequest",
		ToolName:    p.ToolCall.Title,
		ToolInput:   input,
		Cwd:         w.cwd,
		AllowAlways: allowAlways,
	})
	if err != nil {
		_ = w.conn.RespondError(reqID, -32000, err.Error())
		return
	}
	kind := "reject_once"
	if resp.Behavior == "allow" {
		if resp.Scope == "session" {
			kind = "allow_always"
		} else {
			kind = "allow_once"
		}
	}
	optionID := ""
	for _, o := range p.Options {
		if o.Kind == kind {
			optionID = o.OptionID
			break
		}
	}
	if optionID == "" && len(p.Options) > 0 {
		optionID = p.Options[0].OptionID
	}
	_ = w.conn.Respond(reqID, map[string]any{
		"outcome": map[string]any{"outcome": "selected", "optionId": optionID},
	})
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
	for id := range r.workers {
		out = append(out, id)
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
	r.closeWorker(w)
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
	var wg sync.WaitGroup
	for _, w := range workers {
		wg.Add(1)
		go func(w *worker) {
			defer wg.Done()
			r.closeWorker(w)
		}(w)
	}
	wg.Wait()
}
