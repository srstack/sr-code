package appserver

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/hook"
)

type testWriteCloser struct{ bytes.Buffer }

func (*testWriteCloser) Close() error { return nil }

func TestThreadParamsCarryPolicySandboxAndNativeMCP(t *testing.T) {
	c := New("codex", hook.New(""), map[string]any{"sandbox": "workspace-write"}, map[string]any{
		"mcp_servers.srcode.command":                     "/usr/bin/srcode",
		"mcp_servers.srcode.args":                        []string{"mcp-stdio"},
		"mcp_servers.srcode.env_vars":                    []string{"USHER_HOOK_SOCK"},
		"mcp_servers.srcode.default_tools_approval_mode": "approve",
		"features.code_mode.direct_only_tool_namespaces": []string{"srcode"},
	}, nil, nil)
	p := c.threadParams("/work/project", "gpt-test")
	if p["approvalPolicy"] != "on-request" || p["sandbox"] != "workspace-write" || p["cwd"] != "/work/project" {
		t.Fatalf("missing thread policy params: %#v", p)
	}
	cfg := p["config"].(map[string]any)
	if cfg["mcp_servers.srcode.cwd"] != "/work/project" || cfg["model"] != "gpt-test" {
		t.Fatalf("missing per-thread config: %#v", cfg)
	}
	if cfg["mcp_servers.srcode.default_tools_approval_mode"] != "approve" {
		t.Fatalf("SR Code MCP approval mode was dropped: %#v", cfg)
	}
	args, ok := cfg["mcp_servers.srcode.args"].([]string)
	if !ok || len(args) != 1 || args[0] != "mcp-stdio" {
		t.Fatalf("MCP args are not a native array: %#v", cfg["mcp_servers.srcode.args"])
	}
	direct, ok := cfg["features.code_mode.direct_only_tool_namespaces"].([]string)
	if !ok || len(direct) != 1 || direct[0] != "srcode" {
		t.Fatalf("srcode namespace must be direct: %#v", direct)
	}
}

func TestResumeParamsSkipTurnHydration(t *testing.T) {
	c := New("codex", nil, nil, nil, nil, nil)
	p := c.resumeParams("thread-1", "/work/project", "")
	if p["threadId"] != "thread-1" || p["excludeTurns"] != true {
		t.Fatalf("resume params = %#v, want threadId + excludeTurns", p)
	}
}

func TestTurnCompletedCarriesErrorMessage(t *testing.T) {
	c := New("unused", nil, nil, nil, nil, nil)
	stream := &turnStream{done: make(chan TurnResult, 1), deltas: make(chan Delta, 1)}
	c.turns["thread-1"] = stream
	c.dispatch(rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-1","turn":{"status":"failed","error":{"message":"context exhausted"}}}`)})
	result := <-stream.done
	if result.Status != "failed" || result.Error != "context exhausted" {
		t.Fatalf("turn result = %+v, want failed with error message", result)
	}
}

func TestAgentMessageDeltaRoutesByThread(t *testing.T) {
	c := New("codex", nil, nil, nil, nil, nil)
	stream := &turnStream{done: make(chan TurnResult, 1), deltas: make(chan Delta, 2)}
	c.turns["thread-1"] = stream
	c.dispatch(rpcMessage{Method: "item/agentMessage/delta", Params: json.RawMessage(`{"threadId":"thread-1","turnId":"turn-1","itemId":"item-1","delta":"hello"}`)})
	select {
	case d := <-stream.deltas:
		if d.Kind != "text" || d.Text != "hello" {
			t.Fatalf("delta = %+v", d)
		}
	default:
		t.Fatal("agent message delta not routed")
	}
}

func TestInterruptStoppedClientIsNoop(t *testing.T) {
	c := New("definitely-not-a-command", hook.New(""), nil, nil, nil, nil)
	if err := c.Interrupt(context.Background(), "missing"); err != nil {
		t.Fatalf("interrupt stopped client: %v", err)
	}
}

func TestEnsureConcurrentWaitsForInitializedHandshake(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "requests")
	script := filepath.Join(dir, "fake-codex")
	body := `#!/bin/sh
IFS= read -r init
printf '%s\n' "$init" >> "$FAKE_LOG"
sleep 0.1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"userAgent":"fake/1"}}'
IFS= read -r initialized
printf '%s\n' "$initialized" >> "$FAKE_LOG"
while IFS= read -r line; do :; done
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	c := New(script, hook.New(""), nil, nil, []string{"FAKE_LOG=" + logPath}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- c.ensure(ctx) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var b []byte
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		b, _ = os.ReadFile(logPath)
		if strings.Count(strings.TrimSpace(string(b)), "\n") >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.Shutdown()
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"method":"initialized"`) {
		t.Fatalf("handshake requests: %s", b)
	}
}

