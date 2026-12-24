package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/discovery"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/sender"
	"github.com/nexustar/usher/internal/sessionmeta"
	"github.com/nexustar/usher/internal/transcript"
)

// TestPublishStreamDerivesCodexTurns proves the live path: fed Codex rollout
// lines through the codex assembler, publishStream derives the backend-neutral
// turn.user / part broker events the web client renders (same as for Claude).
func TestPublishStreamDerivesCodexTurns(t *testing.T) {
	b := broker.New()
	r := &Router{broker: b}
	sub, unsub := b.Subscribe("s1")
	defer unsub()

	asm := transcript.Codex{}.NewAssembler()
	lines := []string{
		`{"timestamp":"2026-06-14T00:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"hello codex"}}`,
		`{"timestamp":"2026-06-14T00:00:02Z","type":"event_msg","payload":{"type":"agent_message","message":"hi there"}}`,
		`{"timestamp":"2026-06-14T00:00:09Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`,
	}
	go func() {
		for _, ln := range lines {
			r.publishStream("s1", &sendToken{}, asm, sender.StreamEvent{Type: "event_msg", Raw: json.RawMessage(ln)})
		}
		b.Publish(broker.Event{SessionID: "s1", Type: "done"})
	}()

	var sawUser, sawPart bool
	for ev := range sub {
		switch {
		case ev.Type == "turn.user" && strings.Contains(string(ev.Raw), "hello codex"):
			sawUser = true
		case ev.Type == "part" && strings.Contains(string(ev.Raw), "hi there"):
			sawPart = true
		case ev.Type == "done":
			if !sawUser {
				t.Error("no turn.user derived from codex user_message")
			}
			if !sawPart {
				t.Error("no part derived from codex agent_message")
			}
			return
		}
	}
}

const codexLog = `{"timestamp":"2026-06-14T00:00:00Z","type":"session_meta","payload":{"id":"id1","cwd":"/c","timestamp":"2026-06-14T00:00:00Z"}}
{"timestamp":"2026-06-14T00:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"hello codex"}}
{"timestamp":"2026-06-14T00:00:02Z","type":"event_msg","payload":{"type":"agent_message","message":"hi"}}
{"timestamp":"2026-06-14T00:00:09Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}
`

const claudeLog = `{"type":"user","message":{"role":"user","content":"hello claude"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}
{"type":"system","subtype":"turn_duration"}
`

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestReadTurnsForBackend proves the dispatch: each backend's parser
// understands its own log shape and yields nothing from the other's.
func TestReadTurnsForBackend(t *testing.T) {
	codexPath := writeTemp(t, "rollout.jsonl", codexLog)
	claudePath := writeTemp(t, "claude.jsonl", claudeLog)

	turns, _, err := (transcript.Codex{}).ReadTurns(codexPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) == 0 || turns[0].Role != "user" || turns[0].Content != "hello codex" {
		t.Fatalf("codex parser: got %+v", turns)
	}
	// The Claude parser must not understand a Codex rollout (event_msg lines are
	// not user/assistant) — proving the dispatch matters.
	if wrong, _, _ := (transcript.Claude{}).ReadTurns(codexPath, 0); len(wrong) != 0 {
		t.Errorf("claude parser should yield nothing from a codex log; got %+v", wrong)
	}

	turns, _, err = (transcript.Claude{}).ReadTurns(claudePath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) == 0 || turns[0].Content != "hello claude" {
		t.Fatalf("claude parser: got %+v", turns)
	}
	if wrong, _, _ := (transcript.Codex{}).ReadTurns(claudePath, 0); len(wrong) != 0 {
		t.Errorf("codex parser should yield nothing from a claude log; got %+v", wrong)
	}
}

func TestBackendForModel(t *testing.T) {
	cases := map[string]string{
		"gpt-5.5":           "codex",
		"gpt-4.1":           "codex",
		"o3":                "codex",
		"o4-mini":           "codex",
		"codex-mini":        "codex",
		"claude-opus-4-8":   "claude",
		"opus":              "claude",
		"sonnet":            "claude",
		"haiku":             "claude",
		"claude-fable-5":    "claude",
		"":                  "claude", // unspecified → default backend
		"default":           "claude", // ambiguous name resolves to the default backend
		"GPT-5.5":           "codex",  // case-insensitive
		"  gpt-5.5  ":       "codex",  // trimmed
		"something-unknown": "claude",
	}
	for model, want := range cases {
		if got := backendForModel(model); got != want {
			t.Errorf("backendForModel(%q) = %q, want %q", model, got, want)
		}
	}
}

func TestSenderForBackendFallsBackToDefault(t *testing.T) {
	r := &Router{
		backends:       map[string]backend.Backend{"claude": {Transcript: transcript.Claude{}}},
		defaultBackend: "claude",
	}
	// An unregistered backend falls back to the default (here the claude entry).
	if _, ok := r.backends["codex"]; ok {
		t.Fatal("precondition: codex should be unregistered")
	}
	// senderForBackend returns the default entry for an unknown backend; we only
	// assert it does not panic and returns the same (nil) default value.
	if got := r.senderForBackend("codex"); got != r.backends["claude"].Runtime {
		t.Errorf("unknown backend did not fall back to default")
	}
	if got := r.senderForBackend("claude"); got != r.backends["claude"].Runtime {
		t.Errorf("registered backend not returned")
	}
}

type staticModels struct {
	models []backend.Model
}

func (s staticModels) Models(context.Context) ([]backend.Model, error) {
	return s.models, nil
}

