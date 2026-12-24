package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/hook"
)

type rpcResponse struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
}

type client struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	mu      sync.Mutex
	seq     uint64
	pending map[string]chan rpcResponse
	onUI    func(json.RawMessage)
	events  chan json.RawMessage
	done    chan struct{}
	err     error
}

func startClient(bin, cwd, sessionPath, sessionsDir, model string, extra []string) (*client, error) {
	args := []string{"--mode", "rpc", "--session-dir", sessionsDir}
	if sessionPath != "" {
		args = append(args, "--session", sessionPath)
	}
	if base, effort, _ := strings.Cut(model, "#"); base != "" {
		args = append(args, "--model", base)
		if effort != "" {
			args = append(args, "--thinking", effort)
		}
	}
	args = append(args, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Dir = cwd
	// The official installer places pi and its required Node runtime in the
	// same bin directory. A daemon often does not source ~/.bashrc; without this
	// explicit PATH, pi's /usr/bin/env node shebang can select an older system
	// Node even when --pi points at the correct executable.
	if resolved, err := exec.LookPath(bin); err == nil {
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(resolved)+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &client{cmd: cmd, in: in, pending: map[string]chan rpcResponse{}, events: make(chan json.RawMessage, 128), done: make(chan struct{})}
	go c.readLoop(out)
	return c, nil
}

func (c *client) readLoop(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	for sc.Scan() {
		raw := append(json.RawMessage(nil), sc.Bytes()...)
		var head struct{ Type, ID string }
		if json.Unmarshal(raw, &head) != nil {
			continue
		}
		if head.Type == "response" && head.ID != "" {
			var resp rpcResponse
			if json.Unmarshal(raw, &resp) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[head.ID]
			delete(c.pending, head.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- resp
				close(ch)
			}
			continue
		}
		// An extension may wait for the UI before acknowledging prompt.
		if head.Type == "extension_ui_request" {
			c.mu.Lock()
			fn := c.onUI
			c.mu.Unlock()
			if fn != nil {
				go fn(raw)
				continue
			}
		}
		c.events <- raw
	}
	c.mu.Lock()
	c.err = sc.Err()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
	close(c.events)
	// Every successful Start must be paired with exactly one Wait. Keeping it
	// in the sole stdout-reader goroutine also reaps clients that exit before a
	// caller explicitly stops them (notably ephemeral model-list clients).
	if err := c.cmd.Wait(); err != nil {
		c.mu.Lock()
		if c.err == nil {
			c.err = err
		}
		c.mu.Unlock()
	}
	close(c.done)
}

func (c *client) request(ctx context.Context, typ string, fields map[string]any) (json.RawMessage, error) {
	c.mu.Lock()
	c.seq++
	id := strconv.FormatUint(c.seq, 10)
	ch := make(chan rpcResponse, 1)
	c.pending[id] = ch
	v := map[string]any{"id": id, "type": typ}
	for k, x := range fields {
		v[k] = x
	}
	b, _ := json.Marshal(v)
	_, err := c.in.Write(append(b, '\n'))
	if err != nil {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("pi RPC process exited")
		}
		if !resp.Success {
			return nil, fmt.Errorf("pi %s: %s", typ, resp.Error)
		}
		// Extensions report cancelled fork/clone/switch_session operations in
		// data even when success=true; callers must not commit those transitions.
		if rpcDataCancelled(resp.Data) {
			return nil, fmt.Errorf("pi %s: cancelled", typ)
		}
		return resp.Data, nil
	}
}

func rpcDataCancelled(raw json.RawMessage) bool {
	var data struct {
		Cancelled bool `json:"cancelled"`
	}
	return json.Unmarshal(raw, &data) == nil && data.Cancelled
}

func (c *client) send(v map[string]any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.in.Write(append(b, '\n'))
	return err
}

// Models reads the last account-aware catalog captured from a real pi worker.
// IDs include the provider because model ids are not globally unique in pi.
type Models struct {
	Path, Bin, SessionsDir string
	Extra                  []string
}

type modelsDocument struct {
	Models []backend.Model `json:"models"`
}

func modelsFromRPC(data json.RawMessage) ([]backend.Model, error) {
	var payload struct {
		Models []struct {
			ID, Name, Provider string
			Reasoning          bool
			ThinkingLevelMap   map[string]any
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	out := make([]backend.Model, 0, len(payload.Models))
	for _, model := range payload.Models {
		if model.ID == "" || model.Provider == "" {
			continue
		}
		levels := []string(nil)
		if model.Reasoning {
			// Pi disables null entries and opts models into xhigh/max.
			for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
				value, mapped := model.ThinkingLevelMap[level]
				if (mapped && value == nil) || (!mapped && (level == "xhigh" || level == "max")) {
					continue
				}
				levels = append(levels, level)
			}
		}
		name := model.Name
		if name == "" {
			name = model.ID
		}
		out = append(out, backend.Model{ID: model.Provider + "/" + model.ID, DisplayName: name, ThinkingLevels: levels})
	}
	return out, nil
}

func (m Models) Models(ctx context.Context) ([]backend.Model, error) {
	raw, err := os.ReadFile(m.Path)
	if errors.Is(err, os.ErrNotExist) && m.Bin != "" {
		// A first-time user must be able to choose a model before starting
		// a session. Probe without creating a transcript or sending a prompt.
		probe, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		c, err := startClient(m.Bin, "", "", m.SessionsDir, "", append(slices.Clone(m.Extra), "--no-session"))
		if err != nil {
			return nil, err
		}
		defer c.stop()
		if err := m.refresh(probe, c); err != nil {
			return nil, err
		}
		return (Models{Path: m.Path}).Models(ctx)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc modelsDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Models, nil
}

func (m Models) refresh(ctx context.Context, c *client) error {
	data, err := c.request(ctx, "get_available_models", nil)
	if err != nil {
		return err
	}
	models, err := modelsFromRPC(data)
	if err != nil {
		return err
	}
	return m.write(models)
}

func (m Models) write(models []backend.Model) error {
	if err := os.MkdirAll(filepath.Dir(m.Path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(m.Path), ".pi-models-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(modelsDocument{Models: models}); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.Path); err != nil {
		return err
	}
	ok = true
	return nil
}

func (m Models) ValidateModel(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	models, err := m.Models(ctx)
	if err != nil {
		return err
	}
	base, effort, specified := strings.Cut(id, "#")
	for _, candidate := range models {
		if candidate.ID == base {
			if specified && !slices.Contains(candidate.ThinkingLevels, effort) {
				return fmt.Errorf("unsupported thinking level %q for pi model %q", effort, base)
			}
			return nil
		}
	}
	return fmt.Errorf("unknown pi model %q", id)
}
func (Models) DefaultEffort(context.Context, string) (string, error) { return "", nil }
func (c *client) stop() {
	_ = c.in.Close()
	select {
	case <-c.done:
	case <-time.After(time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
}

type worker struct {
	streaming bool
	c         *client
	busy      bool
	last      time.Time
	cwd       string
	path      string
}

// Runtime owns warm pi RPC processes. Persisted JSONL remains the content
// source; RPC supplies control, deltas, and the definitive settled signal.
type Runtime struct {
	bin, sessionsDir string
	extra            []string
	max              int
	models           Models
	logger           *slog.Logger
	hooks            *hook.Manager
	mu               sync.Mutex
	workers          map[string]*worker
}

func NewRuntime(bin, sessionsDir string, extra []string, max int, models Models, hooks *hook.Manager, logger *slog.Logger) *Runtime {
	if max <= 0 {
		max = 8
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Runtime{bin: bin, sessionsDir: sessionsDir, extra: append([]string(nil), extra...), max: max, models: models, hooks: hooks, logger: logger, workers: map[string]*worker{}}
}

func (r *Runtime) refreshModels(ctx context.Context, c *client) {
	if r.models.Path == "" {
		return
	}
	if err := r.models.refresh(ctx, c); err != nil {
		r.logger.Debug("pi model catalog refresh failed", "err", err)
	}
}

type extensionUIRequest struct {
	Type        string   `json:"type"`
	ID          string   `json:"id"`
	Method      string   `json:"method"`
	Title       string   `json:"title"`
	Options     []string `json:"options"`
	Message     string   `json:"message"`
	Placeholder string   `json:"placeholder"`
	Prefill     string   `json:"prefill"`
	Timeout     int      `json:"timeout"`
}

var piPermissionSystemOptions = []string{"Allow Once", "Allow Always", "Reject", "Reject with Reason"}

// isPiPermissionSystemRequest deliberately recognizes only the stable prompt
// shape emitted by npm:pi-permission-system. Pi's extension UI protocol is
// generic and carries no semantic kind or extension identity, so treating all
// select dialogs as permissions would incorrectly capture ordinary questions.
func isPiPermissionSystemRequest(req extensionUIRequest) bool {
	if req.Method != "select" || !strings.HasPrefix(req.Title, "Permission Required") || len(req.Options) != len(piPermissionSystemOptions) {
		return false
	}
	for i := range req.Options {
		if req.Options[i] != piPermissionSystemOptions[i] {
			return false
		}
	}
	return true
}

func (r *Runtime) handleExtensionUI(ctx context.Context, sessionID string, w *worker, raw json.RawMessage) {
	var req extensionUIRequest
	if json.Unmarshal(raw, &req) != nil || req.ID == "" {
		return
	}
	respond := func(fields map[string]any) {
		fields["type"] = "extension_ui_response"
		fields["id"] = req.ID
		if err := w.c.send(fields); err != nil {
			r.logger.Warn("pi extension UI response failed", "session", sessionID, "err", err)
		}
	}
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.Timeout)*time.Millisecond)
		defer cancel()
	}
	if r.hooks == nil {
		// Unsupported extension dialogs must be resolved, otherwise pi waits
		// forever for an RPC client response that usher will never render.
		respond(map[string]any{"cancelled": true})
		return
	}
	if !isPiPermissionSystemRequest(req) {
		respond(r.answerDialog(ctx, sessionID, w.cwd, req))
		return
	}
	input, _ := json.Marshal(map[string]string{"request": req.Title})
	decision, err := r.hooks.Submit(ctx, hook.Event{
		SessionID:   sessionID,
		ToolUseID:   req.ID,
		Event:       "PermissionRequest",
		ToolName:    "pi-permission-system",
		ToolInput:   input,
		Cwd:         w.cwd,
		AllowAlways: true,
	})
	if err != nil {
		respond(map[string]any{"cancelled": true})
		return
	}
	value := "Reject"
	if decision.Behavior == "allow" {
		value = "Allow Once"
		if decision.Scope == "session" {
			value = "Allow Always"
		}
	}
	respond(map[string]any{"value": value})
}

func (r *Runtime) answerDialog(ctx context.Context, id, cwd string, req extensionUIRequest) map[string]any {
	cancelled := map[string]any{"cancelled": true}
	title := req.Title
	if title == "" {
		title = "Reply"
	}
	q := map[string]any{"id": req.ID, "question": title}
	switch req.Method {
	case "select", "confirm":
		if req.Method == "confirm" {
			req.Options = []string{"Yes", "No"}
		}
		if len(req.Options) == 0 {
			return cancelled
		}
		var opts []map[string]string
		for _, v := range req.Options {
			opts = append(opts, map[string]string{"label": v})
		}
		q["options"], q["custom"] = opts, false
	case "input", "editor":
		q["multiline"], q["placeholder"], q["prefill"] = req.Method == "editor", req.Placeholder, req.Prefill
	default:
		return cancelled
	}
	input, _ := json.Marshal(map[string]any{"message": req.Message, "questions": []any{q}})
	resp, err := r.hooks.Submit(ctx, hook.Event{SessionID: id, Cwd: cwd, ToolUseID: req.ID, Event: "PermissionRequest", ToolName: "AskUserQuestion", ToolInput: input})
	if err != nil || resp.Behavior != "allow" {
		return cancelled
	}
	value := resp.Answers[title]
	if vs := resp.Values[req.ID]; len(vs) > 0 {
		value = vs[0]
	}
	if req.Method == "confirm" {
		return map[string]any{"confirmed": value == "Yes"}
	}
	return map[string]any{"value": value}
}

type rpcState struct {
	IsStreaming   bool                          `json:"isStreaming"`
	SessionID     string                        `json:"sessionId"`
	SessionFile   string                        `json:"sessionFile"`
	Model         struct{ Provider, ID string } `json:"model"`
	ThinkingLevel string                        `json:"thinkingLevel"`
}

func (s rpcState) runtime() core.SessionRuntime {
	return core.SessionRuntime{Model: modelRef(s.Model.Provider, s.Model.ID), Effort: s.ThinkingLevel}
}

// Pi may clamp an unsupported level even when set_thinking_level succeeds.
func (c *client) state(ctx context.Context, selection string) (rpcState, error) {
	var state rpcState
	data, err := c.request(ctx, "get_state", nil)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	base, effort, _ := strings.Cut(selection, "#")
	actual := state.runtime()
	if base != "" && (actual.Model != base || (effort != "" && effort != actual.Effort)) {
		return state, fmt.Errorf("pi requested %q, got model %q and effort %q", selection, actual.Model, actual.Effort)
	}
	return state, nil
}

func (c *client) selectModel(ctx context.Context, selection string) (core.SessionRuntime, error) {
	base, effort, _ := strings.Cut(selection, "#")
	provider, id, _ := strings.Cut(base, "/")
	if provider == "" || id == "" {
		return core.SessionRuntime{}, fmt.Errorf("pi expected provider/model, got %q", base)
	}
	if _, err := c.request(ctx, "set_model", map[string]any{"provider": provider, "modelId": id}); err != nil {
		return core.SessionRuntime{}, err
	}
	if effort != "" {
		if _, err := c.request(ctx, "set_thinking_level", map[string]any{"level": effort}); err != nil {
			return core.SessionRuntime{}, err
		}
	}
	state, err := c.state(ctx, selection)
	return state.runtime(), err
}

func (r *Runtime) Start(ctx context.Context, req backend.StartRequest) (string, <-chan backend.Event, error) {
	model := req.Model
	if model == "default" {
		model = ""
	}
	c, err := startClient(r.bin, req.Cwd, "", r.sessionsDir, model, r.extra)
	if err != nil {
		return "", nil, err
	}
	state, err := c.state(ctx, model)
	if err != nil {
		c.stop()
		return "", nil, err
	}
	if state.SessionID == "" {
		c.stop()
		return "", nil, errors.New("pi get_state returned no session id")
	}
	r.refreshModels(ctx, c)
	w := &worker{c: c, cwd: req.Cwd, path: state.SessionFile, last: time.Now()}
	if err := r.add(state.SessionID, w); err != nil {
		c.stop()
		return "", nil, err
	}
	req.PrepareSession(state.SessionID)
	ch, err := r.prompt(ctx, state.SessionID, w, req.Prompt, true, "", state.runtime())
	if err != nil {
		r.mu.Lock()
		if r.workers[state.SessionID] == w {
			delete(r.workers, state.SessionID)
		}
		r.mu.Unlock()
		c.stop()
		return "", nil, err
	}
	return state.SessionID, ch, err
}

func (r *Runtime) Send(ctx context.Context, id, prompt, cwd string) (<-chan backend.Event, error) {
	return r.SendWithModel(ctx, id, prompt, cwd, "")
}

func (r *Runtime) SendWithModel(ctx context.Context, id, prompt, cwd, model string) (<-chan backend.Event, error) {
	r.mu.Lock()
	w := r.workers[id]
	r.mu.Unlock()
	if w == nil {
		path := r.locate(id)
		if path == "" {
			return nil, fmt.Errorf("pi session %s not found", id)
		}
		c, err := startClient(r.bin, cwd, path, r.sessionsDir, "", r.extra)
		if err != nil {
			return nil, err
		}
		r.refreshModels(ctx, c)
		w = &worker{c: c, cwd: cwd, path: path, last: time.Now()}
		if err = r.add(id, w); err != nil {
			c.stop()
			return nil, err
		}
	}
	return r.prompt(ctx, id, w, prompt, false, model, core.SessionRuntime{})
}

func (r *Runtime) prompt(ctx context.Context, id string, w *worker, text string, fresh bool, selection string, runtime core.SessionRuntime) (<-chan backend.Event, error) {
	r.mu.Lock()
	if w.busy {
		r.mu.Unlock()
		return nil, fmt.Errorf("pi session %s is busy", id)
	}
	w.busy = true
	w.streaming = false
	w.last = time.Now()
	r.mu.Unlock()
	if selection != "" && selection != "default" {
		var err error
		runtime, err = w.c.selectModel(ctx, selection)
		if err != nil {
			r.mu.Lock()
			w.busy = false
			r.mu.Unlock()
			return nil, err
		}
	}
	var offset int64
	if info, err := os.Stat(w.path); err == nil {
		offset = info.Size()
	}
	uiCtx, cancel := context.WithCancel(ctx)
	w.c.mu.Lock()
	w.c.onUI = func(raw json.RawMessage) { r.handleExtensionUI(uiCtx, id, w, raw) }
	w.c.mu.Unlock()
	clearUI := func() {
		cancel()
		w.c.mu.Lock()
		w.c.onUI = nil
		w.c.mu.Unlock()
	}
	if _, err := w.c.request(ctx, "prompt", map[string]any{"message": text}); err != nil {
		clearUI()
		r.mu.Lock()
		w.busy = false
		r.mu.Unlock()
		return nil, err
	}
	out := make(chan backend.Event, 128)
	go func() {
		defer close(out)
		defer func() {
			clearUI()
			r.mu.Lock()
			if r.workers[id] == w {
				w.busy = false
				w.last = time.Now()
			}
			r.mu.Unlock()
		}()
		started, _ := json.Marshal(backend.ProcessStartedPayload{Cwd: w.cwd, Fresh: fresh})
		out <- backend.Event{Type: backend.EventProcessStarted, Raw: started}
		if runtime.Model != "" {
			raw, _ := json.Marshal(runtime)
			out <- backend.Event{Type: backend.EventRuntime, Raw: raw}
		}
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		// The web view and relay collectors treat EventError as terminal.
		// Pi can keep streaming after extension and compaction failures.
		warn := func(msg string) {
			raw, _ := json.Marshal(backend.TurnStatusPayload{Status: "warning", Message: msg})
			out <- backend.Event{Type: backend.EventTurnStatus, Raw: raw}
		}
		var finalError, tailError string
		emitTail := func() bool {
			grew, err := tailPiJSONL(ctx, w.path, &offset, out)
			if err != nil {
				if msg := "pi session tail: " + err.Error(); msg != tailError {
					r.logger.Warn("pi session tail", "session", id, "err", err)
					tailError = msg
					warn(msg)
				}
			} else {
				tailError = ""
			}
			return grew
		}
		emitExit := func(reason string) {
			payload := map[string]string{}
			if reason != "" {
				payload["reason"] = reason
			}
			raw, _ := json.Marshal(payload)
			out <- backend.Event{Type: backend.EventProcessExit, Raw: raw}
		}
		settle := func() {
			// RPC completion and JSONL visibility are separate clocks. Require a
			// short quiet period so the final assistant/tool records reach the
			// canonical part stream before subprocess.exit promotes the turn.
			quiet := 0
			deadline := time.NewTimer(2 * time.Second)
			defer deadline.Stop()
			for quiet < 3 {
				if emitTail() {
					quiet = 0
				} else {
					quiet++
				}
				select {
				case <-ctx.Done():
					return
				case <-deadline.C:
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
		for {
			select {
			case <-ctx.Done():
				emitExit("cancelled")
				return
			case <-ticker.C:
				emitTail()
			case raw, ok := <-w.c.events:
				if !ok {
					emitTail()
					errRaw, _ := json.Marshal(backend.ErrorPayload{Message: "pi RPC process exited before the agent settled"})
					out <- backend.Event{Type: backend.EventError, Raw: errRaw}
					emitExit("rpc_exit")
					return
				}
				var e struct {
					Type         string                       `json:"type"`
					Assistant    struct{ Type, Delta string } `json:"assistantMessageEvent"`
					Error        string                       `json:"error"`
					ErrorMessage string                       `json:"errorMessage"`
					FinalError   string                       `json:"finalError"`
					Success      bool                         `json:"success"`
				}
				if json.Unmarshal(raw, &e) != nil {
					continue
				}
				if e.Type == "extension_ui_request" {
					emitTail()
					r.handleExtensionUI(ctx, id, w, raw)
					continue
				}
				switch e.Type {
				case "agent_start":
					r.mu.Lock()
					w.streaming = true
					r.mu.Unlock()
					out <- backend.Progress(backend.TurnStatusPayload{Status: "waiting"})
				case "message_update":
					if e.Assistant.Type == "text_delta" && e.Assistant.Delta != "" {
						out <- backend.TextDelta(e.Assistant.Delta)
					} else if e.Assistant.Type == "thinking_delta" {
						out <- backend.ThinkingStatus()
					}
				case "agent_settled":
					r.mu.Lock()
					w.streaming = false
					r.mu.Unlock()
					settle()
					if finalError == "" {
						finalError = tailError
					}
					if finalError != "" {
						raw, _ := json.Marshal(backend.ErrorPayload{Message: finalError})
						out <- backend.Event{Type: backend.EventError, Raw: raw}
					}
					emitExit("")
					return
				case "extension_error":
					msg := e.Error
					if msg == "" {
						msg = "pi extension error"
					}
					warn(msg)
				case "auto_retry_start":
					b, _ := json.Marshal(backend.TurnStatusPayload{Status: "retrying"})
					out <- backend.Event{Type: backend.EventTurnStatus, Raw: b}
				case "compaction_start":
					b, _ := json.Marshal(backend.TurnStatusPayload{Status: "compacting"})
					out <- backend.Event{Type: backend.EventTurnStatus, Raw: b}
				case "auto_retry_end":
					out <- backend.Event{Type: backend.EventTurnStatus, Raw: json.RawMessage(`{"status":"waiting"}`)}
					finalError = ""
					if !e.Success {
						finalError = e.FinalError
					}
				case "compaction_end":
					out <- backend.Event{Type: backend.EventTurnStatus, Raw: json.RawMessage(`{"status":"waiting"}`)}
					if e.ErrorMessage != "" {
						warn(e.ErrorMessage)
					}
				}
			}
		}
	}()
	return out, nil
}

// tailPiJSONL emits complete records appended since offset. A partial trailing
// record is left for the next poll, although pi normally writes each JSONL
// entry atomically with its newline.
func tailPiJSONL(ctx context.Context, path string, offset *int64, out chan<- backend.Event) (bool, error) {
	if path == "" {
		return false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	if *offset > info.Size() {
		*offset = 0
	}
	if _, err := f.Seek(*offset, io.SeekStart); err != nil {
		return false, err
	}
	chunk, err := io.ReadAll(f)
	if err != nil {
		return false, err
	}
	lastNewline := bytes.LastIndexByte(chunk, '\n')
	if lastNewline < 0 {
		return false, nil
	}
	complete := chunk[:lastNewline+1]
	grew := len(complete) > 0
	for _, line := range bytes.Split(complete, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &head) != nil || head.Type == "" {
			continue
		}
		raw := append(json.RawMessage(nil), line...)
		select {
		case out <- backend.Event{Type: head.Type, Raw: raw}:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	*offset += int64(len(complete))
	return grew, nil
}

func (r *Runtime) add(id string, w *worker) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.workers[id]; old != nil {
		return fmt.Errorf("pi session %s already live", id)
	}
	if len(r.workers) >= r.max {
		var victimID string
		var victim *worker
		for k, x := range r.workers {
			if x.busy {
				continue
			}
			if victim == nil || x.last.Before(victim.last) {
				victimID, victim = k, x
			}
		}
		if victim == nil {
			return fmt.Errorf("maximum live pi sessions (%d) are all busy", r.max)
		}
		delete(r.workers, victimID)
		go victim.c.stop()
	}
	r.workers[id] = w
	return nil
}
func (r *Runtime) locate(id string) string {
	var found string
	_ = filepath.Walk(r.sessionsDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Ext(path) == ".jsonl" && SessionIDFromPath(path) == id {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
func (r *Runtime) Has(id string) bool { r.mu.Lock(); defer r.mu.Unlock(); return r.workers[id] != nil }
func (r *Runtime) LiveSessions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.workers))
	for id := range r.workers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
func (r *Runtime) Interrupt(id string) error {
	r.mu.Lock()
	w := r.workers[id]
	r.mu.Unlock()
	if w == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := w.c.request(ctx, "abort", nil)
	return err
}
func (r *Runtime) Kill(id string) error {
	r.mu.Lock()
	w := r.workers[id]
	delete(r.workers, id)
	r.mu.Unlock()
	if w != nil {
		w.c.stop()
	}
	return nil
}
func (r *Runtime) Shutdown() {
	r.mu.Lock()
	ws := r.workers
	r.workers = map[string]*worker{}
	r.mu.Unlock()
	for _, w := range ws {
		w.c.stop()
	}
}

func (r *Runtime) CanSteer(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.workers[id]
	return w != nil && w.busy && w.streaming
}

func (r *Runtime) Inject(ctx context.Context, id, text string) error {
	r.mu.Lock()
	w := r.workers[id]
	if w == nil || !w.busy || !w.streaming {
		r.mu.Unlock()
		return errors.New("pi turn ended")
	}
	r.mu.Unlock()
	// Pi also accepts steer while idle, leaving it for a future prompt.
	state, err := w.c.state(ctx, "")
	if err != nil {
		return err
	}
	if !state.IsStreaming || state.SessionID != id {
		return errors.New("pi turn ended")
	}
	_, err = w.c.request(ctx, "steer", map[string]any{"message": text})
	return err
}