func TestClientTracksSpontaneousTurnActivity(t *testing.T) {
	c := New("unused", nil, nil, nil, nil, nil)
	c.dispatch(rpcMessage{Method: "turn/started", Params: json.RawMessage(`{"threadId":"session-1","turn":{"id":"turn-1"}}`)})
	if !c.Busy("session-1") {
		t.Fatal("turn/started did not mark the session busy")
	}
	c.dispatch(rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"session-1","turn":{"id":"previous","status":"completed"}}`)})
	if !c.Busy("session-1") || c.active["session-1"] != "turn-1" {
		t.Fatal("an old completion cleared the new turn")
	}
	c.dispatch(rpcMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"session-1","turn":{"id":"turn-1","status":"completed"}}`)})
	if c.Busy("session-1") {
		t.Fatal("turn/completed did not clear session activity")
	}
}

func TestRawJSONContainsString(t *testing.T) {
	raw := json.RawMessage(`["accept",{"acceptWithExecpolicyAmendment":{}},"acceptForSession","decline"]`)
	if !rawJSONContainsString(raw, "acceptForSession") {
		t.Fatal("decision was not found")
	}
	if rawJSONContainsString(raw, "cancel") {
		t.Fatal("missing decision was reported present")
	}
	if rawJSONContainsString(json.RawMessage(`not json`), "accept") {
		t.Fatal("invalid JSON matched")
	}
}

func TestSupportsAllowAlways(t *testing.T) {
	if !supportsAllowAlways("execCommandApproval", nil) || !supportsAllowAlways("applyPatchApproval", nil) {
		t.Fatal("legacy approval method did not expose approved_for_session")
	}
	if !supportsAllowAlways("item/commandExecution/requestApproval", json.RawMessage(`["accept","acceptForSession"]`)) {
		t.Fatal("modern acceptForSession was not detected")
	}
	if supportsAllowAlways("item/commandExecution/requestApproval", json.RawMessage(`["accept","decline"]`)) {
		t.Fatal("modern request without acceptForSession exposed allow always")
	}
}

func TestPermissionsApprovalUsesPermissionProfileResponse(t *testing.T) {
	hooks := hook.New("")
	hooks.SetAutoApprove("thread-1", true)
	out := new(testWriteCloser)
	c := New("unused", hooks, nil, nil, nil, nil)
	c.in = out
	c.permissionsApproval(rpcMessage{
		ID:     json.RawMessage(`7`),
		Method: "item/permissions/requestApproval",
		Params: json.RawMessage(`{"threadId":"thread-1","turnId":"turn-1","itemId":"item-1","cwd":"/work","startedAtMs":1,"permissions":{"fileSystem":{"read":["/outside/image.png"]}}}`),
	})

	var response struct {
		Result struct {
			Permissions map[string]any `json:"permissions"`
			Scope       string         `json:"scope"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Result.Scope != "turn" || response.Result.Permissions["fileSystem"] == nil {
		t.Fatalf("unexpected permissions response: %s", out.Bytes())
	}
}

func TestPermissionsApprovalDenialReturnsEmptyProfile(t *testing.T) {
	out := new(testWriteCloser)
	c := New("unused", nil, nil, nil, nil, nil)
	c.in = out
	c.permissionsApproval(rpcMessage{
		ID:     json.RawMessage(`8`),
		Method: "item/permissions/requestApproval",
		Params: json.RawMessage(`{"threadId":"thread-1","turnId":"turn-1","itemId":"item-1","cwd":"/work","startedAtMs":1,"permissions":{"network":{"enabled":true}}}`),
	})

	var response struct {
		Result struct {
			Permissions map[string]any `json:"permissions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Result.Permissions) != 0 {
		t.Fatalf("denial granted permissions: %s", out.Bytes())
	}
}

func TestNewServerRequestsUseTheirOwnResponseShapes(t *testing.T) {
	tests := []struct {
		method string
		want   string
	}{
		{"mcpServer/elicitation/request", `"action":"decline"`},
		{"currentTime/read", `"currentTimeAt":`},
		{"item/tool/requestUserInput", `"error":`},
		{"unknown/newRequest", `"code":-32601`},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			out := new(testWriteCloser)
			c := New("unused", nil, nil, nil, nil, nil)
			c.in = out
			c.handleServerRequest(rpcMessage{ID: json.RawMessage(`9`), Method: tt.method, Params: json.RawMessage(`{}`)})
			if !strings.Contains(out.String(), tt.want) {
				t.Fatalf("response = %s, want %s", out.String(), tt.want)
			}
		})
	}
}