func (s staticModels) ValidateModel(_ context.Context, model string) error {
	for _, candidate := range s.models {
		if candidate.ID == model {
			return nil
		}
	}
	return errors.New("unknown model")
}

func (staticModels) DefaultEffort(context.Context, string) (string, error) {
	return "", nil
}

func TestTranscriptForBackendReturnsCapabilityError(t *testing.T) {
	r := &Router{backends: map[string]backend.Backend{
		"incomplete": {},
	}}

	if _, err := r.transcriptForBackend("incomplete"); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("transcriptForBackend error = %v, want ErrBackendUnavailable", err)
	}
	if _, err := r.transcriptForBackend("missing"); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("unknown backend error = %v, want ErrBackendUnavailable", err)
	}
}

func TestValidateModelFailsClosed(t *testing.T) {
	r := &Router{backends: map[string]backend.Backend{
		"catalogued":   {Models: staticModels{models: []backend.Model{{ID: "known"}}}},
		"uncatalogued": {},
	}}

	tests := []struct {
		name        string
		backendName string
		model       string
		wantErr     bool
	}{
		{name: "known model", backendName: "catalogued", model: "known"},
		{name: "cli default", backendName: "catalogued", model: "default"},
		{name: "empty means cli default", backendName: "uncatalogued"},
		{name: "unknown model", backendName: "catalogued", model: "unknown", wantErr: true},
		{name: "missing catalog", backendName: "uncatalogued", model: "anything", wantErr: true},
		{name: "missing backend explicit model", backendName: "missing", model: "anything", wantErr: true},
		{name: "missing backend default", backendName: "missing", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := r.ValidateModel(context.Background(), tt.backendName, tt.model)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateModel(%q, %q) error = %v, wantErr %v", tt.backendName, tt.model, err, tt.wantErr)
			}
		})
	}
}

