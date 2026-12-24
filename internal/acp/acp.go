// Package acp is a minimal Agent Client Protocol client over newline-delimited
// JSON-RPC stdio — enough to drive kiro (`kiro-cli acp`), dsh
// (`dsh --profile acp`), Kimi Code (`kimi acp`) and agy (`agy acp`). Supports
// initialization, session creation and resumption, streamed updates,
// cancellation, and permission requests relayed to a handler.
package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/hook"
)

// Conn is one ACP child process's stdio transport.
type Conn struct {
	in  io.WriteCloser
	out *bufio.Scanner

	mu      sync.Mutex
	pending map[int64]chan rpcResult
	nextID  int64

	Steering   bool // immutable after initialize
	AutoReview bool
	onUpdate   func(Update)
	hooks      *hook.Manager
	cwd        string
	turn       *interactionTurn // guarded by updateMu
	background *interactionTurn // guarded by updateMu
	writeMu    sync.Mutex
	writeErr   error
	done       chan struct{}
	closeOnce  sync.Once
	process    *os.Process
	updateMu   sync.RWMutex
	errTail    *tailBuffer
}

// tailBuffer keeps the last bytes of a stream for error messages.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2048 {
		t.buf = t.buf[len(t.buf)-2048:]
	}
	return len(p), nil
}

// StderrTail returns the child's recent stderr for diagnostics.
func (c *Conn) StderrTail() string {
	if c.errTail == nil {
		return ""
	}
	c.errTail.mu.Lock()
	defer c.errTail.mu.Unlock()
	return string(c.errTail.buf)
}

// SetUpdateHandler swaps the session/update handler (nil disables).
func (c *Conn) SetUpdateHandler(h func(Update)) {
	c.updateMu.Lock()
	c.onUpdate = h
	c.updateMu.Unlock()
}