func TestMcpConfirmationElicitationUsesPermissionDecision(t *testing.T) {
	hooks := hook.New("")
	hooks.SetAutoApprove("thread-1", true)
	out := new(testWriteCloser)
	c := New("unused", hooks, nil, nil, nil, nil)
	c.in = out
	c.mcpElicitation(rpcMessage{
		ID:     json.RawMessage(`10`),
		Method: "mcpServer/elicitation/request",
		Params: json.RawMessage(`{"threadId":"thread-1","turnId":"turn-1","serverName":"other","mode":"form","message":"Allow this tool?","requestedSchema":{"type":"object","properties":{}}}`),
	})
	if !strings.Contains(out.String(), `"action":"accept"`) || !strings.Contains(out.String(), `"content":{}`) {
		t.Fatalf("response = %s", out.String())
	}
}

// answerFirstPending waits for the hook manager to surface a pending
// interaction and responds to it, simulating the web UI. Safe to run in a
// goroutine: failures are reported, not fatal (the caller's assertions on the
// missing response catch them).
func answerFirstPending(t *testing.T, hooks *hook.Manager, resp hook.Response) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if list := hooks.List(); len(list) > 0 {
			if err := hooks.Respond(list[0].ID, resp); err != nil {
				t.Errorf("respond: %v", err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no pending interaction surfaced")
}

func TestMcpInputFormDeclined(t *testing.T) {
	hooks := hook.New("")
	out := new(testWriteCloser)
	c := New("unused", hooks, nil, nil, nil, nil)
	c.in = out
	go answerFirstPending(t, hooks, hook.Response{Behavior: "deny"})
	c.mcpElicitation(rpcMessage{
		ID:     json.RawMessage(`11`),
		Method: "mcpServer/elicitation/request",
		Params: json.RawMessage(`{"threadId":"thread-1","serverName":"other","mode":"form","message":"Enter a value","requestedSchema":{"type":"object","required":["value"],"properties":{"value":{"type":"string"}}}}`),
	})
	if !strings.Contains(out.String(), `"action":"decline"`) {
		t.Fatalf("response = %s", out.String())
	}
}

func TestMcpInputFormAcceptedWithAnswers(t *testing.T) {
	hooks := hook.New("")
	out := new(testWriteCloser)
	c := New("unused", hooks, nil, nil, nil, nil)
	c.in = out
	go answerFirstPending(t, hooks, hook.Response{Behavior: "allow", Answers: map[string]string{"value": "hello"}})
	c.mcpElicitation(rpcMessage{
		ID:     json.RawMessage(`11`),
		Method: "mcpServer/elicitation/request",
		Params: json.RawMessage(`{"threadId":"thread-1","serverName":"other","mode":"form","message":"Enter a value","requestedSchema":{"type":"object","required":["value"],"properties":{"value":{"type":"string"}}}}`),
	})
	if !strings.Contains(out.String(), `"action":"accept"`) || !strings.Contains(out.String(), `"value":"hello"`) {
		t.Fatalf("response = %s", out.String())
	}
}

func TestRequestUserInputSurfacesQuestions(t *testing.T) {
	hooks := hook.New("")
	out := new(testWriteCloser)
	c := New("unused", hooks, nil, nil, nil, nil)
	c.in = out
	go answerFirstPending(t, hooks, hook.Response{Behavior: "allow", Answers: map[string]string{"Pick one": "Red"}})
	c.requestUserInput(rpcMessage{
		ID:     json.RawMessage(`12`),
		Method: "item/tool/requestUserInput",
		Params: json.RawMessage(`{"threadId":"thread-1","turnId":"turn-1","itemId":"item-1","questions":[{"id":"q1","header":"Color","question":"Pick one","options":[{"label":"Red"},{"label":"Blue"}]}]}`),
	})
	s := out.String()
	if !strings.Contains(s, `"answers"`) || !strings.Contains(s, `"q1"`) || !strings.Contains(s, `"Red"`) {
		t.Fatalf("response = %s", s)
	}
}

func TestRequestUserInputDenied(t *testing.T) {
	hooks := hook.New("")
	out := new(testWriteCloser)
	c := New("unused", hooks, nil, nil, nil, nil)
	c.in = out
	go answerFirstPending(t, hooks, hook.Response{Behavior: "deny"})
	c.requestUserInput(rpcMessage{
		ID:     json.RawMessage(`13`),
		Method: "item/tool/requestUserInput",
		Params: json.RawMessage(`{"threadId":"thread-1","questions":[{"id":"q1","question":"Pick one"}]}`),
	})
	if !strings.Contains(out.String(), `"error"`) {
		t.Fatalf("response = %s", out.String())
	}
}

func TestResolvedRequestWithdrawsQuestion(t *testing.T) {
	h := hook.New("")
	c := New("unused", h, nil, nil, nil, nil)
	pending, stop := h.SubscribePending()
	defer stop()
	c.dispatch(rpcMessage{ID: json.RawMessage(`42`), Method: "item/tool/requestUserInput", Params: json.RawMessage(`{"threadId":"t","questions":[{"id":"q","question":"Choose"}]}`)})
	select {
	case <-pending:
	case <-time.After(time.Second):
		t.Fatal("missing question")
	}
	c.dispatch(rpcMessage{Method: "serverRequest/resolved", Params: json.RawMessage(`{"threadId":"t","requestId":42}`)})
	deadline := time.Now().Add(time.Second)
	for len(h.List()) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(h.List()) > 0 {
		t.Fatal("resolved question still pending")
	}
}

func TestRepeatedQuestionTitlesUseIDs(t *testing.T) {
	h := hook.New("")
	c := New("unused", h, nil, nil, nil, nil)
	out := new(testWriteCloser)
	c.in = out
	go answerFirstPending(t, h, hook.Response{Behavior: "allow", Values: map[string][]string{"a": {"A"}, "b": {"B"}}})
	c.requestUserInput(rpcMessage{ID: json.RawMessage(`1`), Params: json.RawMessage(`{"threadId":"t","questions":[{"id":"a","question":"Which?"},{"id":"b","question":"Which?"}]}`)})
	if !strings.Contains(out.String(), `"a":{"answers":["A"]},"b":{"answers":["B"]}`) {
		t.Fatal(out.String())
	}
}

func TestSteerUsesNativeTurnID(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	c := New("", nil, nil, nil, nil, nil)
	c.in = w
	m := &Manager{workers: map[string]*worker{"s": {busy: true, client: c}}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	c.active["s"] = "turn-id"
	go func() { done <- m.Steer(ctx, "s", m.ActiveTurn("s"), "A") }()
	_ = r.SetReadDeadline(time.Now().Add(time.Second))
	var msg rpcMessage
	if err := json.NewDecoder(r).Decode(&msg); err != nil {
		t.Fatal(err)
	}
	c.dispatch(rpcMessage{ID: msg.ID, Result: json.RawMessage(`{}`)})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if msg.Method != "turn/steer" || string(msg.Params) != `{"expectedTurnId":"turn-id","input":[{"text":"A","text_elements":[],"type":"text"}],"threadId":"s"}` {
		t.Fatalf("request %s %s", msg.Method, msg.Params)
	}
	m.workers["s"].busy = false
	if m.ActiveTurn("s") != "" {
		t.Fatal("stale active turn")
	}
	if err := m.Steer(ctx, "s", "turn-id", "A"); err == nil {
		t.Fatal("steered idle worker")
	}
}

func TestMCPProgressIsScopedAndNotAnswerText(t *testing.T) {
	c := New("codex", hook.New(""), nil, nil, nil, nil)
	s := &turnStream{deltas: make(chan Delta, 2)}
	c.turns["thread"] = s
	c.active["thread"] = "turn"
	for _, params := range []string{
		`{"threadId":"thread","turnId":"old","message":"stale"}`,
		`{"threadId":"thread","turnId":"turn","itemId":"x","message":"44%"}`,
	} {
		c.dispatch(rpcMessage{Method: "item/mcpToolCall/progress", Params: json.RawMessage(params)})
	}
	if len(s.deltas) != 1 {
		t.Fatal(len(s.deltas))
	}
	if d := <-s.deltas; d.Kind != "mcp" || d.Text != "44%" {
		t.Fatal(d)
	}
}

func TestPlanUpdatesAreScopedAndNotAnswerText(t *testing.T) {
	c := New("codex", hook.New(""), nil, nil, nil, nil)
	s := &turnStream{deltas: make(chan Delta, 2)}
	c.turns["thread"] = s
	c.active["thread"] = "turn"
	for _, params := range []string{
		`{"threadId":"thread","turnId":"old","plan":[]}`,
		`{"threadId":"thread","turnId":"turn","plan":[{"step":"check"}]}`,
	} {
		c.dispatch(rpcMessage{Method: "turn/plan/updated", Params: json.RawMessage(params)})
	}
	if len(s.deltas) != 1 {
		t.Fatal(len(s.deltas))
	}
	if d := <-s.deltas; d.Kind != "plan" || d.Text != `[{"step":"check"}]` {
		t.Fatal(d)
	}
}
