package discovery

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/nexustar/usher/internal/core"
)

// writeZstFile zstd-compresses content into path, mirroring how Codex ≥0.137
// stores cold rollouts (.jsonl.zst).
func writeZstFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestDiscovery(t *testing.T, root string) *Discovery {
	t.Helper()
	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewClaudeSource(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })
	return d
}

func writeJSONL(t *testing.T, path, sessionID, cwd, prompt string) {
	t.Helper()
	writeJSONLAt(t, path, sessionID, cwd, prompt, "2026-04-26T10:00:00.000Z")
}

func writeJSONLAt(t *testing.T, path, sessionID, cwd, prompt, ts string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"` + sessionID + `","cwd":"` + cwd +
		`","timestamp":"` + ts + `","message":{"role":"user","content":"` +
		prompt + `"},"uuid":"u1"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscovery_ScanFindsExisting(t *testing.T) {
	tmp := t.TempDir()
	writeJSONL(t, filepath.Join(tmp, "-tmp-a", "abc1234.jsonl"), "abc1234", "/tmp/a", "hello A")
	writeJSONL(t, filepath.Join(tmp, "-tmp-b", "def5678.jsonl"), "def5678", "/tmp/b", "hello B")

	d := newTestDiscovery(t, tmp)
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}
	got := d.List()
	if len(got) != 2 {
		t.Fatalf("got %d sessions, want 2", len(got))
	}

	byID := map[string]bool{}
	for _, s := range got {
		byID[s.ID] = true
	}
	for _, want := range []string{"abc1234", "def5678"} {
		if !byID[want] {
			t.Errorf("missing session %q", want)
		}
	}
}

func TestDiscovery_GetAndPath(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "-tmp-x", "abc.jsonl")
	writeJSONL(t, path, "abc", "/tmp/x", "hi")

	d := newTestDiscovery(t, tmp)
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}

	sess, ok := d.Get("abc")
	if !ok {
		t.Fatal("session abc not found")
	}
	if sess.Cwd != "/tmp/x" {
		t.Errorf("Cwd = %q", sess.Cwd)
	}

	gotPath, ok := d.Path("abc")
	if !ok || gotPath != path {
		t.Errorf("Path: got %q ok=%v, want %q", gotPath, ok, path)
	}

	if _, ok := d.Get("missing"); ok {
		t.Error("Get returned ok for unknown id")
	}
}

// TestDiscovery_LateAITitle covers ai-title surfacing on a live session.
// Claude writes the ai-title some turns AFTER the first user prompt, so upsert
// must keep re-reading while Title is empty and pick it up on a later Write —
// without waiting for a full re-scan.
func TestDiscovery_LateAITitle(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "-tmp-x", "late.jsonl")
	writeJSONL(t, path, "late", "/tmp/x", "first prompt")

	d := newTestDiscovery(t, tmp)
	d.Upsert(path) // first ingest: only the prompt is on disk

	sess, ok := d.Get("late")
	if !ok {
		t.Fatal("session late not found")
	}
	if sess.Title != "first prompt" {
		t.Fatalf("after first ingest Title = %q, want prompt fallback", sess.Title)
	}

	// ai-title lands later, as it does in a real session.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"type":"ai-title","sessionId":"late","aiTitle":"Real AI Title","timestamp":"2026-04-26T10:05:00.000Z"}` + "\n")
	f.Close()

	d.Upsert(path) // a normal fsnotify Write after the ai-title line

	sess, _ = d.Get("late")
	if sess.Title != "Real AI Title" {
		t.Errorf("ai-title not surfaced on later Write: Title = %q, want %q", sess.Title, "Real AI Title")
	}
}

// TestDiscovery_ConcurrentUpsert exercises upsert/List/Get from several
// goroutines at once. Run under -race it guards the map accesses in upsert
// against the watch goroutine racing a synchronous Upsert (e.g. ForkSession).
func TestDiscovery_ConcurrentUpsert(t *testing.T) {
	tmp := t.TempDir()
	d := newTestDiscovery(t, tmp)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		id := "s" + strconv.Itoa(i)
		path := filepath.Join(tmp, "-p", id+".jsonl")
		writeJSONL(t, path, id, "/tmp/p", "hi")
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				d.Upsert(path)
				d.List()
				d.Get(id)
			}
		}()
	}
	wg.Wait()
}