type rpcResult struct {
	Result json.RawMessage
	Error  *rpcError
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// ServerRequest is a server→client request (e.g. session/request_permission).
// ID is the raw JSON-RPC id; servers may use numbers or strings, and Respond
// must echo it unchanged.
type ServerRequest struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// PermissionParams is the session/request_permission payload.
type PermissionParams struct {
	SessionID string        `json:"sessionId"`
	ToolCall  Update        `json:"toolCall"`
	Options   []hook.Option `json:"options"`
}

// StartWorker starts a reusable session process. A turn's context only
// governs its own RPCs. Cancelling it after the turn must not kill the
// process already handling the next queued prompt. The owner calls Close.
func StartWorker(name string, args []string, dir string, hooks *hook.Manager, files ...*os.File) (*Conn, error) {
	return start(context.Background(), name, args, dir, nil, nil, hooks, files...)
}

// Start launches cmd and reads its stdout as the ACP stream. onUpdate receives
// session/update notifications; onRequest receives server→client requests and
// must answer via Respond.
func Start(ctx context.Context, name string, args []string, dir string, onUpdate func(Update), onRequest func(id json.RawMessage, m ServerRequest)) (*Conn, error) {
	return start(ctx, name, args, dir, onUpdate, onRequest, nil)
}

func start(ctx context.Context, name string, args []string, dir string, onUpdate func(Update), onRequest func(id json.RawMessage, m ServerRequest), hooks *hook.Manager, files ...*os.File) (*Conn, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.ExtraFiles = files
	if dir != "" {
		cmd.Dir = dir
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Conn{
		in:       stdin,
		hooks:    hooks,
		cwd:      dir,
		onUpdate: onUpdate,
		process:  cmd.Process,
		out:      bufio.NewScanner(stdout),
		pending:  map[int64]chan rpcResult{},
		done:     make(chan struct{}),
	}
	c.out.Buffer(make([]byte, 64<<10), 32<<20)
	// Agent logs (diagnostics) — drain so the child never blocks on stderr;
	// keep the tail for error reporting.
	var errTail tailBuffer
	go io.Copy(&errTail, stderr)
	c.errTail = &errTail
	go c.readLoop(onRequest)
	go func() {
		_ = cmd.Wait()
		close(c.done)
		c.updateMu.RLock()
		if c.background != nil {
			c.background.stop()
		}
		c.updateMu.RUnlock()
	}()
	return c, nil
}

func (c *Conn) readLoop(onRequest func(id json.RawMessage, m ServerRequest)) {
	for c.out.Scan() {
		line := c.out.Bytes()
		if len(line) == 0 {
			continue
		}
		var head struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &head) != nil {
			continue
		}
		hasID := len(head.ID) > 0 && string(head.ID) != "null"
		switch {
		case hasID && head.Method == "":
			// response to one of our numeric-id calls
			var numID int64
			if json.Unmarshal(head.ID, &numID) != nil {
				continue
			}
			var m struct {
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			_ = json.Unmarshal(line, &m)
			c.mu.Lock()
			ch := c.pending[numID]
			delete(c.pending, numID)
			c.mu.Unlock()
			if ch != nil {
				ch <- rpcResult{Result: m.Result, Error: m.Error}
			}
		case hasID && head.Method != "":
			// server→client request
			req := ServerRequest{ID: head.ID, Method: head.Method, Params: head.Params}
			if onRequest != nil {
				go onRequest(head.ID, req)
			} else {
				c.updateMu.RLock()
				turn := c.turn
				if turn == nil && c.background != nil {
					var p struct{ SessionID string }
					if json.Unmarshal(req.Params, &p) == nil && p.SessionID == c.background.id {
						turn = c.background
					}
				}
				c.updateMu.RUnlock()
				c.dispatchInteraction(turn, req)
			}
		case head.Method == "session/update":
			var m struct {
				Params struct {
					SessionID string `json:"sessionId"`
					Update    Update `json:"update"`
				} `json:"params"`
			}
			c.updateMu.RLock()
			h, turn := c.onUpdate, c.turn
			if turn == nil {
				turn = c.background
			}
			c.updateMu.RUnlock()
			if (h != nil || turn != nil) && json.Unmarshal(line, &m) == nil {
				u := m.Params.Update
				u.SessionID = m.Params.SessionID
				if turn != nil && turn.id == u.SessionID {
					turn.observe(u)
				}
				if h != nil {
					h(u)
				}
			}
		}
	}
}

// Done closes when the child process exits.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) PID() int { return c.process.Pid }

// Call issues one request and waits for its response.
func (c *Conn) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcResult, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err := c.writeLine(body); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		if r.Error != nil {
			return nil, r.Error
		}
		return r.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("acp: child exited")
	}
}

// writeLine serializes all writes to the child's stdin (requests, responses,
// and notifications) so concurrent callers never interleave JSON lines.
func (c *Conn) writeLine(body []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	if _, err := c.in.Write(append(body, '\n')); err != nil {
		c.writeErr = err
		return err
	}
	return nil
}

// Respond answers a server→client request, echoing its raw JSON-RPC id.
func (c *Conn) Respond(id json.RawMessage, result any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	if err != nil {
		return err
	}
	return c.writeLine(body)
}

// RespondError answers a server→client request with an error.
func (c *Conn) RespondError(id json.RawMessage, code int, message string) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	if err != nil {
		return err
	}
	return c.writeLine(body)
}

// Close gives the child time to flush on EOF. An unresponsive worker
// must not keep the session's write handle forever.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.updateMu.RLock()
		if c.turn != nil {
			c.turn.stop()
		}
		if c.background != nil {
			c.background.stop()
		}
		c.updateMu.RUnlock()
		go func() {
			select {
			case <-c.done:
			case <-time.After(2 * time.Second):
				_ = c.process.Kill()
			}
		}()
		err = c.in.Close()
	})
	return err
}

// --- session lifecycle helpers ------------------------------------------------

// Initialize performs the ACP handshake.
func (c *Conn) Initialize(ctx context.Context) error {
	caps := map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}}
	if c.hooks != nil {
		caps["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	raw, err := c.Call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": caps,
	})
	var init struct {
		Meta              struct{ Steering struct{ Supported bool } } `json:"_meta"`
		AgentCapabilities struct {
			Meta struct{ Antigravity struct{ AutoReview bool } } `json:"_meta"`
		}
	}
	if err == nil && json.Unmarshal(raw, &init) == nil {
		c.Steering = init.Meta.Steering.Supported
		c.AutoReview = init.AgentCapabilities.Meta.Antigravity.AutoReview
	}
	return err
}

