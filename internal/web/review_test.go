package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/discovery"
	"github.com/nexustar/usher/internal/router"
	"github.com/nexustar/usher/internal/sessionmeta"
	"github.com/nexustar/usher/internal/transcript"
)

func TestReviewMessages(t *testing.T) {
	turns := []core.Turn{
		{Role: "system", Content: "secret"},
		{Role: "user", Content: "[file: /secret/x.png] 旧提问"},
		{Role: "assistant", Parts: []core.TurnPart{
			{Type: "thinking", Content: "secret"}, {Type: "tool", Content: "secret"},
			{Type: "text", Content: strings.Repeat("字", 6000) + "Search中文"},
		}},
	}
	for range 86 {
		turns = append(turns, core.Turn{Role: "user", Content: "next"})
	}
	run := func(term string, offset int) reviewPage {
		return reviewTranscript(turns, "", reviewQuery{"messages", term, offset}, nil)
	}
	page := run("", 60)
	if page.Count != 88 || len(page.Items) != 28 || page.Items[27].Turn != 2 || page.Items[27].Text != "Attachment · x.png 旧提问" || run("secret", 0).Count != 0 {
		t.Fatal(page.Count, len(page.Items))
	}
	if run("旧", 0).Count != 1 || len(run("", 0).Items) != 30 {
		t.Fatal("expected full transcript and bounded pages")
	}
	hit := run("search中", 0).Items[0]
	if !hit.Clipped || hit.Kind != "assistant" || hit.Title != "Reply" || !strings.Contains(hit.Excerpt, "Search中文") || !utf8.ValidString(hit.Text+hit.Excerpt) {
		t.Fatal(hit.Excerpt)
	}
}

func TestReviewRecordedOperations(t *testing.T) {
	tool := core.TurnPart{Type: "tool", ToolName: "update_plan"}
	tool.RecordToolInput([]byte(`{"plan":[{"step":"read","status":"completed"},{"step":"edit","status":"in_progress"}]}`))
	turns := []core.Turn{{Role: "assistant", Parts: []core.TurnPart{
		tool,
		{Type: "tool", ToolName: "Edit", ToolEdits: []core.ToolEdit{{Path: "foo", Patch: "+old"}}},
		{Type: "tool", ToolName: "Edit", ToolEdits: []core.ToolEdit{{Path: "/work/foo", Patch: "+new"}}},
		{Type: "tool", ToolName: "Shell", ToolCommand: "go test", Failed: true, Content: strings.Repeat("x", 15000) + "failed here", ToolEdits: []core.ToolEdit{{Path: "bad"}}},
	}}}
	run := func(scope string, live []core.PlanStep) reviewPage {
		return reviewTranscript(turns, "/work", reviewQuery{Scope: scope}, live)
	}
	files := run("files", nil)
	if files.Count != 1 || files.Items[0].Title != "foo" || !strings.Contains(files.Items[0].Excerpt, "2 recorded edits") || !strings.Contains(files.Items[0].Text, "+new\n\n#1 · Edit\n+old") {
		t.Fatal(files)
	}
	failures := run("failures", nil)
	if failures.Count != 1 || !strings.Contains(failures.Items[0].Title, "go test") || !strings.HasSuffix(failures.Items[0].Text, "failed here") {
		t.Fatal(failures.Count)
	}
	plan := run("plan", nil)
	if plan.Live || plan.Completed != 1 || plan.Count != 2 || plan.Items[1].Kind != "active" {
		t.Fatal(plan)
	}
	live := run("plan", []core.PlanStep{{Title: "last", Status: "inProgress"}})
	if !live.Live || live.Count != 1 || live.Items[0].Kind != "active" || run("plan", []core.PlanStep{}).Count != 0 {
		t.Fatal(live)
	}
}

func TestReviewRoute(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "slug"), 0700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","cwd":"/tmp","message":{"role":"user","content":"seed"},"timestamp":"2026-09-01T09:00:00Z"}
{"type":"assistant","uuid":"point","message":{"role":"assistant","content":[{"type":"text","text":"yes"}]},"timestamp":"2026-09-01T09:00:02Z"}
`
	if err := os.WriteFile(filepath.Join(dir, "slug", "session.jsonl"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := discovery.NewMulti(nil, discovery.NewClaudeSource(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	backends := map[string]backend.Backend{"claude": {Transcript: transcript.Claude{}, Forker: transcript.ClaudeForker{}}}
	s := &Server{router: router.New(d, backends, "claude", broker.New(), nil, sessionmeta.New(filepath.Join(dir, "meta.json"), 0), nil)}
	check := func(body string, want int) reviewPage {
		t.Helper()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.SetPathValue("id", "session")
		w := httptest.NewRecorder()
		s.handleReview(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
		var page reviewPage
		if want == 200 && (w.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(w.Body.Bytes(), &page) != nil) {
			t.Fatal(w.Body)
		}
		return page
	}
	check(`{"scope":"invalid"}`, 400)
	check(`{"scope":"plan","offset":-1}`, 400)
	sess, ok := s.router.GetSession("session")
	if !ok {
		t.Fatal("missing session")
	}
	for state, want := range map[core.Status]bool{core.StatusLive: true, core.StatusIdle: true, core.StatusRunning: false, core.StatusAwaitingPermission: false} {
		sess.Status = state
		if s.router.CanFork(sess) != want {
			t.Fatal(state)
		}
	}
	p := check(`{"scope":"messages"}`, 200)
	if p.Count != 2 || p.Items[0].Fork != "point" || p.Items[1].Fork != "" {
		t.Fatal(p)
	}
}