func TestDiscovery_Remove(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "-tmp-x", "abc.jsonl")
	writeJSONL(t, path, "abc", "/tmp/x", "hi")

	d := newTestDiscovery(t, tmp)
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Get("abc"); !ok {
		t.Fatal("precondition: abc should be known")
	}

	d.Remove("abc")
	if _, ok := d.Get("abc"); ok {
		t.Error("Get returned ok after Remove")
	}
	if _, ok := d.Path("abc"); ok {
		t.Error("Path returned ok after Remove")
	}
	d.Remove("abc") // idempotent / unknown id is a no-op
}

func TestDiscovery_MarkInputOrdersList(t *testing.T) {
	tmp := t.TempDir()
	// The new input follows the last file event in both fixtures.
	writeJSONL(t, filepath.Join(tmp, "-tmp-a", "aaa.jsonl"), "aaa", "/tmp/a", "hi a")
	writeJSONL(t, filepath.Join(tmp, "-tmp-b", "bbb.jsonl"), "bbb", "/tmp/b", "hi b")

	d := newTestDiscovery(t, tmp)
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Add(time.Minute)
	d.MarkInput("bbb", now)
	if got := d.List(); got[0].ID != "bbb" {
		t.Errorf("List()[0] = %q, want bbb (most recent input first)", got[0].ID)
	}

	// Monotonic: an earlier stamp must not move the clock backwards.
	d.MarkInput("bbb", now.Add(-time.Hour))
	if s, _ := d.Get("bbb"); !s.LastInputAt.Equal(now) {
		t.Errorf("LastInputAt regressed to %v", s.LastInputAt)
	}

	// Unknown id and zero time are no-ops, not panics.
	d.MarkInput("nope", time.Now())
	d.MarkInput("bbb", time.Time{})
}

func TestDiscovery_WatchPicksUpNewFile(t *testing.T) {
	tmp := t.TempDir()
	d := newTestDiscovery(t, tmp)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}

	// Create a project subdir; fsnotify should observe it and add a watch.
	proj := filepath.Join(tmp, "-tmp-watch")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	// Give the goroutine a beat to add the new subdir to its watch set.
	time.Sleep(150 * time.Millisecond)

	writeJSONL(t, filepath.Join(proj, "watched.jsonl"), "watched", "/tmp/watch", "ping")

	// Poll up to 2s for the new file to be discovered.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := d.Get("watched"); ok {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("watched session not discovered; current list=%v", d.List())
}

func TestDiscovery_SkipsNestedJSONL(t *testing.T) {
	tmp := t.TempDir()
	// Real session.
	writeJSONL(t, filepath.Join(tmp, "-p", "real.jsonl"), "real", "/tmp/p", "hi")
	// Subagent transcript Claude Code writes alongside.
	writeJSONL(t, filepath.Join(tmp, "-p", "real", "subagents", "agent-deadbeef.jsonl"),
		"real", "/tmp/p", "subagent work")
	// Future-proof: a hypothetical jsonl in some other nested subdir.
	writeJSONL(t, filepath.Join(tmp, "-p", "real", "tool-results", "boia1ypmh.jsonl"),
		"real", "/tmp/p", "tool result")

	d := newTestDiscovery(t, tmp)
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}
	got := d.List()
	if len(got) != 1 {
		t.Fatalf("expected only the real session; got %d: %v", len(got), got)
	}
	if got[0].ID != "real" {
		t.Errorf("got id %q, want %q", got[0].ID, "real")
	}
	all := d.ListAll()
	if len(all) != 2 {
		t.Fatalf("ListAll = %d sessions, want root + subagent: %v", len(all), all)
	}
	var sub core.Session
	for _, s := range all {
		if s.IsSubagent {
			sub = s
		}
	}
	if sub.ID != "real::agent-deadbeef" || sub.ParentID != "real" || sub.AgentName != "agent-deadbeef" {
		t.Fatalf("subagent metadata = %+v", sub)
	}
}

func TestDiscovery_RereadsMetaWhenInitiallyEmpty(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "-tmp-late", "late.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// The jsonl is created empty first (claude makes the file before writing
	// the turn) — the initial read can't find cwd/title.
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d := newTestDiscovery(t, tmp)
	d.upsert(path)
	if s, _ := d.Get("late"); s.Cwd != "" || s.Title != "" {
		t.Fatalf("expected empty meta on first read; got cwd=%q title=%q", s.Cwd, s.Title)
	}

	// claude writes the turn; a Write event re-upserts. cwd/title must now fill
	// in without waiting for a restart.
	writeJSONL(t, path, "late", "/tmp/late", "hello late")
	d.upsert(path)

	s, ok := d.Get("late")
	if !ok {
		t.Fatal("session late missing")
	}
	if s.Cwd != "/tmp/late" {
		t.Errorf("Cwd = %q, want /tmp/late after re-read", s.Cwd)
	}
	if s.Title == "" {
		t.Error("Title still empty after re-read; want first-prompt fallback")
	}
}

