package acpsession

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

func TestToolTarget(t *testing.T) {
	cases := []struct {
		name, args, want string
	}{
		{"bash", `{"command":"ls -la"}`, "ls -la"},
		{"shell", `{"command":"echo hi"}`, "echo hi"},
		{"read", `{"file_path":"/a/b.go","offset":1}`, "/a/b.go"},
		{"read", `{"path":"/a/c.go"}`, "/a/c.go"},
		{"read", `{"url":"https://x/y"}`, "https://x/y"},
		{"write", `{"file_path":"/w.txt","content":"x"}`, "/w.txt"},
		{"edit", `{"path":"/e.txt","old_string":"a"}`, "/e.txt"},
		{"grep", `{"pattern":"foo.*bar","path":"."}`, "foo.*bar"},
		{"glob", `{"pattern":"**/*.go"}`, "**/*.go"},
		{"webfetch", `{"url":"https://a"}`, "https://a"},
		{"web_search", `{"query":"golang"}`, "golang"},
		// Unknown tool: first string value in document order, not key order.
		{"run_code", `{"description":"list files","code":"..."}`, "list files"},
		{"mystery", `{"b":"second","a":"first"}`, "second"},
		{"mystery", `{"n":1,"s":"str"}`, "str"},
		{"bash", `not json`, ""},
		{"bash", `{"command":123}`, ""},
		{"bash", `{}`, ""},
	}
	for _, tc := range cases {
		if got := ToolTarget(tc.name, tc.args); got != tc.want {
			t.Errorf("ToolTarget(%q, %s) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestToolTargetTruncates(t *testing.T) {
	long := strings.Repeat("x", 300)
	got := ToolTarget("bash", `{"command":"`+long+`"}`)
	if n := len([]rune(got)); n != 120 {
		t.Errorf("truncated target has %d runes, want 120", n)
	}
}

// TestAssemblerStub pins the read-only contract: the stub consumes nothing and
// never produces a turn, and the turn predicates are inert.
func TestUpdateTranslatorLiveToolAndUsage(t *testing.T) {
	tr := newUpdateTranslator()
	events := tr.translate(acp.Update{
		SessionUpdate: "tool_call",
		ToolCallID:    "call-1",
		Title:         "bash",
		Status:        "in_progress",
		RawInput:      json.RawMessage(`{"command":"ls -la"}`),
	})
	if len(events) != 1 || events[0].Type != backend.EventPart {
		t.Fatalf("tool_call events = %+v, want one part event", events)
	}
	part := decodePartEvent(t, events[0])
	if part.Type != "tool" || part.ToolName != "bash" || part.ToolTarget != "ls -la" || part.Content != "" {
		t.Fatalf("started tool part = %+v", part)
	}
	events = tr.translate(acp.Update{
		SessionUpdate: "tool_call_update",
		ToolCallID:    "call-1",
		Status:        "completed",
		RawContent:    json.RawMessage(`[{"type":"content","content":{"type":"text","text":"total 0"}}]`),
	})
	if len(events) != 1 || events[0].Type != backend.EventPart {
		t.Fatalf("tool_call_update events = %+v, want one part event", events)
	}
	part = decodePartEvent(t, events[0])
	if part.ToolName != "bash" || part.ToolTarget != "ls -la" || part.Content != "total 0" {
		t.Fatalf("finished tool part = %+v", part)
	}
	events = tr.translate(acp.Update{SessionUpdate: "usage_update", Used: 1234, Size: 200000})
	if len(events) != 1 || events[0].Type != backend.EventRuntime {
		t.Fatalf("usage_update events = %+v, want runtime event", events)
	}
	var rt core.SessionRuntime
	if err := json.Unmarshal(events[0].Raw, &rt); err != nil {
		t.Fatal(err)
	}
	if rt.ContextTokens != 1234 || rt.ContextWindow != 200000 {
		t.Fatalf("runtime = %+v", rt)
	}
}

func decodePartEvent(t *testing.T, ev backend.Event) core.TurnPart {
	t.Helper()
	var p struct {
		Part core.TurnPart `json:"part"`
	}
	if err := json.Unmarshal(ev.Raw, &p); err != nil {
		t.Fatal(err)
	}
	return p.Part
}

func TestRuntimeReserveEvictsLRUIdleWorker(t *testing.T) {
	r := NewRuntime(Profile{}, "unused", nil, 1, nil)
	old := &worker{id: "old", lastUsed: time.Now().Add(-time.Hour)}
	live := &worker{id: "new", lastUsed: time.Now()}
	r.workers["old"] = old
	r.workers["new"] = live
	victim, err := r.reserve()
	if err != nil || victim != old {
		t.Fatalf("reserve = (%+v, %v), want old worker victim", victim, err)
	}
	if _, ok := r.workers["old"]; ok {
		t.Error("victim remained in worker map")
	}
	r.mu.Lock()
	r.starting = 0
	r.workers["new"].busy = true
	r.mu.Unlock()
	if _, err := r.reserve(); err == nil || !strings.Contains(err.Error(), "all busy") {
		t.Fatalf("reserve with busy worker error = %v, want all busy", err)
	}
}

func TestLiveResponsesAcrossToolCalls(t *testing.T) {
	tr := newUpdateTranslator()
	for _, body := range []string{"first", "second"} {
		events := tr.translate(acp.Update{SessionUpdate: "agent_thought_chunk", RawContent: json.RawMessage(`{"type":"text","text":"private"}`)})
		if len(events) != 1 || events[0].Type != backend.EventTurnStatus || string(events[0].Raw) != `{"status":"thinking"}` {
			t.Fatalf("thought events = %+v", events)
		}
		content, _ := json.Marshal(map[string]string{"type": "text", "text": body})
		events = tr.translate(acp.Update{SessionUpdate: "agent_message_chunk", RawContent: content})
		if len(events) != 1 || events[0].Type != backend.EventPart {
			t.Fatalf("message events = %+v", events)
		}
		if p := decodePartEvent(t, events[0]); p.Type != "text" || p.Content != body {
			t.Fatalf("answer = %+v", p)
		}
		u := acp.Update{SessionUpdate: "tool_call", ToolCallID: body, Title: "bash"}
		start := tr.translate(u)
		u.SessionUpdate, u.Status = "tool_call_update", "in_progress"
		if events := tr.translate(u); len(events) != 0 {
			t.Fatal("unfinished tool prematurely marked complete")
		}
		u.Status = "completed"
		for _, batch := range [][]backend.Event{start, tr.translate(u)} {
			var p struct {
				ID string `json:"tool_id"`
			}
			if len(batch) != 1 || json.Unmarshal(batch[0].Raw, &p) != nil || p.ID != body {
				t.Fatalf("missing call ID in %+v", batch)
			}
		}
	}
}

func TestACPAnswersBeforeExit(t *testing.T) {
	const script = `IFS= read -r line
printf '%s\n' \
  '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"other","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ignore"}}}}' \
  '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"id","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"private"}}}}' \
  '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"id","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"reply"}}}}' \
  '{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}'
IFS= read -r line
`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	conn, err := acp.Start(ctx, "sh", []string{"-c", script}, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := NewRuntime(Profile{}, "", nil, 8, nil)
	w := &worker{conn: conn, id: "id", cwd: dir}
	r.workers[w.id] = w
	var got []string
	for ev := range r.runTurn(ctx, w, "hello", false) {
		got = append(got, ev.Type)
		switch ev.Type {
		case backend.EventPart:
			if p := decodePartEvent(t, ev); p.Type != "text" || p.Content != "reply" {
				t.Fatalf("answer=%+v", p)
			}
		case backend.EventProcessExit:
			if r.Has(w.id) {
				t.Fatal("worker busy at exit")
			}
		}
	}
	want := []string{"subprocess.started", "turn.user", "turn.status", "part", "subprocess.exit"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParallelEditsKeepNativeDiffAndResult(t *testing.T) {
	tr := newUpdateTranslator()
	for _, id := range []string{"a", "b"} {
		tr.translate(acp.Update{SessionUpdate: "tool_call", Title: "Edit", ToolCallID: id, Status: "pending"})
		events := tr.translate(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: id, Status: "in_progress", RawInput: json.RawMessage(`{"path":"same.go","old_string":"before","new_string":"` + id + `"}`)})
		if len(events) != 1 || len(decodePartEvent(t, events[0]).ToolEdits) != 1 {
			t.Fatal("missing pending diff")
		}
	}
	tr.translate(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: "a", RawContent: json.RawMessage(`[{"type":"diff","path":"same.go","oldText":"old","newText":"updated"}]`)})
	for _, id := range []string{"b", "a"} {
		status := "completed"
		want := "+updated"
		if id == "b" {
			status = "failed"
			want = "+b"
		}
		events := tr.translate(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: id, Status: status, RawContent: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"result"}}]`)})
		part := decodePartEvent(t, events[0])
		if part.Failed != (id == "b") || part.Content != "result" || len(part.ToolEdits) != 1 || !strings.Contains(part.ToolEdits[0].Patch, want) {
			t.Fatalf("result for %s: %+v", id, part)
		}
	}
}

func TestStatusOnlyCompletionKeepsOutput(t *testing.T) {
	tr := newUpdateTranslator()
	tr.translate(acp.Update{SessionUpdate: "tool_call", ToolCallID: "a", Name: "bash"})
	tr.translate(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: "a", Status: "in_progress", RawOutput: json.RawMessage(`{"stdout":"hello","stderr":"oops","metadata":"hidden"}`)})
	events := tr.translate(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: "a", Status: "failed"})
	if len(events) != 1 {
		t.Fatal(events)
	}
	p := decodePartEvent(t, events[0])
	if !p.Failed || p.Content != "hello\n[stderr]\noops" {
		t.Fatal(p)
	}
}

func TestManagedImageTool(t *testing.T) {
	path := strings.Repeat("directory/", 17) + "plot.png"
	args, _ := json.Marshal(map[string]string{"description": "plot", "file_path": path})
	const name = "mcp__srcode__show_image"
	if got := ToolTarget(name, string(args)); got != path {
		t.Fatalf("truncated native path: %s", got)
	}
	tr := newUpdateTranslator()
	for _, u := range []acp.Update{
		{SessionUpdate: "tool_call", ToolCallID: "plot", Title: name, Status: "pending"},
		{SessionUpdate: "tool_call_update", ToolCallID: "plot", Title: name, Status: "in_progress", RawInput: args},
	} {
		if got := tr.translate(u); len(got) != 0 {
			t.Fatalf("premature image: %+v", got)
		}
	}
	events := tr.translate(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: "plot", Status: "completed"})
	if len(events) != 1 {
		t.Fatalf("completion: %+v", events)
	}
	if part := decodePartEvent(t, events[0]); part.ToolName != name || part.ToolTarget != path || part.Failed {
		t.Fatalf("image: %+v", part)
	}
}
