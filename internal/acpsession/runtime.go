// Package acpsession drives agents that support the ACP new/resume,
// set_config_option and prompt lifecycle with native transcript storage.
package acpsession

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/hook"
)

// Profile describes the protocol differences between the agents.
// ModelChoice is optional. The default uses the literal ACP alias.
type Profile struct {
	Name        string
	Args        []string
	EffortID    string
	TextDeltas  bool
	ModelChoice func(group, item Choice) backend.Model
}

type Runtime struct {
	profile Profile
	cmd     string
	logger  *slog.Logger
	hooks   *hook.Manager
	maxLive int

	mu       sync.Mutex
	workers  map[string]*worker
	starting int
}

type worker struct {
	profile         Profile
	conn            *acp.Conn
	id              string
	cwd             string
	busy            bool
	lastUsed        time.Time
	config          sessionConfig
	permissions     context.Context
	stopPermissions context.CancelFunc
}

// NewRuntime limits the total number of warm and busy sessions.
func NewRuntime(profile Profile, cmd string, hooks *hook.Manager, maxLive int, logger *slog.Logger) *Runtime {
	if logger == nil {
		logger = slog.Default()
	}
	if maxLive <= 0 {
		maxLive = 8
	}
	return &Runtime{profile: profile, cmd: cmd, logger: logger, hooks: hooks, maxLive: maxLive, workers: map[string]*worker{}}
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
		return nil, fmt.Errorf("maximum live %s sessions (%d) are all busy", r.profile.Name, r.maxLive)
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
	r.mu.Lock()
	if w.stopPermissions != nil {
		w.stopPermissions()
	}
	r.mu.Unlock()
	if w.id != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = w.conn.SessionClose(ctx, w.id)
		cancel()
	}
	_ = w.conn.Close()
}

func (r *Runtime) spawn(ctx context.Context, id, cwd string) (*worker, error) {
	w := &worker{profile: r.profile, id: id, cwd: cwd, lastUsed: time.Now()}
	conn, err := acp.StartWorker(r.cmd, r.profile.Args, cwd, func(reqID json.RawMessage, m acp.ServerRequest) {
		r.handleServerRequest(w, reqID, m)
	})
	if err != nil {
		return nil, err
	}
	w.conn = conn
	if err := conn.Initialize(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%s acp initialize: %w", r.profile.Name, err)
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
				if w.busy {
					r.mu.Unlock()
					return nil, fmt.Errorf("%s session %s is busy", r.profile.Name, id)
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
		if err := w.configure(ctx, "session/resume", map[string]any{"sessionId": id, "cwd": cwd, "mcpServers": []any{}}); err != nil {
			r.releaseStart()
			w.conn.Close()
			return nil, fmt.Errorf("%s resume %s: %w", r.profile.Name, id, err)
		}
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

// Start creates a new session and runs the first turn.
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
	if err = w.newSession(ctx); err == nil {
		err = w.applyModel(ctx, req.Model)
	}
	if err != nil {
		r.releaseStart()
		r.closeWorker(w)
		return "", nil, err
	}
	r.mu.Lock()
	r.starting--
	w.busy = true
	r.workers[w.id] = w
	r.mu.Unlock()
	return w.id, r.runTurn(ctx, w, req.Prompt, true), nil
}

func (r *Runtime) Send(ctx context.Context, id, prompt, cwd string) (<-chan backend.Event, error) {
	return r.SendWithModel(ctx, id, prompt, cwd, "")
}

func (r *Runtime) SendWithModel(ctx context.Context, id, prompt, cwd, model string) (<-chan backend.Event, error) {
	w, err := r.workerFor(ctx, id, cwd)
	if err != nil {
		return nil, err
	}
	if err := w.applyModel(ctx, model); err != nil {
		r.mu.Lock()
		w.busy = false
		r.mu.Unlock()
		return nil, err
	}
	return r.runTurn(ctx, w, prompt, false), nil
}

// runTurn executes one prompt and streams display events until it ends. The agent
// writes its own event log; answers, tool cards, and usage are emitted live,
// and the disk transcript is the truth at turn end.
func (r *Runtime) runTurn(ctx context.Context, w *worker, prompt string, fresh bool) <-chan backend.Event {
	out := make(chan backend.Event, 64)
	tr := newUpdateTranslator()
	tr.runtime.Model = w.config.model
	tr.runtime.Effort = w.config.effort

	// Permission prompts belong to this turn. A cancelled request must
	// not leave a prompt in the next turn's interaction bar.
	permissions, stopPermissions := context.WithCancel(ctx)
	r.mu.Lock()
	w.permissions, w.stopPermissions = permissions, stopPermissions
	r.mu.Unlock()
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
			stopPermissions()
			r.mu.Lock()
			w.permissions, w.stopPermissions = nil, nil
			w.busy = false
			w.lastUsed = time.Now()
			r.mu.Unlock()
			// A queued prompt may start as soon as the exit event is read.
			if finished {
				emit(backend.Event{Type: backend.EventProcessExit, Raw: json.RawMessage(`{"code":0}`)})
			}
		}()

		emitErr := func(msg string, unconfirmed bool) {
			raw, _ := json.Marshal(backend.ErrorPayload{Message: msg})
			emit(backend.Event{Type: backend.EventError, Raw: raw, Unconfirmed: unconfirmed})
		}

		started, _ := json.Marshal(backend.ProcessStartedPayload{Cwd: w.cwd, Fresh: fresh})
		if !emit(backend.Event{Type: backend.EventProcessStarted, Raw: started}) {
			return
		}

		user, _ := json.Marshal(map[string]any{"role": "user", "content": prompt, "ts": time.Now().UTC()})
		if !emit(backend.Event{Type: backend.EventTurnUser, Raw: user}) {
			return
		}

		if tr.runtime.Model != "" {
			emit(tr.runtimeEvent())
		}
		// Deltas drive the live preview. Commit one part per answer so
		// chat collectors and the UI agree even across tool calls.
		var answer strings.Builder
		var since time.Time
		flush := func() {
			if answer.Len() > 0 {
				emit(partEvent(core.TurnPart{Type: "text", Content: answer.String(), Time: since}))
				answer.Reset()
			}
		}
		observed, err := w.conn.StreamPrompt(ctx, w.id, prompt, func(u acp.Update) {
			if r.profile.TextDeltas {
				switch u.SessionUpdate {
				case "agent_message_chunk":
					if text := u.Text(); text != "" {
						if answer.Len() == 0 {
							since = time.Now().UTC()
						}
						answer.WriteString(text)
						emit(backend.TextDelta(text))
					}
					return
				case "tool_call", "agent_thought_chunk":
					flush()
				}
			}
			if u.SessionUpdate == "config_option_update" {
				var options []ConfigOption
				if json.Unmarshal(u.ConfigOptions, &options) == nil {
					if cfg := w.profile.parseConfig(options); cfg.model != "" {
						w.config = cfg
						tr.runtime.Model, tr.runtime.Effort = cfg.model, cfg.effort
						emit(tr.runtimeEvent())
					}
				}
				return
			}
			for _, ev := range tr.translate(u) {
				emit(ev)
			}
		})
		if ctx.Err() != nil {
			return
		}
		flush()
		if err != nil {
			emitErr(r.profile.Name+" turn failed: "+err.Error(), !observed)
		}
		finished = true
	}()
	return out
}

