package codexrollout

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/nexustar/usher/internal/core"
)

const toolFixture = "testdata/rollout-tool.jsonl"
const helloFixture = "testdata/rollout-hello.jsonl"

func TestSessionIDFromPath(t *testing.T) {
	got := SessionIDFromPath("rollout-2026-06-14T00-32-29-019ec19c-f453-7153-a442-3d7239446e01.jsonl")
	want := "019ec19c-f453-7153-a442-3d7239446e01"
	if got != want {
		t.Fatalf("SessionIDFromPath = %q, want %q", got, want)
	}
	if got := SessionIDFromPath("not-a-rollout.jsonl"); got != "" {
		t.Errorf("expected empty id for nameless file, got %q", got)
	}
}

func TestReadSessionMeta(t *testing.T) {
	meta, err := ReadSessionMeta(toolFixture)
	if err != nil {
		t.Fatal(err)
	}
	if meta.ID != "019ec19c-f453-7153-a442-3d7239446e01" {
		t.Errorf("ID = %q", meta.ID)
	}
	if meta.Cwd != "/tmp/codex-probe" {
		t.Errorf("Cwd = %q", meta.Cwd)
	}
	if meta.Title != "" {
		t.Errorf("Title = %q, want empty (codex has no ai-title)", meta.Title)
	}
	if !strings.HasPrefix(meta.Prompt, "Read the file sample.txt") {
		t.Errorf("Prompt = %q, want it to start with the user prompt", meta.Prompt)
	}
	if meta.StartedAt.IsZero() {
		t.Error("StartedAt is zero")
	}
	if meta.LastEventAt.Before(meta.StartedAt) {
		t.Errorf("LastEventAt %v before StartedAt %v", meta.LastEventAt, meta.StartedAt)
	}
}

func TestReadSessionMetaSubagent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout-2026-07-13T00-00-00-019f5723-e850-7c71-b2e5-7735abe145fb.jsonl")
	raw := `{"timestamp":"2026-07-13T00:00:00Z","type":"session_meta","payload":{"id":"019f5723-e850-7c71-b2e5-7735abe145fb","cwd":"/tmp/project","thread_source":"subagent","parent_thread_id":"019f5228-434c-76d1-8459-4279b2d87ba3","agent_nickname":"Archimedes","agent_path":"/root/review"}}`
	if err := os.WriteFile(path, []byte(raw+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := ReadSessionMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.IsSubagent || meta.ParentID != "019f5228-434c-76d1-8459-4279b2d87ba3" || meta.AgentName != "Archimedes" {
		t.Fatalf("subagent meta = %+v", meta)
	}
}

func TestSubagentInheritedHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	raw := `{"type":"session_meta","payload":{"id":"child","session_id":"root","cwd":"/worktree","thread_source":"subagent","parent_thread_id":"parent","agent_nickname":"Ada","subagent_history_start_ordinal":5}}
{"type":"session_meta","payload":{"id":"parent","thread_source":"subagent","parent_thread_id":"root","agent_nickname":"Bob","subagent_history_start_ordinal":3}}
{"type":"session_meta","payload":{"id":"root","cwd":"/project","source":"vscode"}}
{"type":"event_msg","payload":{"type":"user_message","message":"parent prompt"}}
{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"parent-tool","arguments":"{}"}}
{"type":"event_msg","payload":{"type":"user_message","message":"child task"}}
{"type":"event_msg","payload":{"type":"agent_message","message":"done"}}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := ReadSessionMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.IsSubagent || meta.ID != "child" || meta.ParentID != "parent" || meta.AgentName != "Ada" || meta.Cwd != "/worktree" || meta.Prompt != "child task" {
		t.Errorf("child metadata = %+v", meta)
	}
	turns, total, err := ReadTurns(path, 0)
	if err != nil || total != 2 || len(turns) != 2 || turns[0].Content != "child task" || len(turns[1].Parts) != 1 || turns[1].Parts[0].Content != "done" {
		t.Fatalf("child transcript = %+v, total=%d, err=%v", turns, total, err)
	}
}

func TestInheritedHeaderWithoutOrdinal(t *testing.T) {
	for _, tc := range []struct {
		name, owner, inherited string
		subagent               bool
	}{
		{"child", `"thread_source":"subagent","parent_thread_id":"parent"`, `"source":"vscode"`, true},
		{"fork", `"source":"vscode","forked_from_id":"parent"`, `"thread_source":"subagent","parent_thread_id":"root"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rollout.jsonl")
			raw := `{"type":"session_meta","payload":{"id":"owner",` + tc.owner + `}}
{"type":"session_meta","payload":{"id":"parent",` + tc.inherited + `}}
{"type":"event_msg","payload":{"type":"user_message","message":"keep me"}}
`
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			meta, err := ReadSessionMeta(path)
			if err != nil || meta.ID != "owner" || meta.IsSubagent != tc.subagent || meta.Prompt != "keep me" {
				t.Fatalf("metadata = %+v, err=%v", meta, err)
			}
		})
	}
}