func TestNewCodexSessionThinkingLevel(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "fake-codex")
	// Capture the initial thread and turn requests without running a model.
	const script = `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) echo '{"id":1,"result":{"userAgent":"test"}}' ;;
    *'"method":"thread/start"'*)
      printf '%s\n' "$line" >> "$0.log"
      echo '{"id":2,"result":{"thread":{"id":"new-thread"}}}' ;;
    *'"method":"turn/start"'*)
      printf '%s\n' "$line" >> "$0.log"
      echo '{"id":3,"result":{}}' ;;
  esac
done
`
	if err := os.WriteFile(cmd, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	h := hook.New("")
	runtime := sender.NewCodex(cmd, dir, "", "", nil, 1, false, h, nil)
	defer runtime.Shutdown()
	r := New(nil, map[string]backend.Backend{
		"codex": {Runtime: runtime, Transcript: transcript.Codex{}},
	}, "codex", nil, h, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, events, _, err := r.beginNewSession(ctx, cancel, dir, "hello", "model-a#high", "codex", true, false)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	for range events {
	}
	if !h.IsAutoApprove(id) {
		t.Fatal("Codex session did not receive first-turn policy")
	}
	if got := r.creating[id].Runtime; got.Model != "model-a" || got.Effort != "high" {
		t.Fatalf("initial runtime = %+v", got)
	}
	raw, err := os.ReadFile(cmd + ".log")
	if err != nil {
		t.Fatal(err)
	}
	thread, turn, _ := strings.Cut(string(raw), "\n")
	if !strings.Contains(thread, `"model_reasoning_effort":"high"`) ||
		!strings.Contains(turn, `"model":"model-a"`) || !strings.Contains(turn, `"effort":"high"`) {
		t.Fatalf("missing initial thinking level in requests: %s", raw)
	}
}

func TestResolveCreateBackend(t *testing.T) {
	r := &Router{
		defaultBackend: "claude",
		backends: map[string]backend.Backend{
			"claude": {Models: staticModels{models: []backend.Model{{ID: "sonnet"}}}},
			"codex":  {Models: staticModels{models: []backend.Model{{ID: "gpt-5.5"}}}},
		},
	}

	tests := []struct {
		name, backendName, model, want string
		wantErr                        bool
	}{
		{name: "both omitted", want: "claude"},
		{name: "model inference", model: "gpt-5.5", want: "codex"},
		{name: "explicit backend default model", backendName: "codex", want: "codex"},
		{name: "explicit matching pair", backendName: "claude", model: "sonnet", want: "claude"},
		{name: "explicit mismatch", backendName: "claude", model: "gpt-5.5", wantErr: true},
		{name: "unknown backend", backendName: "pi", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.resolveCreateBackend(context.Background(), tt.backendName, tt.model)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("resolveCreateBackend(%q, %q) = %q, %v; want %q, wantErr %v", tt.backendName, tt.model, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// --- collectTurnText (the relayed/waited send's accumulate loop) ----------

func partEvent(sid, role, typ, content string) broker.Event {
	raw, _ := json.Marshal(map[string]any{
		"role": role,
		"part": map[string]string{"type": typ, "content": content},
	})
	return broker.Event{SessionID: sid, Type: "part", Raw: raw}
}

func TestCollectTurnTextAccumulatesUntilExit(t *testing.T) {
	b := broker.New()
	ch, unsub := b.Subscribe("s1")
	defer unsub()

	go func() {
		b.Publish(partEvent("s1", "assistant", "text", "hello"))
		b.Publish(partEvent("s1", "assistant", "tool", "ignored tool part"))
		b.Publish(partEvent("s1", "user", "text", "ignored user echo"))
		b.Publish(partEvent("s1", "assistant", "text", "world"))
		b.Publish(broker.Event{SessionID: "s1", Type: "subprocess.exit", Raw: json.RawMessage(`{}`)})
	}()

	got, err := collectTurnText(context.Background(), ch)
	if err != nil {
		t.Fatal(err)
	}
	if got != "hello\nworld" {
		t.Errorf("collected %q, want %q", got, "hello\nworld")
	}
}

func TestCollectTurnTextErrorEvent(t *testing.T) {
	b := broker.New()
	ch, unsub := b.Subscribe("s1")
	defer unsub()

	go func() {
		b.Publish(partEvent("s1", "assistant", "text", "partial"))
		b.Publish(broker.Event{SessionID: "s1", Type: "error", Raw: json.RawMessage(`{"message":"boom"}`)})
	}()

	got, err := collectTurnText(context.Background(), ch)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v, want boom", err)
	}
	if got != "partial" {
		t.Errorf("partial text lost: %q", got)
	}
}

func TestCollectTurnTextTimeout(t *testing.T) {
	b := broker.New()
	ch, unsub := b.Subscribe("s1")
	defer unsub()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already expired: no events will ever arrive

	if _, err := collectTurnText(ctx, ch); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Errorf("err = %v, want timeout", err)
	}
}

func TestSendToSessionRelayedUnknownSession(t *testing.T) {
	d, err := discovery.NewMulti(nil, discovery.NewClaudeSource(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	r := &Router{discovery: d, broker: broker.New()}
	if err := r.SendToSessionRelayed("nope", "hi", func(string, string, error) {}); err == nil {
		t.Error("expected error for unknown session")
	}
}

// TestDeleteSubagentTranscripts: deleting a parent cascades to its read-only
// subagents — their files, the <cwd>/<id>/ subtree, and their discovery entries
// all go, leaving no orphans with a dangling parent.
func TestDeleteSubagentTranscripts(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "-tmp-proj")
	subDir := filepath.Join(cwd, "p1", "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.Join(cwd, "p1.jsonl")
	rootLine := `{"type":"user","sessionId":"p1","cwd":"/tmp/proj","timestamp":"2026-07-01T10:00:00.000Z","message":{"role":"user","content":"seed"},"uuid":"u1"}` + "\n"
	if err := os.WriteFile(rootPath, []byte(rootLine), 0o644); err != nil {
		t.Fatal(err)
	}
	subLine := `{"type":"user","attributionAgent":"Explore","timestamp":"2026-07-01T10:00:01.000Z","message":{"role":"user","content":"task"},"uuid":"su"}` + "\n"
	for _, name := range []string{"agent-aaa.jsonl", "agent-bbb.jsonl"} {
		if err := os.WriteFile(filepath.Join(subDir, name), []byte(subLine), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	d, err := discovery.NewMulti(nil, discovery.NewClaudeSource(root))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(d.ListAll()); got != 3 {
		t.Fatalf("ListAll = %d, want 3 (root + 2 subagents)", got)
	}

	r := &Router{discovery: d}
	r.deleteSubagentTranscripts("p1", rootPath)

	if _, err := os.Stat(filepath.Join(cwd, "p1")); !os.IsNotExist(err) {
		t.Errorf("subagent subtree still on disk: err=%v", err)
	}
	for _, id := range []string{"p1::agent-aaa", "p1::agent-bbb"} {
		if _, ok := d.Get(id); ok {
			t.Errorf("subagent %q still in discovery", id)
		}
	}
	if _, ok := d.Get("p1"); !ok {
		t.Error("root should remain (the helper deletes children only)")
	}
}

func TestDeleteSubagentTranscriptsRecursesCodexDescendants(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "2026", "07", "13")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	rootID := "019f5000-0000-7000-8000-000000000001"
	childID := "019f5000-0000-7000-8000-000000000002"
	grandchildID := "019f5000-0000-7000-8000-000000000003"
	writeRollout := func(id, parent, source string) string {
		path := filepath.Join(dir, "rollout-2026-07-13T00-00-00-"+id+".jsonl")
		line := fmt.Sprintf(`{"timestamp":"2026-07-13T00:00:00Z","type":"session_meta","payload":{"id":%q,"cwd":"/tmp/project","thread_source":%q,"parent_thread_id":%q}}`, id, source, parent) + "\n"
		if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	rootPath := writeRollout(rootID, "", "user")
	childPath := writeRollout(childID, rootID, "subagent")
	grandchildPath := writeRollout(grandchildID, childID, "subagent")
	d, err := discovery.NewMulti(nil, discovery.NewCodexSource(root))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	r := &Router{discovery: d}
	r.deleteSubagentTranscripts(rootID, rootPath)
	for _, tc := range []struct{ id, path string }{{childID, childPath}, {grandchildID, grandchildPath}} {
		if _, err := os.Stat(tc.path); !os.IsNotExist(err) {
			t.Errorf("descendant %s still on disk: err=%v", tc.id, err)
		}
		if _, ok := d.Get(tc.id); ok {
			t.Errorf("descendant %s still in discovery", tc.id)
		}
	}
	if _, err := os.Stat(rootPath); err != nil {
		t.Fatalf("root transcript removed by child cleanup: %v", err)
	}
}

// --- send queue (per-session turn serialization) ---------------------------

// newQueueTestRouter builds a Router over a real discovery holding one session
// (id "abc12345"), with runTurn overridden to simulate each turn: publish one
// assistant part echoing the prompt, publish exit, release the send. That is
// exactly the event pattern a real turn produces, so the relay collectors'
// attribution can be asserted end to end without tmux.
func newQueueTestRouter(t *testing.T) *Router {
	t.Helper()
	tmp := t.TempDir()
	line := `{"type":"user","sessionId":"abc12345","cwd":"/tmp/x","timestamp":"2026-07-01T10:00:00.000Z","message":{"role":"user","content":"seed"},"uuid":"u1"}` + "\n"
	p := filepath.Join(tmp, "-tmp-x", "abc12345.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := discovery.NewMulti(nil, discovery.NewClaudeSource(tmp))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	r := &Router{
		discovery:      d,
		backends:       map[string]backend.Backend{"claude": {Runtime: routerStubRuntime{}, Transcript: transcript.Claude{}}},
		defaultBackend: "claude",
		broker:         broker.New(),
		activeSend:     map[string]*sendToken{},
		sendQueue:      map[string][]pendingSend{},
		creating:       map[string]core.Session{},
	}
	r.runTurn = func(_ context.Context, sessionID, prompt, _, _ string, tok *sendToken) {
		r.broker.Publish(partEvent(sessionID, "assistant", "text", "re: "+prompt))
		r.broker.Publish(broker.Event{SessionID: sessionID, Type: "subprocess.exit", Raw: json.RawMessage(`{}`)})
		r.releaseSend(sessionID, tok)
	}
	return r
}

// TestEnrichExitSkipsStaleExchange: a turn that logged nothing (idle-fallback
// exit for a TUI-local command, or a cancel before first output) must not pick
// up the PREVIOUS exchange's timestamps — IM mirrors would show its duration
// as the current turn's "responded in".
func TestEnrichExitSkipsStaleExchange(t *testing.T) {
	r := newQueueTestRouter(t)
	path, _ := r.discovery.Path("abc12345")
	appendFile(t, path, `{"type":"assistant","timestamp":"2026-07-01T10:00:08.000Z","message":{"role":"assistant","content":[{"type":"text","text":"prev reply"}]},"uuid":"uu-prev"}`+"\n")

	stamps := func(raw json.RawMessage) bool {
		var p struct {
			UserTS      time.Time `json:"user_ts"`
			AssistantTS time.Time `json:"assistant_ts"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		return !p.UserTS.IsZero() && !p.AssistantTS.IsZero()
	}

	// Send began after the exchange completed → it is a previous turn's: skip.
	after := time.Date(2026, 7, 1, 10, 1, 0, 0, time.UTC)
	if stamps(r.enrichExitWithTurnTimestamps("abc12345", json.RawMessage(`{}`), after)) {
		t.Error("stale exchange stamped onto an empty turn's exit")
	}
	// Send began before the exchange completed → it is this turn's: stamp.
	before := time.Date(2026, 7, 1, 10, 0, 1, 0, time.UTC)
	if !stamps(r.enrichExitWithTurnTimestamps("abc12345", json.RawMessage(`{}`), before)) {
		t.Error("current turn's exchange not stamped")
	}
	// Zero started disables the check (first-turn paths).
	if !stamps(r.enrichExitWithTurnTimestamps("abc12345", json.RawMessage(`{}`), time.Time{})) {
		t.Error("zero started should stamp unconditionally")
	}
}

func TestEnrichExitSkipsConsecutiveUsersAndZeroEndTime(t *testing.T) {
	r := newQueueTestRouter(t)
	path, _ := r.discovery.Path("abc12345")
	appendFile(t, path, `{"type":"user","timestamp":"2026-07-01T10:00:01Z","message":{"role":"user","content":"A"}}`+"\n")
	appendFile(t, path, `{"type":"user","timestamp":"2026-07-01T10:00:02Z","message":{"role":"user","content":"B"}}`+"\n")
	raw := r.enrichExitWithTurnTimestamps("abc12345", json.RawMessage(`{}`), time.Date(2026, 7, 1, 10, 0, 1, 500000000, time.UTC))
	if string(raw) != `{}` {
		t.Fatalf("consecutive-user exit was enriched: %s", raw)
	}

	r2 := newQueueTestRouter(t)
	path2, _ := r2.discovery.Path("abc12345")
	appendFile(t, path2, `{"type":"user","timestamp":"2026-07-01T10:00:01Z","message":{"role":"user","content":"current"}}`+"\n")
	appendFile(t, path2, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"undated"}]}}`+"\n")
	raw = r2.enrichExitWithTurnTimestamps("abc12345", json.RawMessage(`{}`), time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC))
	if string(raw) != `{}` {
		t.Fatalf("zero-time assistant exit was enriched: %s", raw)
	}
}

// TestSendQueueSerializesAndAttributesReplies: three rapid relayed sends into
// one session must run as three ordered turns, each collector receiving ITS
// OWN turn's reply — not the previous turn's tail (the busy-session
// misattribution bug).
func TestSendQueueSerializesAndAttributesReplies(t *testing.T) {
	r := newQueueTestRouter(t)

	type got struct{ prompt, reply string }
	results := make(chan got, 3)
	for _, prompt := range []string{"one", "two", "three"} {
		p := prompt
		err := r.SendToSessionRelayed("abc12345", p, func(_, reply string, err error) {
			if err != nil {
				t.Errorf("send %q relay err: %v", p, err)
			}
			results <- got{p, reply}
		})
		if err != nil {
			t.Fatalf("send %q: %v", p, err)
		}
	}

	for i := 0; i < 3; i++ {
		select {
		case g := <-results:
			if g.reply != "re: "+g.prompt {
				t.Errorf("prompt %q got reply %q — misattributed turn", g.prompt, g.reply)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for relayed replies")
		}
	}
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	if len(r.sendQueue["abc12345"]) != 0 || len(r.activeSend) != 0 {
		t.Errorf("queue not drained: %+v %+v", r.sendQueue, r.activeSend)
	}
}

func TestFlushSendQueueAborts(t *testing.T) {
	r := newQueueTestRouter(t)
	r.sendMu.Lock()
	r.activeSend["abc12345"] = &sendToken{cancel: func() {}}
	r.sendMu.Unlock()

	aborted := make(chan error, 1)
	if err := r.enqueueSend("abc12345", "queued", "", nil, func(err error) { aborted <- err }); err != nil {
		t.Fatal(err)
	}
	r.flushSendQueue("abc12345", errors.New("cancelled"))
	select {
	case err := <-aborted:
		if err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Errorf("abort err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("abort callback never ran")
	}
}

// TestValidateCreateInputsResolvesSymlinks: a cwd reached through a symlink
// (macOS /tmp → /private/tmp) must come back resolved, or Codex id discovery
// never matches the rollout's recorded cwd.
func TestValidateCreateInputsResolvesSymlinks(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got, err := validateCreateInputs(link, "hi")
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
}

// --- transcript-only (read-only) backends ---------------------------------

// routerStubRuntime satisfies backend.Runtime so a normal backend can be probed
// for liveness without spawning a real agent process.
type routerStubRuntime struct{}

func (routerStubRuntime) Start(context.Context, backend.StartRequest) (string, <-chan backend.Event, error) {
	return "", nil, nil
}
func (routerStubRuntime) Send(context.Context, string, string, string) (<-chan backend.Event, error) {
	return nil, nil
}
func (routerStubRuntime) Has(string) bool        { return false }
func (routerStubRuntime) LiveSessions() []string { return nil }
func (routerStubRuntime) Interrupt(string) error { return nil }
func (routerStubRuntime) Kill(string) error      { return nil }
func (routerStubRuntime) Shutdown()              {}

// newReadOnlyTestRouter builds a router over two discovered sessions: a dsh
// session whose backend is registered transcript-only (nil Runtime) and a
// normal claude session with a stub Runtime. Returns the router and both ids.
func newReadOnlyTestRouter(t *testing.T) (r *Router, dshID, claudeID string) {
	t.Helper()
	home := t.TempDir()
	sessionsDir := filepath.Join(home, "dsh", "sessions")

	dshID = "11111111-2222-3333-4444-555555555555"
	dshDir := filepath.Join(sessionsDir, "--tmp-proj--", dshID)
	if err := os.MkdirAll(dshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dshLog := `{"type":"session","version":3,"id":"` + dshID + `","createdAt":1789064460603,"cwd":"/tmp/proj","isSeeded":false}` + "\n" +
		`{"type":"user/message","seq":1,"time":1789064460604,"data":{"content":[{"type":"text","text":"hello dsh"}],"source":{"kind":"user"}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dshDir, "session.v3.jsonl"), []byte(dshLog), 0o644); err != nil {
		t.Fatal(err)
	}

	claudeRoot := filepath.Join(home, "claude")
	claudeID = "abc12345"
	claudePath := filepath.Join(claudeRoot, "-tmp-x", claudeID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(claudePath), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeLine := `{"type":"user","sessionId":"` + claudeID + `","cwd":"/tmp/x","timestamp":"2026-07-01T10:00:00.000Z","message":{"role":"user","content":"seed"},"uuid":"u1"}` + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeLine), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := discovery.NewMulti(nil,
		discovery.NewClaudeSource(claudeRoot),
		discovery.NewDshSource(sessionsDir))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	r = &Router{
		discovery: d,
		backends: map[string]backend.Backend{
			"dsh":    {Transcript: transcript.Claude{}}, // transcript-only: nil Runtime
			"claude": {Runtime: routerStubRuntime{}, Transcript: transcript.Claude{}},
		},
		defaultBackend: "claude",
		broker:         broker.New(),
		meta:           sessionmeta.New(filepath.Join(home, "meta.json"), 0),
		activeSend:     map[string]*sendToken{},
		sendQueue:      map[string][]pendingSend{},
		creating:       map[string]core.Session{},
	}
	return r, dshID, claudeID
}

// TestDshExternalArchive proves dsh's own archive metadata hides the session
// in usher without requiring a matching local sessionmeta decision.
func TestDshExternalArchive(t *testing.T) {
	r, dshID, claudeID := newReadOnlyTestRouter(t)
	path, ok := r.discovery.Path(dshID)
	if !ok {
		t.Fatalf("no path for %s", dshID)
	}
	sessionsDir := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	wsPath := filepath.Join(filepath.Dir(sessionsDir), "storages", "workspace.json")
	if err := os.MkdirAll(filepath.Dir(wsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsPath, []byte(`{"global":{"archivedSessionIds":["`+dshID+`"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if !r.IsArchived(dshID) {
		t.Errorf("dsh session archived in workspace.json is not archived in usher")
	}
	if r.IsArchived(claudeID) {
		t.Errorf("unrelated claude session marked archived")
	}

	// Local archive decisions for other backends still work.
	r.Archive(claudeID)
	if !r.IsArchived(claudeID) {
		t.Errorf("local archive decision lost")
	}
}

// TestReadOnlyBackend proves a transcript-only backend is safe for reads and
// fails cleanly (never panics) on writes.
func TestReadOnlyBackend(t *testing.T) {
	r, dshID, claudeID := newReadOnlyTestRouter(t)

	// The new-session picker must never offer a Runtime-less backend.
	if got := r.Backends(); len(got) != 1 || got[0] != "claude" {
		t.Fatalf("Backends() = %v, want [claude] (transcript-only omitted)", got)
	}

	// List and GetSession must render the read-only session.
	var listed bool
	for _, s := range r.ListSessions() {
		if s.ID == dshID {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("ListSessions() omitted transcript-only session %s", dshID)
	}
	sess, ok := r.GetSession(dshID)
	if !ok {
		t.Fatalf("GetSession(%s) = not found", dshID)
	}
	if sess.Status == core.StatusRunning || sess.Status == core.StatusLive {
		t.Errorf("transcript-only session status = %q, want idle", sess.Status)
	}
	if _, _, err := r.ReadTurns(dshID, 0); err != nil {
		t.Errorf("ReadTurns on transcript-only session: %v", err)
	}

	// ReadOnly tells the web DTO which sessions can't be sent to.
	if !r.ReadOnly(dshID) {
		t.Errorf("ReadOnly(%s) = false, want true", dshID)
	}
	if r.ReadOnly(claudeID) {
		t.Errorf("ReadOnly(%s) = true, want false for a runtime-backed backend", claudeID)
	}
	if r.anyHas(dshID) {
		t.Error("anyHas on a transcript-only backend = true, want false")
	}

	// Writes must error, not panic.
	if err := r.SendToSession(dshID, "hi"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("SendToSession = %v, want read-only error", err)
	}
	if err := r.SendToSessionWithModel(dshID, "hi", ""); err == nil {
		t.Error("SendToSessionWithModel on read-only backend: want error")
	}
	if _, err := r.StartSessionWithBackend("dsh", t.TempDir(), "hi", ""); err == nil {
		t.Error("StartSessionWithBackend on read-only backend: want error")
	}
	if err := r.PauseSession(dshID); err != nil {
		t.Errorf("PauseSession on read-only backend: %v", err)
	}

	// Cancel with an in-flight token must reach the nil-Runtime guard instead
	// of panicking on Interrupt.
	r.sendMu.Lock()
	r.activeSend[dshID] = &sendToken{cancel: func() {}}
	r.sendMu.Unlock()
	if err := r.CancelSend(dshID); err != nil {
		t.Errorf("CancelSend on read-only backend with active token: %v", err)
	}
}

// TestDeleteSessionRejectsReadOnly proves a destructive delete never touches a
// transcript-only backend's files: the read-only guard fires before the disk
// removal, so the transcript and its discovery entry survive.
func TestDeleteSessionRejectsReadOnly(t *testing.T) {
	r, dshID, _ := newReadOnlyTestRouter(t)
	path, ok := r.discovery.Path(dshID)
	if !ok {
		t.Fatalf("discovery.Path(%s) = not found", dshID)
	}
	err := r.DeleteSession(dshID)
	if err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("DeleteSession = %v, want read-only error", err)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("transcript removed by rejected delete: %v", statErr)
	}
	if _, ok := r.discovery.Get(dshID); !ok {
		t.Error("rejected delete dropped the session from discovery")
	}
}

// TestRunSendTranscriptOnlyPublishesError proves the turn executor itself bails
// on a nil Runtime (defense in depth behind enqueueSend's guard).
func TestRunSendTranscriptOnlyPublishesError(t *testing.T) {
	r, dshID, _ := newReadOnlyTestRouter(t)
	sub, unsub := r.broker.Subscribe(dshID)
	defer unsub()

	r.runSend(context.Background(), dshID, "hi", "/tmp/proj", "", &sendToken{cancel: func() {}})

	select {
	case ev := <-sub:
		if ev.Type != backend.EventError || !strings.Contains(string(ev.Raw), "read-only") {
			t.Fatalf("runSend published %s %s, want an error event mentioning read-only", ev.Type, ev.Raw)
		}
	case <-time.After(time.Second):
		t.Fatal("runSend published no error event")
	}
}

func TestThinkingBurstLeavesRoomForReplies(t *testing.T) {
	b := broker.New()
	r := &Router{broker: b}
	sub, unsub := b.Subscribe("s")
	defer unsub()
	tok := &sendToken{}
	asm := transcript.Codex{}.NewAssembler()
	for range 2 {
		for range 256 {
			r.publishTurn("s", tok, asm, backend.ThinkingStatus(), time.Time{})
		}
		ev := backend.Event{Type: backend.EventPart, Raw: json.RawMessage(`{"role":"assistant","part":{"type":"text","content":"answer"}}`)}
		parts := r.publishTurn("s", tok, asm, ev, time.Time{})
		if len(parts) != 1 || parts[0].Content != "answer" {
			t.Fatalf("missing collected reply %v", parts)
		}
		if len(sub) != 2 || (<-sub).Type != backend.EventTurnStatus || (<-sub).Type != backend.EventPart {
			t.Fatal("expected one status followed by the committed answer")
		}
	}
}

func TestAgySubscribeWithPendingReply(t *testing.T) {
	tok := &sendToken{id: "turn1", backend: "agy"}
	r := &Router{broker: broker.New(), activeSend: map[string]*sendToken{"s": tok}}
	asm := transcript.Claude{}.NewAssembler()
	publish := func(ev backend.Event) { r.publishTurn("s", tok, asm, ev, time.Time{}) }
	publish(backend.ThinkingStatus())
	publish(backend.TextDelta("下载"))
	publish(backend.TextDelta(" 49%"))
	if r.SendState("s").Preview != "" {
		t.Fatal("ordinary queue response contains preview")
	}
	ch, cancel, snapshot := r.SubscribeWithState("s")
	defer cancel()
	if snapshot.Active != "turn1" || snapshot.Preview != "下载 49%" {
		t.Fatalf("initial snapshot = %+v", snapshot)
	}
	publish(backend.TextDelta(" done"))
	if ev := <-ch; ev.Type != backend.EventPartDelta || string(ev.Raw) != `{"delta":" done"}` {
		t.Fatalf("unexpected first event: %+v", ev)
	}
	_, leave, reconnected := r.SubscribeWithState("s")
	leave()
	if reconnected.Preview != "下载 49% done" {
		t.Fatalf("reconnect preview = %q", reconnected.Preview)
	}
	publish(backend.Event{Type: "assistant", Raw: json.RawMessage(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"下载 49% done"}]}}`)})
	_, leave, committed := r.SubscribeWithState("s")
	leave()
	if committed.Preview != "" {
		t.Fatalf("committed text would be duplicated: %q", committed.Preview)
	}
}

func TestAgySubscribeDuringDelta(t *testing.T) {
	tok := &sendToken{id: "turn", backend: "agy"}
	r := &Router{broker: broker.New(), activeSend: map[string]*sendToken{"s": tok}}
	asm := transcript.Claude{}.NewAssembler()
	for i := 1; i <= 100; i++ {
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.publishTurn("s", tok, asm, backend.TextDelta("x"), time.Time{})
		}()
		ch, cancel, snapshot := r.SubscribeWithState("s")
		<-done
		cancel()
		// The racing delta belongs to either the snapshot or the stream.
		if n := len(snapshot.Preview) + len(ch); n != i {
			t.Fatalf("after delta %d, got %d in snapshot and %d in stream", i, len(snapshot.Preview), len(ch))
		}
	}
}

func TestNewSessionDefaultSkipsHistoryOnlyClaude(t *testing.T) {
	r := &Router{
		defaultBackend: "kimi",
		backends:       map[string]backend.Backend{"claude": {}, "kimi": {Runtime: routerStubRuntime{}}},
	}
	for _, model := range []string{"", "default"} {
		got, err := r.resolveCreateBackend(t.Context(), "", model)
		if err != nil || got != "kimi" {
			t.Fatalf("model %q: backend=%q, err=%v", model, got, err)
		}
	}
}

func TestActivityRestoredAcrossAllAgentStreams(t *testing.T) {
	for _, name := range []string{"agy", "codex", "claude", "dsh", "kimi", "opencode2", "pi", "kiro", "kiro-legacy"} {
		tok := &sendToken{id: "turn", backend: name}
		r := &Router{broker: broker.New(), activeSend: map[string]*sendToken{"s": tok}}
		for _, ev := range []backend.Event{backend.TextDelta("partial"), backend.Progress(backend.TurnStatusPayload{Status: "scheduled", Until: 12345, Background: 1})} {
			r.publishTurn("s", tok, nil, ev, time.Time{})
		}
		_, leave, s := r.SubscribeWithState("s")
		leave()
		if s.Activity == nil || s.Activity.Phase != "scheduled" || s.Activity.Until != 12345 || s.Preview != "partial" || s.Active != "turn" {
			t.Fatalf("%s: %+v", name, s)
		}
		r.publishTurn("s", tok, nil, backend.ThinkingStatus(), time.Time{})
		if got := r.SendState("s").Activity; got.Phase != "thinking" || got.Until != 0 {
			t.Fatal(got)
		}
	}
}

type insertRuntime struct{ routerStubRuntime }

func (*insertRuntime) CanSteer(string) bool                         { return true }
func (*insertRuntime) Inject(context.Context, string, string) error { return nil }

func TestSteerReconnectDoesNotRepeatOriginalPrompt(t *testing.T) {
	tok := &sendToken{backend: "kimi", id: "active", webPrompt: &QueueItem{Text: "original"}, answerParts: []string{"prior"}}
	tok.preview.WriteString("old")
	r := &Router{discovery: &discovery.Discovery{}, broker: broker.New(), backends: map[string]backend.Backend{"kimi": {Runtime: &insertRuntime{}}}, activeSend: map[string]*sendToken{"s": tok}}
	if err := r.Steer(t.Context(), "s", "previous", "late"); !errors.Is(err, ErrTurnChanged) {
		t.Fatal(err)
	}
	if err := r.Steer(t.Context(), "s", "active", "new"); err != nil {
		t.Fatal(err)
	}
	r.publishTurn("s", tok, nil, backend.TextDelta("next"), time.Time{})
	_, leave, s := r.SubscribeWithState("s")
	defer leave()
	if !s.CanSteer || s.ActivePrompt != "new" || s.Preview != "next" || len(s.AnswerParts) != 0 || len(s.Queue) != 0 || tok.webPrompt.Text != "original" {
		t.Fatalf("unexpected state: %+v", s)
	}
}

func TestToolActivityTracksParallelCalls(t *testing.T) {
	tok := &sendToken{}
	for _, step := range []struct {
		id, output, phase string
		count             int
	}{
		{"a", "", "running", 1}, {"b", "", "running", 2}, {"a", "ok", "running", 1}, {"b", "ok", "waiting", 0},
	} {
		raw, _ := json.Marshal(map[string]any{"tool_id": step.id, "part": core.TurnPart{Type: "tool", ToolName: "Bash", ToolCommand: "git status", Content: step.output}})
		tok.track(backend.Event{Type: backend.EventPart, Raw: raw}, nil)
		if got := tok.activity; got.Phase != step.phase || got.Background != step.count || (step.count == 1 && got.Message != "git") {
			t.Fatal(got)
		}
	}
}

type blockedInsertion struct {
	insertRuntime
	entered chan string
	result  chan error
}

func (b *blockedInsertion) Inject(ctx context.Context, id, text string) error {
	b.entered <- text
	select {
	case err := <-b.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestQueuedInsertGuardsPromotionAndEditing(t *testing.T) {
	for _, failed := range []bool{false, true} {
		rt := &blockedInsertion{entered: make(chan string, 1), result: make(chan error, 1)}
		tok := &sendToken{backend: "dsh", id: "active", cancel: func() {}, terminal: true}
		r := &Router{broker: broker.New(), discovery: &discovery.Discovery{}, backends: map[string]backend.Backend{"dsh": {Runtime: rt}}, activeSend: map[string]*sendToken{"s": tok}, sendQueue: map[string][]pendingSend{"s": {
			{web: true, QueueItem: QueueItem{ID: "a", Text: "first"}},
			{web: true, QueueItem: QueueItem{ID: "b", Text: "old\n[file: /tmp/attachments/group/img.png]", Model: "m"}},
			{web: false, QueueItem: QueueItem{ID: "c", Text: "relay"}},
		}}}
		if err := r.ChangeQueued("s", "b", "edit", "edited"); err != nil {
			t.Fatal(err)
		}
		q := r.SendState("s").Queue
		if q[1].Text != "edited\n[file: /tmp/attachments/group/img.png]" || q[1].Model != "m" || q[1].ID == "b" || !q[2].Managed {
			t.Fatal(q)
		}
		for _, bad := range []string{"b", "c"} {
			if r.ChangeQueued("s", bad, "next", "") == nil || r.Insert(t.Context(), "s", "active", "", bad) == nil {
				t.Fatal("accepted stale or relay item")
			}
		}
		id := q[1].ID
		if err := r.ChangeQueued("s", id, "next", ""); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- r.Insert(t.Context(), "s", "active", "", id) }()
		select {
		case text := <-rt.entered:
			if text != q[1].Text {
				t.Fatal(text)
			}
		case <-time.After(time.Second):
			t.Fatal("no injection")
		}
		if r.RemoveQueued("s", id) == nil || r.ChangeQueued("s", id, "edit", "duplicate") == nil || r.Insert(t.Context(), "s", "active", "", id) == nil {
			t.Fatal("race allowed")
		}
		if failed {
			rt.result <- context.DeadlineExceeded
		} else {
			rt.result <- nil
		}
		if err := <-done; (err != nil) != failed {
			t.Fatal(err)
		}
		state := r.SendState("s")
		if failed {
			r.releaseSend("s", tok)
			state = r.SendState("s")
			if !state.Paused || len(state.Queue) != 3 || !state.Queue[0].Unconfirmed {
				t.Fatal(state)
			}
		} else if len(state.Queue) != 2 || state.Queue[0].ID != "a" || state.Queue[1].ID != "c" || state.ActivePrompt != q[1].Text {
			t.Fatal(state)
		}
	}
}

func TestNativeSteerUsesOnlyTranscriptEcho(t *testing.T) {
	tok := &sendToken{backend: "codex", id: "turn"}
	r := &Router{broker: broker.New(), discovery: &discovery.Discovery{}, backends: map[string]backend.Backend{"codex": {Runtime: &insertRuntime{}}}, activeSend: map[string]*sendToken{"s": tok}}
	asm := transcript.Codex{}.NewAssembler()
	line := func(text string) {
		r.publishTurn("s", tok, asm, backend.Event{Type: "event_msg", Raw: json.RawMessage(`{"type":"event_msg","payload":{"type":"user_message","message":"` + text + `"}}`)}, time.Time{})
	}
	line("first")
	ch, leave := r.broker.Subscribe("s")
	defer leave()
	if err := r.Steer(t.Context(), "s", "turn", "update"); err != nil {
		t.Fatal(err)
	}
	line("update")
	seen := 0
	for len(ch) > 0 {
		ev := <-ch
		if ev.Type == backend.EventTurnUser {
			seen++
			if !strings.Contains(string(ev.Raw), `"steered":true`) {
				t.Fatal(string(ev.Raw))
			}
		}
	}
	if seen != 1 || r.SendState("s").ActivePrompt != "update" {
		t.Fatal("missing or duplicate echo", seen)
	}
}

func TestLivePlanBelongsToOneSend(t *testing.T) {
	tok := &sendToken{}
	r := &Router{activeSend: map[string]*sendToken{"s": tok}}
	send := func(raw string) {
		r.publishTurn("s", tok, nil, sender.StreamEvent{Type: backend.EventPlan, Raw: []byte(raw)}, time.Now())
	}
	send(`[{"content":"first","status":"in_progress"}]`)
	send(`[{"bad":"ignore"}]`)
	if p := r.LivePlan("s"); len(p) != 1 || p[0].Title != "first" || r.LivePlan("other") != nil {
		t.Fatal(p)
	}
	send(`[]`)
	if p := r.LivePlan("s"); p == nil || len(p) != 0 {
		t.Fatal(p)
	}
	delete(r.activeSend, "s")
	if r.LivePlan("s") != nil {
		t.Fatal("plan survived turn")
	}
}
