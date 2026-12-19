package kimi_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/discovery"
	"github.com/nexustar/usher/internal/kimi"
)

func TestNativeWire(t *testing.T) {
	const log = `{"type":"profile.bind","modelAlias":"demo/fast","thinkingEffort":"high","systemPrompt":"internal"}
{"type":"config.update","thinkingEffort":"max"}
{"type":"turn.prompt","time":1100,"promptId":"q1","origin":{"kind":"user"},"input":[{"type":"text","text":"first"}]}
{"type":"context.append_message","time":1101,"message":{"role":"user","content":[{"type":"text","text":"first"}]}}
{"type":"context.append_message","time":1102,"message":{"role":"user","origin":{"kind":"injection"},"content":[{"type":"text","text":"injected context"}]}}
{"type":"context.append_loop_event","time":1200,"event":{"type":"content.part","part":{"type":"think","think":"plan"},"durationMs":75,"startedAt":1125}}
{"type":"context.append_loop_event","time":1201,"event":{"type":"content.part","part":{"type":"text","text":"checking"}}}
{"type":"context.append_loop_event","time":1300,"event":{"type":"tool.call","toolCallId":"a","name":"Bash","args":{"command":"pwd"}}}
{"type":"context.append_loop_event","time":1310,"event":{"type":"tool.call","toolCallId":"b","name":"Read","args":{"path":"README.md"}}}
{"type":"context.append_loop_event","time":1350,"event":{"type":"tool.result","toolCallId":"b","result":{"output":[{"type":"text","text":"missing"}],"isError":true}}}
{"type":"context.append_loop_event","time":1500,"event":{"type":"tool.result","toolCallId":"a","result":{"output":"/work"}}}
{"type":"usage.record","usage":{"inputOther":12,"inputCacheRead":4,"output":6}}
{"type":"usage.record","usage":{"inputOther":8,"output":2}}
{"type":"context.append_loop_event","time":1560,"event":{"type":"content.part","part":{"type":"text","text":"done"}}}
{"type":"turn.ended","time":1565,"reason":"completed"}
{"type":"prompt.completed","time":1570,"reason":"completed"}
{"type":"config.update","modelAlias":"demo/plain","thinkingEffort":"off"}
{"type":"turn.prompt","time":1600,"origin":{"kind":"user"},"input":"second"}
{"type":"turn.ended","time":1610,"reason":"failed","error":{"message":"unavailable"}}
{"type":"prompt.completed","time":1611,"reason":"failed"}
{"type":"turn.prompt","time":`
	root := t.TempDir()
	dir := filepath.Join(root, "wd_project_hash", "session_example")
	path := filepath.Join(dir, "agents", "main", "wire.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(path, log)
	state := filepath.Join(dir, "state.json")
	put(state, `{"id":"session_example","cwd":"/work","title":"Test","createdAt":1000}`)
	src := discovery.NewKimiSource(root)
	if src.SessionID(path) != "session_example" || src.SessionID(filepath.Join(dir, "agents", "helper", "wire.jsonl")) != "session_example::helper" || src.IsSessionFile(state) {
		t.Fatal("agent transcripts must have distinct IDs")
	}
	meta, err := src.ReadMeta(path)
	if err != nil || meta.Cwd != "/work" || meta.Prompt != "first" || meta.LastInputAt.UnixMilli() != 1600 || meta.Runtime.Model != "demo/plain" || meta.Runtime.Effort != "off" || meta.Runtime.ContextTokens != 10 {
		t.Fatalf("meta %+v, err %v", meta, err)
	}
	tailMeta, err := src.ReadMetaTail(path)
	if err != nil || tailMeta.Runtime != meta.Runtime {
		t.Fatalf("tail meta=%+v, err=%v", tailMeta, err)
	}
	tr := kimi.Transcript{}
	turns, count, err := tr.ReadTurns(path, 0)
	if err != nil || count != 4 || len(turns) != 4 || turns[0].Content != "first" || turns[2].Content != "second" {
		t.Fatalf("turns=%+v count=%d err=%v", turns, count, err)
	}
	a := turns[1]
	if a.Model != "demo/fast" || a.Usage == nil || a.Usage.Input != 20 || a.Usage.Output != 8 || a.Usage.CacheRead != 4 || !a.EndTime.Equal(time.UnixMilli(1570)) || len(a.Parts) != 5 {
		t.Fatalf("assistant=%+v", a)
	}
	p := a.Parts
	if p[0].Type != "thinking" || p[0].DurationMs != 75 || p[1].Content != "checking" || p[2].ToolTarget != "pwd" || p[2].Content != "/work" || p[2].DurationMs != 200 || p[2].Failed || !p[3].Failed || p[3].Content != "missing" || p[4].Content != "done" {
		t.Fatalf("parts=%+v", p)
	}
	tail, n, err := tr.ReadTurns(path, 1)
	if err != nil || n != 4 || len(tail) != 1 || tail[0].Parts[0].Content != "unavailable" {
		t.Fatalf("tail=%+v n=%d err=%v", tail, n, err)
	}
	aborted := []byte(`{"type":"prompt.completed","reason":"cancelled"}`)
	if !tr.IsTurnComplete(aborted) || !tr.IsTurnAborted(aborted) {
		t.Fatal("missed cancelled prompt")
	}
	put(state, `{"id":"session_example","cwd":"/work","archived":true}`)
	if _, err := src.ReadMeta(path); !errors.Is(err, discovery.ErrSkipSession) {
		t.Fatalf("archive: %v", err)
	}
}

func TestEditShowsRecordedReplacement(t *testing.T) {
	a := (kimi.Transcript{}).NewAssembler()
	a.FeedLine([]byte(`{"type":"context.append_loop_event","time":1000,"event":{"type":"tool.call","toolCallId":"call","name":"Edit","args":{"path":"executor/README.md","old_string":"old","new_string":"new"}}}`))
	_, p := a.FeedLine([]byte(`{"type":"context.append_loop_event","time":1200,"event":{"type":"tool.result","toolCallId":"call","result":{"output":"Replaced 1 occurrence"}}}`))
	if p == nil || len(p.ToolEdits) != 1 || p.ToolEdits[0].Patch != "@@ Replacement @@\n-old\n+new" || p.Content != "Replaced 1 occurrence" || p.DurationMs != 200 {
		t.Fatalf("missing change: %+v", p)
	}
}

func TestBackgroundTaskExitAfterLaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wire.jsonl")
	log := `{"type":"context.append_loop_event","time":1000,"event":{"type":"tool.call","toolCallId":"a","name":"Bash","args":{"command":"go test","cwd":"/repo"}}}
{"type":"task.started","info":{"parentToolCallId":"a","status":"running"}}
{"type":"context.append_loop_event","time":2000,"event":{"type":"tool.result","toolCallId":"a","result":{"output":"started","durationMs":12}}}
{"type":"prompt.completed"}
{"type":"task.terminated","info":{"parentToolCallId":"a","status":"failed","exitCode":2}}
`
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	turns, _, err := (kimi.Transcript{}).ReadTurns(path, 0)
	if err != nil || len(turns) != 1 || len(turns[0].Parts) != 1 {
		t.Fatal(turns, err)
	}
	p := turns[0].Parts[0]
	if !p.Failed || p.DurationMs != 12 || p.Content != "started" || p.ToolDetail != "Background task · failed · Exit 2 · In /repo" {
		t.Fatal(p)
	}
}

func TestChildWireIsolated(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "wd_test", "session_test")
	path := filepath.Join(dir, "agents", "helper", "wire.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"id":"session_test","cwd":"/work","title":"parent"}`), 0600); err != nil {
		t.Fatal(err)
	}
	log := `{"type":"turn.prompt","agentId":"helper","input":"child task","time":1000}
{"type":"context.append_loop_event","agentId":"main","event":{"type":"content.part","part":{"type":"text","text":"parent output"}}}
{"type":"context.append_loop_event","agentId":"helper","event":{"type":"content.part","part":{"type":"text","text":"child output"}}}`
	if err := os.WriteFile(path, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	src := discovery.NewKimiSource(root)
	meta, err := src.ReadMeta(path)
	if err != nil || !meta.IsSubagent || meta.ParentID != "session_test" || meta.ID != "session_test::helper" || meta.Title != "child task" {
		t.Fatalf("child meta %+v %v", meta, err)
	}
	turns, n, err := (kimi.Transcript{}).ReadTurns(path, 0)
	if err != nil || n != 2 || len(turns[1].Parts) != 1 || turns[1].Parts[0].Content != "child output" {
		t.Fatalf("child turns %+v %v", turns, err)
	}
}
