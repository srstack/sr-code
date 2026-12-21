package discovery

import (
	"path/filepath"
	"strings"
	"testing"
)

// Exercise real discovery readers including the formats whose titles are
// cached separately from the prompt, and the three Claude-shaped logs.
func TestAutomationAcrossSources(t *testing.T) {
	const parent = "session_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const marker = "[automation parent=" + parent + "] Build watch"
	const user = `{"type":"user","cwd":"/tmp/run","message":{"role":"user","content":"PROMPT"}}`
	const injected = `{"type":"user","isMeta":true,"message":{"content":"[automation parent=wrong] Context"}}
{"type":"user","message":{"content":[{"type":"tool_result","content":"[automation parent=wrong]"}]}}
`
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "work/session_run/state.json"), `{"id":"session_run","cwd":"/tmp/run","title":"Native title"}`)
	writeFile(t, filepath.Join(root, "work/sess_run/session.json"), `{"id":"sess_run","workspacePaths":["/tmp/run"],"title":"Native title"}`)
	writeFile(t, filepath.Join(root, "cli/run.json"), `{"cwd":"/tmp/run","title":"Native title"}`)
	writeFile(t, filepath.Join(root, "storages/session_projcache/sessions/run.json"), `{"version":7,"record":{"rows":{"title":{"val":"Native title"}}}}`)
	for _, tc := range []struct {
		source                       Source
		path, header, message, title string
	}{
		{NewClaudeSource(root), "proj/claude.jsonl", injected, user, "Build watch"},
		{NewOpenCode2Source(root), "proj/ses_Run.jsonl", injected, user, "Build watch"},
		{NewAgySource(root), "proj/agy.jsonl", injected, user, "Build watch"},
		{NewCodexSource(root), "rollout-2026-07-13T00-00-00-" + codexUUID + ".jsonl",
			`{"type":"session_meta","payload":{"id":"` + codexUUID + `","source":"exec","thread_source":"user","cwd":"/tmp/run"}}`,
			`{"type":"event_msg","payload":{"type":"user_message","message":"PROMPT"}}`, "Build watch"},
		{NewPiSource(root), "pi.jsonl", `{"type":"session","id":"pi","cwd":"/tmp/run"}`,
			`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"PROMPT"}]}}`, "Build watch"},
		{NewKimiSource(root), "work/session_run/agents/main/wire.jsonl",
			`{"type":"turn.prompt","agentId":"worker","input":"[automation parent=wrong] Relay","time":500}`,
			`{"type":"turn.prompt","agentId":"main","input":"PROMPT","time":1000}`, "Native title"},
		{NewDshSource(filepath.Join(root, "sessions")), "sessions/work/run/session.v3.jsonl",
			dshHeaderLine("run", "/tmp/run") + "\n" + strings.Replace(dshUserMessage("[automation parent=wrong] Plugin"), `"kind":"user"`, `"kind":"plugin"`, 1),
			dshUserMessage("PROMPT"), "Native title"},
		{NewKiroSource(root), "work/sess_run/messages.jsonl", "",
			`{"payload":{"type":"user","content":"PROMPT"}}`, "Native title"},
		{NewKiroLegacySource(root), "cli/run.jsonl", "",
			`{"kind":"Prompt","data":{"content":[{"kind":"text","data":"PROMPT"}]}}`, "Native title"},
	} {
		t.Run(tc.source.Backend(), func(t *testing.T) {
			path := filepath.Join(root, tc.path)
			d, err := NewMulti(nil, tc.source)
			if err != nil {
				t.Fatal(err)
			}
			defer d.watcher.Close()
			msg := func(prompt string) string { return strings.Replace(tc.message, "PROMPT", prompt, 1) + "\n" }
			writeFile(t, path, tc.header+"\n"+msg(marker))
			if !tc.source.IsSessionFile(path) {
				t.Fatal("fixture not recognized")
			}
			id := tc.source.SessionID(path)
			d.upsert(path)
			writeFile(t, path, tc.header+"\n"+msg(marker)+msg("Second message"))
			d.upsert(path)
			got, ok := d.Get(id)
			if !ok || !got.IsAutomation || got.IsSubagent || got.ParentID != parent || got.Title != tc.title || got.Cwd != "/tmp/run" || got.Backend != tc.source.Backend() {
				t.Fatalf("automation after refresh = %+v", got)
			}
			writeFile(t, path, tc.header+"\n"+msg("Manual session")+msg(marker))
			meta, err := tc.source.ReadMeta(path)
			if err != nil || meta.IsAutomation || meta.IsSubagent || meta.ParentID != "" {
				t.Fatalf("later marker reclassified a manual session: %+v, %v", meta, err)
			}
		})
	}
}

func TestNativeOwnershipBeatsAutomationMarker(t *testing.T) {
	root := t.TempDir()
	const marker = "[automation parent=wrong] Watch"
	const user = `{"type":"user","message":{"content":"` + marker + `"}}`
	writeFile(t, filepath.Join(root, "work/session_main/state.json"), `{"id":"session_main","cwd":"/work"}`)
	writeFile(t, filepath.Join(root, "work/sess_main/session.json"), `{"id":"sess_main","workspacePaths":["/work"]}`)
	writeFile(t, filepath.Join(root, "cli/worker.json"), `{"cwd":"/work","parent_session_id":"main"}`)
	for _, tc := range []struct {
		source                Source
		path, content, parent string
	}{
		{NewClaudeSource(root), "work/main/subagents/agent-test.jsonl", user, "main"},
		{NewOpenCode2Source(root), "work/ses_Child.jsonl", user + "\n" + `{"type":"system","subtype":"sync-meta","sourceUpdated":100,"agent":"explore","parentID":"ses_Main"}`, "ses_Main"},
		{NewKimiSource(root), "work/session_main/agents/worker/wire.jsonl", `{"type":"turn.prompt","agentId":"worker","input":"` + marker + `","time":1000}`, "session_main"},
		{NewKiroSource(root), "work/sess_main/sub-executions/worker.jsonl", `{"payload":{"type":"user","content":"` + marker + `"}}`, "sess_main"},
		{NewKiroLegacySource(root), "cli/worker.jsonl", `{"kind":"Prompt","data":{"content":[{"kind":"text","data":"` + marker + `"}]}}`, "main"},
		{NewDshSource(root), "work/worker/session.v3.jsonl", `{"type":"session","origin":"subagent","parentSession":"main"}` + "\n" + dshUserMessage(marker), "main"},
	} {
		t.Run(tc.source.Backend(), func(t *testing.T) {
			path := filepath.Join(root, tc.path)
			writeFile(t, path, tc.content)
			meta, err := tc.source.ReadMeta(path)
			if err != nil || !meta.IsSubagent || meta.IsAutomation || meta.ParentID != tc.parent {
				t.Fatalf("native child = %+v, %v", meta, err)
			}
		})
	}
	path := filepath.Join(root, "pi.jsonl")
	writeFile(t, path, `{"type":"session","id":"pi","parentSession":"missing-parent.jsonl"}
{"type":"message","message":{"role":"user","content":"`+marker+`"}}`)
	if meta, err := NewPiSource(root).ReadMeta(path); err != nil || meta.IsSubagent || meta.IsAutomation {
		t.Fatalf("independent Pi fork = %+v, %v", meta, err)
	}
}