func TestCodexWorktreeOwnership(t *testing.T) {
	root := t.TempDir()
	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewCodexSource(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })
	const parent = "019f5723-e850-7c71-b2e5-7735abe145fa"
	const worker = "019f5723-e850-7c71-b2e5-7735abe145fb"
	const exec = "019f5723-e850-7c71-b2e5-7735abe145fc"
	add := func(id, cwd, fields string) {
		t.Helper()
		path := filepath.Join(root, "rollout-2026-07-13T00-00-00-"+id+".jsonl")
		header := `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + cwd + `",` + fields + `}}`
		if err := os.WriteFile(path, []byte(header+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		d.upsert(path)
	}
	add(worker, "/tmp/checkout", `"source":{"subagent":{"thread_spawn":{"parent_thread_id":"`+parent+`","depth":1}}}`)
	add(exec, "/tmp/checkout", `"source":"exec","thread_source":"user","originator":"codex_exec"`)
	add(parent, "/repo", `"source":"vscode"`)
	if got, ok := d.Get(worker); !ok || !got.IsSubagent || got.ParentID != parent || got.Cwd != "/tmp/checkout" {
		t.Fatalf("cross-worktree child = %+v", got)
	}
	if got, ok := d.Get(exec); !ok || got.IsSubagent || got.ParentID != "" || got.Cwd != "/tmp/checkout" {
		t.Fatalf("independent execution = %+v", got)
	}
	if len(d.List()) != 2 || len(d.ListAll()) != 3 {
		t.Fatalf("roots = %+v, all = %+v", d.List(), d.ListAll())
	}
}

func TestDiscovery_RereadsLateCodexSubagentMeta(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "2026", "07", "13", "rollout-2026-07-13T00-00-00-019f5723-e850-7c71-b2e5-7735abe145fb.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewCodexSource(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })
	d.upsert(path)
	id := "019f5723-e850-7c71-b2e5-7735abe145fb"
	if got, ok := d.Get(id); !ok || got.IsSubagent {
		t.Fatalf("initial empty session = %+v, found=%v", got, ok)
	}
	raw := `{"timestamp":"2026-07-13T00:00:00Z","type":"session_meta","payload":{"id":"019f5723-e850-7c71-b2e5-7735abe145fb","cwd":"/tmp/project","thread_source":"subagent","parent_thread_id":"parent-1","agent_nickname":"Archimedes"}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	d.upsert(path)
	got, ok := d.Get(id)
	if !ok || !got.IsSubagent || got.ParentID != "parent-1" || got.AgentName != "Archimedes" || got.Title != "Archimedes" {
		t.Fatalf("late subagent metadata not applied: %+v, found=%v", got, ok)
	}
}

// TestDiscovery_WatchPicksUpNestedMkdirAll covers the case where a backend
// creates deeply nested directories in one shot (MkdirAll) and writes a session
// file before fsnotify has delivered the intermediate directory Create events.
// This is the exact scenario for Codex on the first day of a new month:
// the watcher knows about <root>/2026/ but 07/01/ doesn't exist yet, and
// MkdirAll + WriteFile can land before the 07/ Create event is processed.
func TestDiscovery_WatchPicksUpNestedMkdirAll(t *testing.T) {
	tmp := t.TempDir()
	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewCodexSource(tmp))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}

	// Simulate Codex creating a brand-new month directory and writing a session
	// in one shot, as MkdirAll + WriteFile would.
	roll := filepath.Join(tmp, "2026", "07", "01",
		"rollout-2026-07-01T00-00-00-"+codexUUID+".jsonl")
	writeFile(t, roll, codexRollout)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := d.Get(codexUUID); ok {
			return // success
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("codex session in new month dir not discovered; list=%v", d.List())
}

// TestDiscovery_CodexZstAndArchived covers Codex ≥0.137's cold-storage
// layout: rollouts are zstd-compressed in place (.jsonl.zst) and eventually
// moved to a sibling archived_sessions root (registered as a second
// CodexSource). Discovery must list .zst rollouts and archived sessions, and
// a rollout present in both plain and compressed forms must appear once,
// bound to the plain .jsonl (the live/materialized file).
func TestDiscovery_CodexZstAndArchived(t *testing.T) {
	live := t.TempDir()
	archived := t.TempDir()

	const (
		uuidBoth    = "11111111-2222-3333-4444-555555555555"
		uuidZstOnly = "66666666-7777-4888-8999-000000000000"
		uuidArchive = "aaaaaaaa-1111-4222-8333-bbbbbbbbbbbb"
	)
	rolloutFor := func(id string) string {
		return `{"timestamp":"2026-06-14T00:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/tmp/proj","timestamp":"2026-06-14T00:00:00Z"}}` + "\n"
	}

	// Both forms of the same rollout id: dedupe to the plain .jsonl.
	bothPlain := filepath.Join(live, "2026", "06", "14",
		"rollout-2026-06-14T00-00-00-"+uuidBoth+".jsonl")
	writeFile(t, bothPlain, rolloutFor(uuidBoth))
	writeZstFile(t, bothPlain+".zst", rolloutFor(uuidBoth))
	// Compressed-only rollout.
	writeZstFile(t, filepath.Join(live, "2026", "06", "15",
		"rollout-2026-06-15T00-00-00-"+uuidZstOnly+".jsonl.zst"), rolloutFor(uuidZstOnly))
	// One rollout under the archived root.
	writeFile(t, filepath.Join(archived, "2026", "05", "01",
		"rollout-2026-05-01T00-00-00-"+uuidArchive+".jsonl"), rolloutFor(uuidArchive))

	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)),
		NewCodexSource(live), NewCodexSource(archived))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}

	got := d.List()
	if len(got) != 3 {
		t.Fatalf("got %d sessions, want 3 (both-forms deduped); %+v", len(got), got)
	}
	byID := map[string]bool{}
	for _, s := range got {
		byID[s.ID] = true
	}
	for _, want := range []string{uuidBoth, uuidZstOnly, uuidArchive} {
		if !byID[want] {
			t.Errorf("missing session %q", want)
		}
	}
	if p, ok := d.Path(uuidBoth); !ok || p != bothPlain {
		t.Errorf("Path(%q) = %q ok=%v, want plain .jsonl %q", uuidBoth, p, ok, bothPlain)
	}
}

// TestDiscovery_RemoveRebindsToZstTwin covers Codex ≥0.137's in-place
// compression event sequence: the plain rollout is live, Codex writes
// X.jsonl.zst (skipped while its plain sibling exists) and then deletes
// X.jsonl. No further event fires for the surviving .zst, so remove must
// rebind the session to the compressed twin instead of unlisting it.
func TestDiscovery_RemoveRebindsToZstTwin(t *testing.T) {
	root := t.TempDir()
	id := codexUUID
	plain := filepath.Join(root, "2026", "06", "14",
		"rollout-2026-06-14T00-00-00-"+id+".jsonl")

	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewCodexSource(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })

	// 1. Plain rollout created (live session).
	writeFile(t, plain, codexRollout)
	d.upsert(plain)
	if got, ok := d.Path(id); !ok || got != plain {
		t.Fatalf("after plain create: path = %q ok=%v, want %q", got, ok, plain)
	}

	// 2. Codex compresses in place: X.jsonl.zst appears, but is skipped while
	// its plain sibling exists.
	writeZstFile(t, plain+".zst", codexRollout)
	d.upsert(plain + ".zst")
	if got, _ := d.Path(id); got != plain {
		t.Fatalf("after zst create: path = %q, want still %q", got, plain)
	}

	// 3. Codex deletes the plain file. The session must stay listed, rebound
	// to the surviving .zst.
	if err := os.Remove(plain); err != nil {
		t.Fatal(err)
	}
	d.remove(plain)

	if _, ok := d.Get(id); !ok {
		t.Fatalf("session %q unlisted after plain rollout removed", id)
	}
	if got, ok := d.Path(id); !ok || got != plain+".zst" {
		t.Errorf("path = %q ok=%v, want rebound to %q", got, ok, plain+".zst")
	}
}

func TestDiscovery_ListSorted(t *testing.T) {
	tmp := t.TempDir()
	older := filepath.Join(tmp, "-p", "older.jsonl")
	newer := filepath.Join(tmp, "-p", "newer.jsonl")
	writeJSONLAt(t, older, "older", "/tmp/p", "old", "2026-04-26T09:00:00.000Z")
	writeJSONLAt(t, newer, "newer", "/tmp/p", "new", "2026-04-26T11:00:00.000Z")
	for _, path := range []string{older, newer} {
		if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}

	d := newTestDiscovery(t, tmp)
	if err := d.scan(); err != nil {
		t.Fatal(err)
	}
	got := d.List()
	if len(got) != 2 || got[0].ID != "newer" {
		t.Fatalf("expected newer first; got %v", got)
	}
}

func TestActivityAcrossAgents(t *testing.T) {
	d := newTestDiscovery(t, t.TempDir())
	d.sessions = map[string]core.Session{
		"a": {ID: "a", Backend: "codex", LastInputAt: time.Unix(3, 0)},
		"b": {ID: "b", Backend: "dsh", LastEventAt: time.Unix(5, 0)},
		"c": {ID: "c", Backend: "kimi", LastInputAt: time.Unix(1, 0), LastEventAt: time.Unix(4, 0)},
	}
	got := d.List()
	if got[0].ID != "b" || got[1].ID != "c" || got[2].ID != "a" {
		t.Fatalf("unexpected order: %+v", got)
	}
}

func TestCodexAutomationLatePrompt(t *testing.T) {
	root := t.TempDir()
	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewCodexSource(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })
	const id = "019f5723-e850-7c71-b2e5-7735abe145fc"
	path := filepath.Join(root, "rollout-2026-07-13T00-00-00-"+id+".jsonl")
	header := `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"/tmp/watch","source":"exec","thread_source":"user"}}` + "\n"
	prompt := `{"type":"event_msg","payload":{"type":"user_message","message":"[automation] Check builds"}}` + "\n"
	for _, body := range []string{header, header + prompt} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		d.upsert(path)
		got, ok := d.Get(id)
		if !ok || got.IsAutomation != (body != header) || got.IsSubagent || got.ParentID != "" || (got.IsAutomation && got.Title != "Check builds") {
			t.Fatalf("session = %+v, ok = %v", got, ok)
		}
	}
}

func TestCodexLegacyAutomationOwner(t *testing.T) {
	root := t.TempDir()
	d, err := NewMulti(slog.New(slog.NewTextHandler(io.Discard, nil)), NewCodexSource(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.watcher.Close() })
	const job = "019f5723-e850-7c71-b2e5-7735abe145fb"
	const main = "019f5723-e850-7c71-b2e5-7735abe145fc"
	const other = "019f5723-e850-7c71-b2e5-7735abe145fd"
	const prompt = "Carry out one authorized monitoring pass on https://github.com/acme/repo/pull/42. Read the head."
	write := func(id, source, body string) string {
		t.Helper()
		path := filepath.Join(root, "rollout-2026-07-13T00-00-00-"+id+".jsonl")
		raw := `{"type":"session_meta","payload":{"id":"` + id + `","source":"` + source + `","cwd":"/tmp/` + id + `"}}` + "\n" + body + "\n"
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		d.upsert(path)
		return path
	}
	setup := func(target string) string {
		cmd := "cat > prompt <<'EOF'\n" + prompt + "\nEOF\ncat >run.sh <<'EOF'\ncodex exec -C /tmp/work -\ncodex queue --thread " + target + " --message done\nEOF"
		args, _ := json.Marshal(map[string]string{"cmd": cmd})
		payload, _ := json.Marshal(map[string]string{"type": "function_call", "name": "exec_command", "arguments": string(args)})
		return `{"type":"response_item","payload":` + string(payload) + `}`
	}
	check := func(parent string) {
		t.Helper()
		got, ok := d.Get(job)
		if !ok || got.IsSubagent || !got.IsAutomation || got.ParentID != parent {
			t.Fatalf("want parent %q, got %+v", parent, got)
		}
		for _, s := range d.ListAll() {
			if s.ID == job && s.ParentID == parent {
				return
			}
		}
		t.Fatal("missing automation in list")
	}
	write(job, "exec", `{"type":"event_msg","payload":{"type":"user_message","message":"`+prompt+`"}}`)
	check("")
	write(other, "vscode", setup(main))
	check("")
	write(main, "vscode", setup(main))
	check(main)
	write(other, "vscode", setup(other))
	check("")
	write(other, "vscode", setup(main))
	check(main)
	duplicate := write(other, "vscode", setup(other))
	check("")
	d.remove(duplicate)
	check(main)
}
