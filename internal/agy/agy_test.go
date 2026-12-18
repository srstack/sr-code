package agy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/jsonl"
)

func TestParseModelCatalog(t *testing.T) {
	models, def, effort, ok := parseModelCatalog(
		"Fetching available models...\n" +
			"gemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\n" +
			"gemini-4-hydrogen-xhigh\tGemini 4 Hydrogen (XHigh)\n" +
			"gemini-4-hydrogen-medium\tGemini 4 Hydrogen (Medium)\n" +
			"gemini-4-hydrogen-low\tGemini 4 Hydrogen (Low)\n")
	if !ok || len(models) != 1 || models[0].ID != "gemini-4-hydrogen" || models[0].DisplayName != "Gemini 4 Hydrogen" {
		t.Fatalf("models = %+v ok=%v", models, ok)
	}
	if got := models[0].ThinkingLevels; len(got) != 4 || got[0] != "low" || got[1] != "medium" || got[2] != "high" || got[3] != "xhigh" {
		t.Fatalf("levels = %v", got)
	}
	if def != "gemini-4-hydrogen" || effort != "high" {
		t.Fatalf("default = %q effort=%q", def, effort)
	}
}

func TestBuildShadowFromReplay(t *testing.T) {
	ts := time.Unix(1797514900, 0).UTC()
	updates := []acp.Update{
		{SessionID: "conv-1", SessionUpdate: "user_message_chunk", RawContent: []byte(`{"type":"text","text":"run echo"}`)},
		{SessionID: "conv-1", SessionUpdate: "tool_call", ToolCallID: "call_1", Name: "run_command", Title: "echo hi",
			Status: "completed", RawInput: []byte(`{"CommandLine":"echo hi"}`),
			RawContent: []byte(`[{"type":"content","content":{"type":"text","text":"hi\n"}}]`)},
		{SessionID: "conv-1", SessionUpdate: "agent_message_chunk", RawContent: []byte(`{"type":"text","text":"done"}`)},
	}
	data := buildShadowFromReplay("conv-1", "/work", "run echo", "gemini-4-hydrogen#high", ts, updates)
	text := string(data)
	for _, want := range []string{`"tool_use"`, `"tool_result"`, `"command":"echo hi"`, `"content":"hi\n"`, `"text":"done"`, `"model":"gemini-4-hydrogen#high"`} {
		if !strings.Contains(text, want) {
			t.Errorf("shadow missing %q:\n%s", want, text)
		}
	}
	path := filepath.Join(t.TempDir(), "conv-1.jsonl")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	turns, total, err := jsonl.ReadTurns(path, 0)
	if err != nil || total != 2 || len(turns) != 2 {
		t.Fatalf("turns=%+v total=%d err=%v", turns, total, err)
	}
	if turns[0].Role != "user" || turns[1].Role != "assistant" || len(turns[1].Parts) != 2 {
		t.Fatalf("turns = %+v", turns)
	}
	if turns[1].Parts[0].Type != "tool" || turns[1].Parts[0].ToolTarget != "echo hi" || turns[1].Parts[1].Type != "text" || turns[1].Parts[1].Content != "done" {
		t.Fatalf("parts = %+v", turns[1].Parts)
	}
}

func TestRunTurnKeepsACPUpdatesBeforePromptResponse(t *testing.T) {
	const chunks = 640
	const script = `IFS= read -r line
printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"private"}}}}'
i=0
while [ "$i" -lt 640 ]; do
  printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}}'
  i=$((i+1))
done
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}'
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
	rt := NewRuntime("", dir, 1, nil, nil)
	w := &worker{conn: conn, id: "test", cwd: dir, busy: true}
	rt.workers[w.id] = w

	var deltas, thoughts int
	var exited bool
	for ev := range rt.runTurn(ctx, w, "test prompt", false) {
		switch ev.Type {
		case backend.EventTurnStatus:
			if string(ev.Raw) != `{"status":"thinking"}` {
				t.Fatalf("thought status = %s", ev.Raw)
			}
			thoughts++
		case backend.EventPartDelta:
			if string(ev.Raw) != `{"delta":"x"}` {
				t.Fatalf("answer = %s", ev.Raw)
			}
			deltas++
		case backend.EventProcessExit:
			exited = true
			if rt.Has(w.id) {
				t.Fatal("worker still busy after exit event")
			}
		}
	}
	if thoughts != 1 {
		t.Fatalf("got %d thought statuses", thoughts)
	}
	if !exited || deltas != chunks {
		t.Fatalf("exit=%v, got %d chunks, want %d", exited, deltas, chunks)
	}
	raw, err := os.ReadFile(logPath(rt.root, w.cwd, w.id))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), strings.Repeat("x", chunks)) {
		t.Fatal("shadow transcript did not retain every chunk")
	}
}

func TestCommitShadowKeepsLiveAppend(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	tmp := filepath.Join(dir, ".replay")
	if err := os.WriteFile(path, []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := appendShadow(path, []byte(`"live"`)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("stale replay\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := NewRuntime("", dir, 1, nil, nil)
	committed, err := rt.commitShadow("session", path, tmp, before)
	if err != nil || committed {
		t.Fatalf("changed shadow committed=%v, err=%v", committed, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "original\n\"live\"\n" {
		t.Fatalf("live shadow = %q, err=%v", raw, err)
	}
}

func TestRejectedEffortReleasesAntigravityWorker(t *testing.T) {
	const script = `IFS= read -r line
printf '%s\n' '{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"invalid level"}}'
IFS= read -r line
`
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	conn, err := acp.Start(ctx, "sh", []string{"-c", script}, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rt := NewRuntime("", dir, 1, nil, nil)
	w := &worker{conn: conn, id: "test", cwd: dir, model: "gemini", effort: "high"}
	rt.workers[w.id] = w
	if events, err := rt.SendWithModel(ctx, w.id, "blocked", dir, "gemini#low"); err == nil || events != nil || w.busy || w.effort != "high" {
		t.Fatalf("failed effort: err=%v, busy=%v, effort=%q", err, w.busy, w.effort)
	}
}