// SessionNew creates a session and returns its id.
func (c *Conn) SessionNew(ctx context.Context, cwd string) (string, error) {
	id, _, err := c.SessionNewWithMeta(ctx, cwd, nil)
	return id, err
}

// MCPServer describes an additional stdio server for one ACP session.
type MCPServer struct {
	Name    string              `json:"name"`
	Command string              `json:"command"`
	Args    []string            `json:"args"`
	Env     []map[string]string `json:"env"`
}

// SRCodeTools returns the stdio server for managed sessions. Keep the
// existing hook variable for compatibility with older managed processes.
func SRCodeTools(exe, hookSock string) []MCPServer {
	return []MCPServer{{
		Name: "srcode", Command: exe, Args: []string{"mcp-stdio"},
		Env: []map[string]string{{"name": "USHER_HOOK_SOCK", "value": hookSock}},
	}}
}

// SessionParams keeps the required mcpServers array present even when
// registration is disabled. A non-empty id opens an existing session.
func SessionParams(cwd, id string, servers ...MCPServer) map[string]any {
	if servers == nil {
		servers = []MCPServer{}
	}
	params := map[string]any{"cwd": cwd, "mcpServers": servers}
	if id != "" {
		params["sessionId"] = id
	}
	return params
}

// SessionNewWithMeta creates a session with an optional _meta payload (e.g.
// kiro's _meta.kiro model/effort initial selection).
func (c *Conn) SessionNewWithMeta(ctx context.Context, cwd string, meta map[string]any, servers ...MCPServer) (string, map[string]string, error) {
	params := SessionParams(cwd, "", servers...)
	if len(meta) > 0 {
		params["_meta"] = meta
	}
	raw, err := c.Call(ctx, "session/new", params)
	if err != nil {
		return "", nil, err
	}
	var r struct {
		SessionID string `json:"sessionId"`
		Meta      struct {
			ID string `json:"id"`
		} `json:"_meta"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return "", nil, fmt.Errorf("acp: bad session/new response: %.200s", raw)
	}
	if r.SessionID == "" {
		r.SessionID = r.Meta.ID // kiro answers in _meta
	}
	return r.SessionID, configValues(raw), nil
}

// Some agents also advertise boolean and numeric options.
func configValues(raw json.RawMessage) map[string]string {
	var doc struct {
		Options []struct {
			ID    string `json:"id"`
			Value any    `json:"currentValue"`
		} `json:"configOptions"`
	}
	values := make(map[string]string)
	if json.Unmarshal(raw, &doc) == nil {
		for _, option := range doc.Options {
			if value, ok := option.Value.(string); ok {
				values[option.ID] = value
			}
		}
	}
	return values
}

// SessionLoad attaches to an existing session (ACP session/load).
func (c *Conn) SessionLoad(ctx context.Context, id, cwd string, servers ...MCPServer) error {
	_, err := c.SessionLoadResult(ctx, id, cwd, servers...)
	return err
}

// SessionLoadResult is SessionLoad plus the raw result payload (config
// options, model/effort selection, etc.).
func (c *Conn) SessionLoadResult(ctx context.Context, id, cwd string, servers ...MCPServer) (json.RawMessage, error) {
	return c.Call(ctx, "session/load", SessionParams(cwd, id, servers...))
}

// SessionResume attaches to an existing session (dsh's session/resume).
func (c *Conn) SessionResume(ctx context.Context, id, cwd string, servers ...MCPServer) error {
	_, err := c.Call(ctx, "session/resume", SessionParams(cwd, id, servers...))
	return err
}

// SessionClose quiesces and releases one ACP session, flushing its persistence.
func (c *Conn) SessionClose(ctx context.Context, id string) error {
	_, err := c.Call(ctx, "session/close", map[string]any{"sessionId": id})
	return err
}

// SessionSetConfigOption sets an ACP session configuration option (e.g.
// kiro v3's "model" or "effortLevel").
func (c *Conn) SessionSetConfigOption(ctx context.Context, id, configID, value string) (map[string]string, error) {
	raw, err := c.Call(ctx, "session/set_config_option", map[string]any{
		"sessionId": id,
		"configId":  configID,
		"value":     value,
	})
	if err != nil {
		return nil, err
	}
	values := configValues(raw)
	if actual, ok := values[configID]; !ok {
		return nil, fmt.Errorf("acp: agent did not confirm %s %q", configID, value)
	} else if actual != value {
		return nil, fmt.Errorf("acp: requested %s %q, agent returned %q", configID, value, actual)
	}
	return values, nil
}

// SessionSetModel sets the legacy v2 ACP session model.
func (c *Conn) SessionSetModel(ctx context.Context, id, model string) error {
	_, err := c.Call(ctx, "session/set_model", map[string]any{
		"sessionId": id,
		"model":     model,
	})
	return err
}

// Prompt sends one user turn; the call returns when the turn ends.
func (c *Conn) Prompt(ctx context.Context, sessionID, text string) (string, error) {
	raw, err := c.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	if err != nil {
		return "", err
	}
	var r struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(raw, &r)
	return r.StopReason, nil
}

// StreamPrompt delivers updates in wire order for the worker's one active
// prompt. The read loop handles updates synchronously before the RPC reply,
// but the consumer can still have a backlog when Prompt returns.
// The bool reports whether the agent started producing output. Without
// that evidence a failed RPC may have rejected the prompt before execution.
func (c *Conn) StreamPrompt(ctx context.Context, id, text string, consume func(Update)) (bool, error) {
	return c.StreamPromptUntil(ctx, id, text, consume, nil)
}

// StreamPromptUntil keeps updates and permission requests attached while an
// agent finishes work it started independently of the prompt RPC.
func (c *Conn) StreamPromptUntil(ctx context.Context, id, text string, consume func(Update), settle func(context.Context) error) (bool, error) {
	// If the caller abandons an unfinished RPC (for example, a relay
	// timeout), retire the worker so its output cannot enter a later turn.
	// A normal stop uses session/cancel and waits for the RPC to finish.
	defer func() {
		if ctx.Err() != nil {
			_ = c.Close()
		}
	}()
	observed := false
	deliver := func(u Update) {
		switch u.SessionUpdate {
		case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "user_message_chunk":
			observed = true
		}
		consume(u)
	}
	updates := make(chan Update, 256)
	stop := make(chan struct{})
	permissions, cancelPermissions := context.WithCancel(ctx)
	c.updateMu.Lock()
	c.turn = &interactionTurn{id: id, ctx: permissions, stop: cancelPermissions, tools: map[string]Update{}}
	c.onUpdate = func(u Update) {
		if u.SessionID != id {
			return
		}
		select {
		case updates <- u:
		case <-stop:
		case <-ctx.Done():
		}
	}
	c.updateMu.Unlock()
	defer func() {
		cancelPermissions()
		c.updateMu.Lock()
		c.turn, c.onUpdate = nil, nil
		c.updateMu.Unlock()
	}()
	defer close(stop)

	type result struct {
		accepted bool
		err      error
	}
	done := make(chan result, 1)
	go func() {
		_, err := c.Prompt(ctx, id, text)
		accepted := err == nil
		if err == nil && settle != nil {
			err = settle(permissions)
		}
		done <- result{accepted, err}
	}()
	for {
		select {
		case u := <-updates:
			deliver(u)
		case res := <-done:
			for range len(updates) {
				if ctx.Err() != nil {
					return observed, ctx.Err()
				}
				deliver(<-updates)
			}
			// A failure while settling must never requeue an accepted prompt.
			return observed || (res.accepted && res.err != nil), res.err
		case <-ctx.Done():
			return observed, ctx.Err()
		}
	}
}

// Cancel interrupts the in-flight turn.
func (c *Conn) Cancel(ctx context.Context, sessionID string) error {
	// session/cancel is a notification; no response is expected, so write
	// directly rather than waiting on Call.
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sessionID}})
	if err != nil {
		return err
	}
	c.updateMu.RLock()
	turn := c.turn
	c.updateMu.RUnlock()
	if err := c.writeLine(body); err != nil {
		return err
	}
	if turn != nil && turn.id == sessionID {
		turn.stop()
	}
	return nil
}