// updateTranslator tracks in-flight tool calls within one turn so ACP's
// generic tool lifecycle can be rendered live as the same tool parts the
// disk transcript produces.
type updateTranslator struct {
	tools   map[string]core.TurnPart
	runtime core.SessionRuntime
}

func newUpdateTranslator() *updateTranslator {
	return &updateTranslator{tools: map[string]core.TurnPart{}}
}

func (t *updateTranslator) translate(u acp.Update) []backend.Event {
	switch u.SessionUpdate {
	case "agent_thought_chunk":
		return []backend.Event{backend.ThinkingStatus()}
	case "agent_message_chunk":
		// DSH's ACP bridge publishes one update per committed message
		// block. Keep each answer separate across tool calls.
		if text := u.Text(); text != "" {
			return []backend.Event{partEvent(core.TurnPart{Type: "text", Content: text, Time: time.Now().UTC()})}
		}
	case "tool_call":
		name := u.Title
		if name == "" {
			name = "tool"
		}
		part := core.TurnPart{
			Type:       "tool",
			ToolName:   name,
			ToolTarget: ToolTarget(name, string(u.RawInput)),
			ToolUseID:  u.ToolCallID,
			Time:       time.Now().UTC(),
		}
		if u.ToolCallID != "" {
			t.tools[u.ToolCallID] = part
		}
		return []backend.Event{partEvent(part)}
	case "tool_call_update":
		if part, ok := t.tools[u.ToolCallID]; ok && part.ToolTarget == "" && len(u.RawInput) > 0 {
			part.ToolTarget = ToolTarget(part.ToolName, string(u.RawInput))
			t.tools[u.ToolCallID] = part
		}
		if u.Status != "completed" && u.Status != "failed" {
			return nil
		}
		part, ok := t.tools[u.ToolCallID]
		if !ok {
			part = core.TurnPart{Type: "tool", ToolName: u.Title, ToolUseID: u.ToolCallID, Time: time.Now().UTC()}
			if part.ToolName == "" {
				part.ToolName = "tool"
			}
		}
		part.DurationMs = time.Since(part.Time).Milliseconds()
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
		t.runtime.ContextTokens, t.runtime.ContextWindow = u.Used, u.Size
		return []backend.Event{t.runtimeEvent()}
	}
	return nil
}

func (t *updateTranslator) runtimeEvent() backend.Event {
	raw, _ := json.Marshal(t.runtime)
	return backend.Event{Type: backend.EventRuntime, Raw: raw}
}

func partEvent(p core.TurnPart) backend.Event {
	payload := map[string]any{"role": "assistant", "ts": p.Time, "part": p}
	if p.ToolUseID != "" {
		payload["tool_id"] = p.ToolUseID
	}
	raw, _ := json.Marshal(payload)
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
	r.mu.Lock()
	ctx := w.permissions
	r.mu.Unlock()
	cancelled := map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	if ctx == nil || ctx.Err() != nil || r.hooks == nil {
		_ = w.conn.Respond(reqID, cancelled)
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
	resp, err := r.hooks.Submit(ctx, hook.Event{
		SessionID:   w.id,
		ToolUseID:   p.ToolCall.ToolCallID,
		Event:       "PermissionRequest",
		ToolName:    p.ToolCall.Title,
		ToolInput:   input,
		Cwd:         w.cwd,
		AllowAlways: allowAlways,
	})
	if ctx.Err() != nil {
		_ = w.conn.Respond(reqID, cancelled)
		return
	}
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
	// Never substitute an unrelated choice (in particular an approval)
	// when the requested behavior isn't available.
	if optionID == "" {
		_ = w.conn.Respond(reqID, cancelled)
		return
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
	if w == nil {
		r.mu.Unlock()
		return nil
	}
	stop := w.stopPermissions
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := w.conn.Cancel(ctx, sessionID); err != nil {
		return err
	}
	if stop != nil {
		stop()
	}
	return nil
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
