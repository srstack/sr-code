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

func TestImageToolRegistration(t *testing.T) {
	const script = `for id in 1 2 3; do
	IFS= read -r line || exit 1
	printf '%s\n' "$line" >> requests
	printf '{"jsonrpc":"2.0","id":%d,"result":{"sessionId":"test"}}\n' "$id"
done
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
	if _, err := conn.SessionLoadResult(ctx, "test", dir, rt.MCPServers...); err != nil {
		t.Fatal(err)
	}
	rt.MCPServers = acp.SRCodeTools("/bin/srcode", "/tmp/hook.sock")
	if _, _, err := conn.SessionNewWithMeta(ctx, dir, nil, rt.MCPServers...); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.SessionLoadResult(ctx, "test", dir, rt.MCPServers...); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "requests"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"mcpServers":[]`) {
		t.Fatalf("unexpected requests: %s", raw)
	}
	for _, line := range lines[1:] {
		for _, want := range []string{`"name":"srcode"`, `"command":"/bin/srcode"`, `"args":["mcp-stdio"]`, `"name":"USHER_HOOK_SOCK"`, `"value":"/tmp/hook.sock"`} {
			if !strings.Contains(line, want) {
				t.Errorf("missing %s in %s", want, line)
			}
		}
	}
}

func TestImageToolReplay(t *testing.T) {
	for _, name := range []string{"mcp_srcode_show_image", "mcp_usher_show_image"} {
		data := buildShadowFromReplay("conv", "/work", "plot", "gemini", time.Now(), []acp.Update{
			{SessionID: "conv", SessionUpdate: "tool_call", Title: name, ToolCallID: "call", Status: "completed", RawInput: []byte(`{"file_path":"plot.png"}`)},
		})
		path := filepath.Join(t.TempDir(), "conv.jsonl")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		turns, _, err := jsonl.ReadTurns(path, 0)
		if err != nil || len(turns) == 0 {
			t.Fatalf("replay: %v, %s", err, data)
		}
		parts := turns[len(turns)-1].Parts
		if len(parts) != 1 || parts[0].ToolName != "show_image" || parts[0].ToolTarget != "plot.png" {
			t.Fatalf("parts: %+v", parts)
		}
	}
}

func TestOrchestratorConfigAndResume(t *testing.T) {
	const neon = "gemini-pro-orchestrator-neon"
	const carbon = "gemini-pro-orchestrator"
	catalog := &ModelCatalog{cached: []backend.Model{{ID: neon}, {ID: carbon}}}
	for _, id := range []string{neon, carbon} {
		if err := catalog.ValidateModel(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if catalog.ValidateModel(t.Context(), id+"#high") == nil {
			t.Fatalf("%s accepted ordinary effort", id)
		}
	}
	for _, tc := range []struct{ raw, model, effort string }{
		{`{"configOptions":[{"id":"model","currentValue":"gemini-pro-orchestrator"},{"id":"other","currentValue":true}],"models":{"currentModelId":"gemini-4-neon-high"}}`, carbon, ""},
		{`{"models":{"currentModelId":"gemini-pro-orchestrator-neon"}}`, neon, ""},
		{`{"models":{"currentModelId":"gemini-4-neon-xhigh"}}`, "gemini-4-neon", "xhigh"},
	} {
		if m, e := parseLoadConfig([]byte(tc.raw)); m != tc.model || e != tc.effort {
			t.Fatalf("resume got %q %q for %s", m, e, tc.raw)
		}
	}
}

func TestOrchestratorRequiresConfirmedPlanner(t *testing.T) {
	const script = `IFS= read -r request
case "$request" in *'"value":"gemini-pro-orchestrator-neon"'*) ;; *) exit 1;; esac
echo '{"jsonrpc":"2.0","id":1,"result":{"configOptions":[{"id":"model","currentValue":"gemini-pro-orchestrator-neon"}]}}'
IFS= read -r request
echo '{"jsonrpc":"2.0","id":2,"result":{"configOptions":[{"id":"mode","currentValue":"default"}]}}'
IFS= read -r eof`
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	dir := t.TempDir()
	conn, err := acp.Start(ctx, "sh", []string{"-c", script}, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rt := NewRuntime("", dir, 1, nil, nil)
	w := &worker{conn: conn, id: "test", model: "gemini-4-neon", effort: "high"}
	if err := rt.applyModel(ctx, w, "gemini-pro-orchestrator-neon"); err != nil || w.modelRef() != "gemini-pro-orchestrator-neon" {
		t.Fatalf("switch kept stale effort or failed: %q %v", w.modelRef(), err)
	}
	if err := rt.applyModel(ctx, w, "gemini-pro-orchestrator"); err == nil {
		t.Fatal("accepted unconfirmed planner")
	}
}

func TestScheduledWaitAndCumulativeUsage(t *testing.T) {
	start := time.Unix(100, 0)
	tasks := jobs{}
	schedule := acp.Update{ToolCallID: "timer", Name: "schedule", RawInput: []byte(`{"DurationSeconds":480}`), Status: "in_progress"}
	tasks.observe(schedule, start)
	tasks.observe(schedule, start.Add(time.Minute))
	if got := tasks.status(true); got.Status != "scheduled" || got.Until != 580000 {
		t.Fatal(got)
	}
	tasks.observe(acp.Update{ToolCallID: "run", Name: "run_command", RawInput: []byte(`{"CommandLine":"kubectl get pods","WaitMsBeforeAsync":1000}`)}, start)
	if got := tasks.status(false); got.Status != "running" || got.Message != "kubectl" {
		t.Fatal(got)
	}
	if got := tasks.status(true); got.Background != 2 || got.Status != "scheduled" {
		t.Fatal(got)
	}
	schedule.Status = "completed"
	tasks.observe(schedule, start)
	if got := tasks.status(true); got.Background != 1 || got.Status != "background" {
		t.Fatal(got)
	}
	tasks.observe(acp.Update{ToolCallID: "run", Status: "failed"}, start)
	if got := tasks.status(true); got.Status != "waiting" {
		t.Fatal(got)
	}

	var a jsonl.Assembler
	a.FeedLine(assistantLine("s", textBlocks("OK"), "m", start, ""))
	for _, raw := range []string{`{"antigravity":{"turnUsage":{"inputTokens":12}}}`, `{"antigravity":{"turnUsage":{"inputTokens":100,"outputTokens":50,"cachedReadTokens":22,"thoughtTokens":11}}}`} {
		a.FeedLine(usageLine("s", turnUsage([]byte(raw)), start))
	}
	got := a.Flush()
	if got == nil || got.Usage == nil || got.Usage.Input != 100 || got.Usage.Output != 50 || got.Usage.CacheRead != 22 || got.Usage.Thought != 11 {
		t.Fatalf("usage: %+v", got)
	}
}