func TestReadTurns_ToolSession(t *testing.T) {
	turns, total, err := ReadTurns(toolFixture, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(turns) != 2 {
		t.Fatalf("got %d turns (total %d), want 2; turns=%+v", len(turns), total, turns)
	}

	// Turn 1: the real user prompt, sourced from event_msg user_message (clean,
	// no <environment_context> noise from the response_item stream).
	u := turns[0]
	if u.Role != "user" {
		t.Fatalf("turn 0 role = %q, want user", u.Role)
	}
	if !strings.Contains(u.Content, "how many lines") {
		t.Errorf("user content = %q", u.Content)
	}
	if strings.Contains(u.Content, "environment_context") {
		t.Errorf("injected context leaked into user turn: %q", u.Content)
	}

	// Turn 2: assistant text, then a tool call+output folded into one part by
	// call_id, then the final assistant text — in chronological order.
	a := turns[1]
	if a.Role != "assistant" {
		t.Fatalf("turn 1 role = %q, want assistant", a.Role)
	}
	if len(a.Parts) != 3 {
		t.Fatalf("assistant parts = %d, want 3; parts=%+v", len(a.Parts), a.Parts)
	}
	if a.Parts[0].Type != "text" || !strings.Contains(a.Parts[0].Content, "read") {
		t.Errorf("part 0 = %+v, want text mentioning read", a.Parts[0])
	}
	tool := a.Parts[1]
	if tool.Type != "tool" {
		t.Errorf("part 1 type = %q, want tool", tool.Type)
	}
	if tool.ToolName != "Shell" {
		t.Errorf("tool name = %q, want Shell", tool.ToolName)
	}
	if tool.ToolTarget != "wc -l sample.txt" {
		t.Errorf("tool target = %q, want 'wc -l sample.txt'", tool.ToolTarget)
	}
	if !strings.Contains(tool.Content, "3 sample.txt") {
		t.Errorf("tool output = %q, want it to contain the wc result", tool.Content)
	}
	if a.Parts[2].Type != "text" || !strings.Contains(a.Parts[2].Content, "3 lines") {
		t.Errorf("part 2 = %+v, want final text with '3 lines'", a.Parts[2])
	}
}

func TestReadTurns_HelloSession(t *testing.T) {
	// A no-tool session must still parse into at least one user + assistant turn
	// without panicking on the absence of function_call lines.
	turns, total, err := ReadTurns(helloFixture, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Fatal("no turns parsed from hello session")
	}
	var sawAssistantText bool
	for _, tn := range turns {
		for _, p := range tn.Parts {
			if p.Type == "text" {
				sawAssistantText = true
			}
		}
	}
	if !sawAssistantText {
		t.Error("expected at least one assistant text part")
	}
}

func TestAssemblerModelFromTurnContext(t *testing.T) {
	asm := NewAssembler()
	for _, ln := range []string{
		`{"timestamp":"2026-06-15T00:00:00Z","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-5.5"}}`,
		`{"timestamp":"2026-06-15T00:00:01Z","type":"event_msg","payload":{"type":"agent_message","message":"hi"}}`,
		`{"timestamp":"2026-06-15T00:00:02Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
	} {
		asm.Feed([]byte(ln))
	}
	if got := asm.Model(); got != "gpt-5.5" {
		t.Errorf("Model() = %q, want gpt-5.5 (from turn_context)", got)
	}
	turns, _, err := ReadTurns(helloFixture, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture's assistant turns should carry the model stamped from its own
	// turn_context lines (proving the file path, not just the synthetic feed).
	var stamped bool
	for _, tn := range turns {
		if tn.Role == "assistant" && tn.Model != "" {
			stamped = true
		}
	}
	if !stamped {
		t.Error("no assistant turn carried a model from the rollout's turn_context")
	}
}

func TestAssemblerTurnEndTime(t *testing.T) {
	asm := NewAssembler()
	var done []core.Turn
	for _, ln := range []string{
		`{"timestamp":"2026-06-15T00:00:01Z","type":"event_msg","payload":{"type":"agent_message","message":"working"}}`,
		`{"timestamp":"2026-06-15T00:00:05Z","type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"c1","arguments":"{\"command\":\"ls\"}"}}`,
		`{"timestamp":"2026-06-15T00:00:09Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"ok"}}`,
		`{"timestamp":"2026-06-15T00:00:12Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
	} {
		completed, _ := asm.Feed([]byte(ln))
		done = append(done, completed...)
	}
	if len(done) != 1 {
		t.Fatalf("got %d completed turns, want 1", len(done))
	}
	if want := time.Date(2026, 6, 15, 0, 0, 1, 0, time.UTC); !done[0].Time.Equal(want) {
		t.Errorf("Time = %v, want %v (turn start)", done[0].Time, want)
	}
	if want := time.Date(2026, 6, 15, 0, 0, 12, 0, time.UTC); !done[0].EndTime.Equal(want) {
		t.Errorf("EndTime = %v, want %v (task_complete)", done[0].EndTime, want)
	}
}

// The assembler must honor the announced v2 rename of the end-of-turn event
// like the tailer's IsTurnComplete does: turn_complete stamps UUID (the fork
// anchor) and EndTime and flushes the turn — not just task_complete.
func TestAssemblerTurnCompleteV2Rename(t *testing.T) {
	asm := NewAssembler()
	var done []core.Turn
	for _, ln := range []string{
		`{"timestamp":"2026-06-15T00:00:01Z","type":"event_msg","payload":{"type":"agent_message","message":"hi"}}`,
		`{"timestamp":"2026-06-15T00:00:05Z","type":"event_msg","payload":{"type":"turn_complete","turn_id":"t9"}}`,
	} {
		completed, _ := asm.Feed([]byte(ln))
		done = append(done, completed...)
	}
	if len(done) != 1 {
		t.Fatalf("got %d completed turns, want 1", len(done))
	}
	if done[0].UUID != "t9" {
		t.Errorf("UUID = %q, want t9 (fork anchor from turn_complete)", done[0].UUID)
	}
	if want := time.Date(2026, 6, 15, 0, 0, 5, 0, time.UTC); !done[0].EndTime.Equal(want) {
		t.Errorf("EndTime = %v, want %v", done[0].EndTime, want)
	}
}

// Paginated rollouts (Codex ≥0.146) carry no user_message/agent_message
// events; the conversation must still group into user/assistant turns from
// item_completed UserMessage/AgentMessage items, with tools interleaved and
// ContextCompaction surfacing as a system turn.
func TestAssemblerPaginatedItemStream(t *testing.T) {
	asm := NewAssembler()
	var done []core.Turn
	for _, ln := range []string{
		`{"timestamp":"2026-06-15T00:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"/repo","history_mode":"paginated"}}`,
		`{"timestamp":"2026-06-15T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /repo\n\n<INSTRUCTIONS>…"}]}}`,
		`{"timestamp":"2026-06-15T00:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"fix the bug"}]}}}`,
		`{"timestamp":"2026-06-15T00:00:03Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m1","phase":"commentary","content":[{"type":"Text","text":"looking into it"}]}}}`,
		`{"timestamp":"2026-06-15T00:00:04Z","type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"c1","arguments":"{\"command\":\"ls\"}"}}`,
		`{"timestamp":"2026-06-15T00:00:05Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"ok"}}`,
		`{"timestamp":"2026-06-15T00:00:06Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m2","phase":"final_answer","content":[{"type":"Text","text":"done"}]}}}`,
		`{"timestamp":"2026-06-15T00:00:07Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
		`{"timestamp":"2026-06-15T00:00:08Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"ContextCompaction","id":"cc1"}}}`,
	} {
		completed, _ := asm.Feed([]byte(ln))
		done = append(done, completed...)
	}
	if len(done) != 3 {
		t.Fatalf("got %d completed turns, want 3 (user, assistant, system): %+v", len(done), done)
	}
	if done[0].Role != "user" || done[0].Content != "fix the bug" {
		t.Errorf("turn 0 = %+v, want user 'fix the bug'", done[0])
	}
	a := done[1]
	if a.Role != "assistant" {
		t.Fatalf("turn 1 role = %q, want assistant", a.Role)
	}
	if len(a.Parts) != 3 || a.Parts[0].Type != "text" || a.Parts[0].Content != "looking into it" ||
		a.Parts[1].Type != "tool" || a.Parts[2].Type != "text" || a.Parts[2].Content != "done" {
		t.Errorf("assistant parts = %+v, want text/tool/text", a.Parts)
	}
	if done[2].Role != "system" || done[2].Content != "Context compacted" {
		t.Errorf("turn 2 = %+v, want system 'Context compacted'", done[2])
	}
}

// ReadSessionMeta must derive prompt and last-input time from item_completed
// UserMessage items when a paginated rollout has no user_message events —
// otherwise the session lists as "(untitled)" and sorts wrong.
func TestReadSessionMetaPaginated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout-2026-06-15T00-00-00-019ffc18-128f-7473-968c-65e69495fdf1.jsonl")
	lines := []string{
		`{"timestamp":"2026-06-15T00:00:00Z","type":"session_meta","payload":{"id":"019ffc18-128f-7473-968c-65e69495fdf1","cwd":"/repo","history_mode":"paginated"}}`,
		`{"timestamp":"2026-06-15T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /repo"}]}}`,
		`{"timestamp":"2026-06-15T00:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"first prompt"}]}}}`,
		`{"timestamp":"2026-06-15T00:00:03Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m1","content":[{"type":"Text","text":"reply"}]}}}`,
		`{"timestamp":"2026-06-15T00:00:04Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u2","content":[{"type":"text","text":"second prompt"}]}}}`,
		`{"timestamp":"2026-06-15T00:00:05Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := ReadSessionMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Prompt != "first prompt" {
		t.Errorf("Prompt = %q, want %q", meta.Prompt, "first prompt")
	}
	if want := time.Date(2026, 6, 15, 0, 0, 4, 0, time.UTC); !meta.LastInputAt.Equal(want) {
		t.Errorf("LastInputAt = %v, want %v (last UserMessage item)", meta.LastInputAt, want)
	}
	if meta.Cwd != "/repo" {
		t.Errorf("Cwd = %q, want /repo", meta.Cwd)
	}
}

func TestIsTaskCompleteV2Rename(t *testing.T) {
	v2 := `{"type":"event_msg","payload":{"type":"turn_complete","turn_id":"t1"}}`
	if !isTaskComplete([]byte(v2), "t1") {
		t.Error("turn_complete with matching turn_id not recognized as fork end")
	}
	if isTaskComplete([]byte(v2), "other") {
		t.Error("turn_id mismatch must not match")
	}
}

func TestIsTurnComplete(t *testing.T) {
	complete := `{"timestamp":"2026-06-14T00:00:00Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"x"}}`
	if !IsTurnComplete([]byte(complete)) {
		t.Error("task_complete not detected as turn-complete")
	}
	v2 := `{"type":"event_msg","payload":{"type":"turn_complete","turn_id":"x"}}`
	if !IsTurnComplete([]byte(v2)) {
		t.Error("turn_complete (announced v2 rename) not detected as turn-complete")
	}
	for _, neg := range []string{
		`{"type":"event_msg","payload":{"type":"task_started"}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"hi"}}`,
		`{"type":"response_item","payload":{"type":"message"}}`,
		`not json`,
	} {
		if IsTurnComplete([]byte(neg)) {
			t.Errorf("false positive on %q", neg)
		}
	}
}

func TestIsTurnActivity(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		// Submit-time records: written whether or not the model ever runs.
		{`{"type":"turn_context","payload":{"model":"gpt-5"}}`, false},
		{`{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}`, false},
		{`{"type":"response_item","payload":{"type":"message","role":"user"}}`, false},
		// task_complete is completion, not activity — turnComplete's job.
		{`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"x"}}`, false},
		{`not json`, false},
		// Model output: proof a real turn is in flight.
		{`{"type":"event_msg","payload":{"type":"task_started"}}`, true},
		{`{"type":"event_msg","payload":{"type":"turn_started"}}`, true}, // announced v2 rename
		{`{"type":"event_msg","payload":{"type":"agent_message","message":"hello"}}`, true},
		{`{"type":"event_msg","payload":{"type":"agent_reasoning","text":"…"}}`, true},
		{`{"type":"response_item","payload":{"type":"message","role":"assistant"}}`, true},
		{`{"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"c1"}}`, true},
		{`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c1"}}`, true},
		{`{"type":"response_item","payload":{"type":"reasoning"}}`, true},
	} {
		if got := IsTurnActivity([]byte(tc.line)); got != tc.want {
			t.Errorf("IsTurnActivity(%s) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestTurnAbortedAndMalformedTimestampCompletion(t *testing.T) {
	for _, raw := range []string{
		`{"type":"event_msg","payload":{"type":"turn_aborted"}}`,
		`{"type":"event_msg","payload":{"type":"task_aborted"}}`,
	} {
		if !IsTurnAborted([]byte(raw)) {
			t.Errorf("IsTurnAborted(%s) = false", raw)
		}
	}
	// Errors may be retried and followed by a normal completion: not an abort.
	for _, raw := range []string{
		`{"type":"error","payload":{"message":"rate limited"}}`,
		`{"type":"event_msg","payload":{"type":"error"}}`,
	} {
		if IsTurnAborted([]byte(raw)) {
			t.Errorf("IsTurnAborted(%s) = true", raw)
		}
	}

	a := NewAssembler()
	a.Feed([]byte(`{"timestamp":"2026-01-01T00:00:00Z","type":"event_msg","payload":{"type":"agent_message","message":"done"}}`))
	done, _ := a.Feed([]byte(`{"timestamp":"v2-not-rfc3339","type":"event_msg","payload":{"type":"turn_complete","turn_id":"t-v2"}}`))
	if len(done) != 1 || done[0].UUID != "t-v2" {
		t.Fatalf("malformed timestamp completion = %+v, want one turn with UUID t-v2", done)
	}
}

func TestAssemblerAppServerMCPToolCall(t *testing.T) {
	a := NewAssembler()
	raw := `{"timestamp":"2026-07-11T17:39:19Z","type":"event_msg","payload":{"type":"mcp_tool_call_end","call_id":"mcp-1","invocation":{"server":"usher","tool":"show_image","arguments":{"file_path":"/tmp/grassland.png"}},"result":{"Ok":{"content":[{"type":"text","text":"{\"w\":1536,\"h\":1024}"}],"isError":false}}}}`
	_, part := a.Feed([]byte(raw))
	if part == nil {
		t.Fatal("mcp_tool_call_end did not produce a turn part")
	}
	if part.Type != "tool" || part.ToolName != "mcp__usher__show_image" || part.ToolTarget != "/tmp/grassland.png" {
		t.Fatalf("unexpected part: %+v", *part)
	}
	if !strings.Contains(part.Content, `"w":1536`) {
		t.Fatalf("missing MCP result dimensions: %q", part.Content)
	}
}

func TestAssemblerProjectsContextCompacted(t *testing.T) {
	a := NewAssembler()
	a.Feed([]byte(`{"timestamp":"2026-07-14T14:51:25Z","type":"event_msg","payload":{"type":"agent_message","message":"before"}}`))
	completed, _ := a.Feed([]byte(`{"timestamp":"2026-07-14T14:51:26Z","type":"event_msg","payload":{"type":"context_compacted"}}`))
	if len(completed) != 2 || completed[0].Role != "assistant" || completed[1].Role != "system" {
		t.Fatalf("context compacted completed = %+v", completed)
	}
	if completed[1].Content != "Context compacted" {
		t.Fatalf("system content = %q", completed[1].Content)
	}
}

func TestAssemblerCanonicalMCPItemAndLegacyDedup(t *testing.T) {
	a := NewAssembler()
	canonical := `{"timestamp":"2026-07-11T17:39:19Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"mcp_tool_call","id":"mcp-1","server":"usher","tool":"show_image","arguments":{"file_path":"/tmp/a.png"},"status":"completed","result":{"content":[{"type":"text","text":"{\"w\":10,\"h\":20}"}],"isError":false}}}}`
	_, part := a.Feed([]byte(canonical))
	if part == nil || part.ToolName != "mcp__usher__show_image" || part.ToolTarget != "/tmp/a.png" {
		t.Fatalf("canonical part: %+v", part)
	}
	legacy := `{"timestamp":"2026-07-11T17:39:20Z","type":"event_msg","payload":{"type":"mcp_tool_call_end","call_id":"mcp-1","invocation":{"server":"usher","tool":"show_image","arguments":{"file_path":"/tmp/a.png"}},"result":{"Ok":{"content":[{"type":"text","text":"duplicate"}]}}}}`
	if _, duplicate := a.Feed([]byte(legacy)); duplicate != nil {
		t.Fatalf("legacy duplicate emitted: %+v", duplicate)
	}
	turn := a.Flush()
	if turn == nil || len(turn.Parts) != 1 {
		t.Fatalf("deduped turn: %+v", turn)
	}
}

func TestAssemblerCurrentCodexToolEvents(t *testing.T) {
	a := NewAssembler()
	lines := []string{
		`{"timestamp":"2026-07-12T00:00:00Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"exec","input":"const r = await tools.exec_command({cmd:\"git status --short\"}); text(r.output)"}}`,
		`{"timestamp":"2026-07-12T00:00:01Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","name":"exec","output":[{"type":"input_text","text":" M file.go"}]}}`,
		`{"timestamp":"2026-07-12T00:00:02Z","type":"event_msg","payload":{"type":"patch_apply_end","call_id":"p1","success":true,"status":"completed","changes":{"internal/a.go":{"type":"update","unified_diff":"@@ -1 +1 @@\n-old\n+new"}}}}`,
		`{"timestamp":"2026-07-12T00:00:03Z","type":"event_msg","payload":{"type":"exec_command_end","call_id":"e1","command":["go","test","./..."],"aggregated_output":"ok"}}`,
		`{"timestamp":"2026-07-12T00:00:04Z","type":"event_msg","payload":{"type":"web_search_end","call_id":"w1","query":"Codex protocol","action":{"type":"search"}}}`,
		`{"timestamp":"2026-07-12T00:00:05Z","type":"event_msg","payload":{"type":"image_generation_end","call_id":"i1","status":"completed","result":"very-large-base64-must-not-render","saved_path":"/tmp/generated.png"}}`,
	}
	for _, line := range lines {
		a.Feed([]byte(line))
	}
	turn := a.Flush()
	if turn == nil || len(turn.Parts) != 5 {
		t.Fatalf("parts = %+v, want 5", turn)
	}
	checks := []struct{ name, target, content string }{
		{"Shell", "git status --short", "M file.go"},
		{"Edit", "internal/a.go", "+new"},
		{"Shell", "go test ./...", "ok"},
		{"WebSearch", "Codex protocol", "search"},
		{"ImageGeneration", "/tmp/generated.png", "completed"},
	}
	for i, want := range checks {
		got := turn.Parts[i]
		if got.ToolName != want.name || got.ToolTarget != want.target || !strings.Contains(got.Content, want.content) {
			t.Errorf("part %d = %+v, want name=%q target=%q content~%q", i, got, want.name, want.target, want.content)
		}
	}
	if strings.Contains(turn.Parts[4].Content, "very-large-base64") {
		t.Error("image base64 leaked into transcript")
	}
}

func TestTurnReviewPreservesStructuredEditsAndFailures(t *testing.T) {
	a := NewAssembler()
	_, p := a.Feed([]byte(`{"type":"event_msg","payload":{"type":"patch_apply_end","success":true,"changes":{"b.go":{},"a, one.go":{"unified_diff":"@@ -1 +1 @@\n-old\n+new"}}}}`))
	if p == nil || p.Failed || len(p.ToolEdits) != 2 {
		t.Fatalf("live patch = %+v", p)
	}
	if p.ToolEdits[0].Path != "a, one.go" || !strings.Contains(p.ToolEdits[0].Patch, "+new") ||
		p.ToolEdits[1].Path != "b.go" || p.ToolEdits[1].Patch != "" {
		t.Fatalf("patches assigned to wrong files: %+v", p.ToolEdits)
	}
	a.Feed([]byte(`{"type":"event_msg","payload":{"type":"exec_command_end","command":["test"],"exit_code":1}}`))
	a.Feed([]byte(`{"type":"event_msg","payload":{"type":"patch_apply_end","success":false,"stderr":"not applied"}}`))
	turn := a.Flush()
	if turn == nil || len(turn.Parts) != 3 || len(turn.Parts[0].ToolEdits) != 2 || turn.Parts[1].ToolDetail != "Exit 1" || !turn.Parts[1].Failed || !turn.Parts[2].Failed {
		t.Fatalf("persisted tool results = %+v", turn)
	}
}

func TestAssemblerCustomWrapperDeduplicatesCanonicalPatch(t *testing.T) {
	a := NewAssembler()
	a.Feed([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call","call_id":"outer","name":"exec","input":"text(await tools.apply_patch(\"*** Begin Patch\"))"}}`))
	a.Feed([]byte(`{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"outer","output":"done"}}`))
	_, part := a.Feed([]byte(`{"type":"event_msg","payload":{"type":"patch_apply_end","call_id":"patch","success":true,"changes":{"a.go":{"unified_diff":"+x"}}}}`))
	turn := a.Flush()
	if part == nil || turn == nil || len(turn.Parts) != 1 || turn.Parts[0].ToolName != "Edit" {
		t.Fatalf("canonical patch dedup failed: part=%+v turn=%+v", part, turn)
	}
}

// Codex ≥0.137 compresses cold rollouts to .jsonl.zst; the reader must
// transparently decode them to the same turns/meta as the plain file.
func TestReadTurnsZstRollout(t *testing.T) {
	plain, err := os.ReadFile(toolFixture)
	if err != nil {
		t.Fatal(err)
	}
	path := writeZstRollout(t, plain)

	wantTurns, wantTotal, err := ReadTurns(toolFixture, 0)
	if err != nil {
		t.Fatal(err)
	}
	gotTurns, gotTotal, err := ReadTurns(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if gotTotal != wantTotal || len(gotTurns) != len(wantTurns) {
		t.Fatalf("zst turns = %d (total %d), want %d (total %d)", len(gotTurns), gotTotal, len(wantTurns), wantTotal)
	}
	for i := range wantTurns {
		if !reflect.DeepEqual(gotTurns[i], wantTurns[i]) {
			t.Errorf("turn %d differs:\n got %+v\nwant %+v", i, gotTurns[i], wantTurns[i])
		}
	}

	wantMeta, err := ReadSessionMeta(toolFixture)
	if err != nil {
		t.Fatal(err)
	}
	gotMeta, err := ReadSessionMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMeta, wantMeta) {
		t.Errorf("zst meta = %+v, want %+v", gotMeta, wantMeta)
	}
}

// A torn trailing zstd frame (e.g. a live rollout mid-write) must degrade the
// way a torn trailing plain line does: no error, the valid prefix returned.
func TestReadTurnsZstTornTail(t *testing.T) {
	plain, err := os.ReadFile(toolFixture)
	if err != nil {
		t.Fatal(err)
	}
	path := writeZstRollout(t, plain)

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, fi.Size()-7); err != nil {
		t.Fatal(err)
	}

	turns, _, err := ReadTurns(path, 0)
	if err != nil {
		t.Fatalf("torn zst tail: %v", err)
	}
	if len(turns) == 0 {
		t.Fatal("torn zst tail returned no turns, want the decoded prefix")
	}
	if turns[0].Role != "user" || !strings.Contains(turns[0].Content, "how many lines") {
		t.Errorf("prefix turn 0 = %+v, want the user prompt", turns[0])
	}
}

// writeZstRollout zstd-compresses data into a temp file named like a Codex
// compressed rollout and returns its path. It flushes per line the way a
// streaming writer does, so a truncated tail only loses the trailing chunk.
func writeZstRollout(t *testing.T, data []byte) string {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range strings.SplitAfter(string(data), "\n") {
		if _, err := zw.Write([]byte(ln)); err != nil {
			t.Fatal(err)
		}
		if err := zw.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rollout-2026-06-13T15-32-29-019ec19c-f453-7153-a442-3d7239446e01.jsonl.zst")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadTurns_PerTurnUsage pins the per-turn usage contract, mirroring
// jsonl's: a token_count event's last_token_usage maps onto Turn.Usage.
// The wire's input_tokens INCLUDES cached_input_tokens; the mapping
// normalizes to the shared convention (Input = UNCACHED input, cache
// separate), so Input = input_tokens - cached_input_tokens and CacheRead =
// cached_input_tokens. A turn spanning several token_count events carries
// the SUM of their last_token_usage; a turn with no token_count keeps nil.
// Codex has no cache-write accounting, so CacheWrite stays zero.
func TestReadTurns_PerTurnUsage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	data := strings.Join([]string{
		`{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"one"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":10,"total_tokens":110},"last_token_usage":{"input_tokens":100,"cached_input_tokens":50,"output_tokens":10,"total_tokens":110}}}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"two"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":300,"cached_input_tokens":50,"output_tokens":30,"total_tokens":330},"last_token_usage":{"input_tokens":200,"output_tokens":20,"total_tokens":220}}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"again"}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"no usage here"}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t2"}}`,
	}, "\n")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, _, err := ReadTurns(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 4 {
		t.Fatalf("got %d turns, want 4: %+v", len(turns), turns)
	}
	u := turns[1].Usage
	if u == nil {
		t.Fatalf("turns[1].Usage is nil, want summed usage")
	}
	want := core.TokenUsage{Input: 250, Output: 30, CacheRead: 50}
	if *u != want {
		t.Errorf("turns[1].Usage = %+v, want %+v (uncached input summed across the turn's token_count events)", *u, want)
	}
	if turns[3].Usage != nil {
		t.Errorf("turns[3].Usage = %+v, want nil (no token_count in the turn)", turns[3].Usage)
	}
}

func TestReadSessionMetaUsesLatestCodexUsageSnapshot(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rollout.jsonl")
	data := strings.Join([]string{
		`{"type":"turn_context","payload":{"model":"gpt-5.5","effort":"high"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":10,"cached_input_tokens":3,"output_tokens":2,"reasoning_output_tokens":1,"total_tokens":12}}}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":20,"cached_input_tokens":8,"output_tokens":5,"reasoning_output_tokens":2,"total_tokens":25},"last_token_usage":{"total_tokens":14},"model_context_window":100}}}`,
	}, "\n")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := ReadSessionMeta(p)
	if err != nil {
		t.Fatal(err)
	}
	u := meta.Runtime
	if u.ContextTokens != 14 || u.ContextWindow != 100 || u.Model != "gpt-5.5" || u.Effort != "high" {
		t.Fatalf("usage = %+v", u)
	}
}

func TestCommandEnvelopeAndEmptyCompletion(t *testing.T) {
	a := NewAssembler()
	a.Feed([]byte(`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"call","arguments":"{\"cmd\":\"go test\",\"workdir\":\"/repo\"}"}}`))
	_, p := a.Feed([]byte(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call","output":"Chunk ID: abc\nWall time: 1.25 seconds\nProcess exited with code 2\nOutput:\n  fail\nProcess exited with code 0"}}`))
	if p == nil || !p.Failed || p.DurationMs != 1250 || p.ToolDetail != "Exit 2 · In /repo" || !p.ToolFenced || !strings.Contains(p.Content, "\n  fail\nProcess exited with code 0") {
		t.Fatalf("wrong exit: %+v", p)
	}
	_, p = a.Feed([]byte(`{"type":"event_msg","payload":{"type":"exec_command_end","command":["true"],"exit_code":0}}`))
	if p == nil || p.Failed || p.Content != "(no output)" || p.ToolDetail != "Exit 0" {
		t.Fatal(p)
	}
	_, p = a.Feed([]byte(`{"type":"event_msg","payload":{"type":"mcp_tool_call_end","call_id":"e","invocation":{"tool":"read"},"result":{"Err":{"message":"missing"}}}}`))
	if p == nil || !p.Failed || !strings.Contains(p.Content, "missing") {
		t.Fatal(p)
	}
}

func TestImageResultOnceAcrossCodexEvents(t *testing.T) {
	const call = `{"type":"response_item","payload":{"type":"function_call","name":"show_image","namespace":"mcp__srcode","arguments":"{\"file_path\":\"chart.png\"}","call_id":"i1"}}`
	const legacy = `{"type":"event_msg","payload":{"type":"mcp_tool_call_end","call_id":"i1","invocation":{"server":"srcode","tool":"show_image","arguments":{"file_path":"chart.png"}},"result":{"Ok":{"content":[{"type":"text","text":"{\"w\":10}"}]}}}}`
	const output = `{"type":"response_item","payload":{"type":"function_call_output","call_id":"i1","output":"[{\"type\":\"text\",\"text\":\"{\\\"w\\\":10}\"}]"}}`
	for _, lines := range [][]string{{call, legacy, output}, {call, output, legacy}, {legacy, call, output}, {call, output}} {
		for _, server := range []string{"srcode", "usher"} {
			a := NewAssembler()
			emitted := 0
			for _, line := range lines {
				if _, part := a.Feed([]byte(strings.ReplaceAll(line, "srcode", server))); part != nil {
					emitted++
				}
			}
			turn := a.Flush()
			if emitted != 1 || turn == nil || len(turn.Parts) != 1 {
				t.Fatalf("emitted %d parts, turn = %+v", emitted, turn)
			}
			got := turn.Parts[0]
			if got.ToolName != "mcp__"+server+"__show_image" || got.ToolTarget != "chart.png" || !strings.Contains(got.Content, `"w":10`) {
				t.Fatalf("image = %+v", got)
			}
		}
	}
}

func TestMCPCompletionUpdatesRunningCard(t *testing.T) {
	a := NewAssembler()
	_, running := a.Feed([]byte(`{"type":"response_item","payload":{"type":"function_call","name":"lookup","namespace":"mcp__docs","arguments":"{}","call_id":"lookup-1"}}`))
	if running == nil || running.ToolName != "mcp__docs__lookup" || running.Content != "" {
		t.Fatalf("running = %+v", running)
	}
	a.Feed([]byte(`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"mcp_tool_call","id":"lookup-1","server":"docs","tool":"lookup","result":{"content":[{"type":"text","text":"done"}]}}}}`))
	a.Feed([]byte(`{"type":"response_item","payload":{"type":"function_call_output","call_id":"lookup-1","output":"duplicate"}}`))
	if turn := a.Flush(); turn == nil || len(turn.Parts) != 1 || !strings.Contains(turn.Parts[0].Content, "done") || turn.Parts[0].ToolUseID != "lookup-1" {
		t.Fatalf("completed = %+v", turn)
	}
}

func TestSubagentParentFormats(t *testing.T) {
	for _, tc := range []struct{ source, parent, name string }{
		{`"source":{"subagent":"review"},"thread_source":"subagent","forked_from_id":"root"`, "root", "review"},
		{`"source":{"subagent":{"thread_spawn":{"parent_thread_id":"nested","agent_nickname":"Ada"}}},"forked_from_id":"other"`, "nested", "Ada"},
		{`"source":"vscode","forked_from_id":"ordinary"`, "", ""},
		{`"source":"vscode","forked_from_id":"ordinary","parent_thread_id":"ordinary"`, "", ""},
		{`"source":"exec","thread_source":"user","cwd":"/tmp/worktree"`, "", ""},
		{`"source":"vscode","parent_thread_id":"root","cwd":"/tmp/worktree"`, "root", ""},
		{`"source":{"subAgent":{"other":"worker"}},"parent_thread_id":"root","forked_from_id":"root"`, "root", "worker"},
		{`"source":{"subagent":{"thread_spawn":{"parent_thread_id":"root","agent_path":"/root/check"}}}`, "root", "/root/check"},
	} {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		if err := os.WriteFile(path, []byte(`{"type":"session_meta","payload":{"id":"child",`+tc.source+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
		meta, err := ReadSessionMeta(path)
		if err != nil || meta.IsSubagent != (tc.parent != "") || meta.ParentID != tc.parent || meta.AgentName != tc.name {
			t.Errorf("%s: %+v %v", tc.source, meta, err)
		}
	}
}

func TestAutomationMetadata(t *testing.T) {
	const watch = "Carry out one authorized monitoring pass on https://github.com/acme/api-web/pull/42. Check the current head."
	const exec = `"source":"exec","thread_source":"user","originator":"codex_exec"`
	for _, tc := range []struct {
		name, fields, prompt, title string
		automatic                   bool
	}{
		{"monitor", exec, watch, "Monitor acme/api-web#42", true},
		{"marked", exec, "[automation] Daily checks\\nInstructions", "Daily checks", true},
		{"source", `"source":"automation"`, "Run tests", "", true},
		{"thread", `"source":"exec","thread_source":"automation"`, "Run tests", "", true},
		{"manual exec", exec, "Review https://github.com/acme/api-web/pull/42", "", false},
		{"quoted", exec, "Explain: " + watch, "", false},
		{"interactive", `"source":"vscode"`, watch, "", false},
		{"fork", exec + `,"forked_from_id":"parent"`, watch, "", false},
		{"child", `"source":"exec","thread_source":"subagent","parent_thread_id":"parent"`, watch, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rollout.jsonl")
			lines := []string{
				`{"type":"session_meta","payload":{"id":"run","cwd":"/tmp/checkout",` + tc.fields + `}}`,
				`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"` + tc.prompt + `"}]}}}`,
				`{"type":"event_msg","payload":{"type":"user_message","message":"[automation] Not the first message"}}`,
			}
			if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			meta, err := ReadSessionMeta(path)
			if err != nil || meta.IsAutomation != tc.automatic || meta.Title != tc.title || meta.IsSubagent != (tc.name == "child") {
				t.Fatalf("metadata = %+v, err = %v", meta, err)
			}
		})
	}
}

func TestAutomationParent(t *testing.T) {
	for _, tc := range []struct {
		name, fields, prompt, parent, title string
	}{
		{"marker", `"source":"exec","thread_source":"user"`, "[automation parent=main-1] Daily checks", "main-1", "Daily checks"},
		{"native", `"source":"automation","parent_thread_id":"native"`, "Check builds", "native", ""},
		{"metadata wins", `"source":"exec","parent_thread_id":"native"`, "[automation parent=other] Builds", "native", "Builds"},
		{"self", `"source":"exec"`, "[automation parent=run] Tests", "", "Tests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rollout.jsonl")
			raw := `{"type":"session_meta","payload":{"id":"run",` + tc.fields + `}}
{"type":"event_msg","payload":{"type":"user_message","message":"` + tc.prompt + `"}}
`
			if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadSessionMeta(path)
			if err != nil || !got.IsAutomation || got.IsSubagent || got.ParentID != tc.parent || got.Title != tc.title {
				t.Fatalf("got %+v, err %v", got, err)
			}
		})
	}
}
