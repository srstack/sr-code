package opencode

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/jsonl"
)

func TestTextDeltasBeforeCommittedAnswer(t *testing.T) {
	turn := &apiTurn{id: "s", path: filepath.Join(t.TempDir(), "log"), out: make(chan backend.Event, 8)}
	for _, ev := range []sseEvent{
		{Type: "session.reasoning.started", Data: json.RawMessage(`{"sessionID":"s"}`)},
		{Type: "session.reasoning.delta", Data: json.RawMessage(`{"sessionID":"s","delta":"private"}`)},
		{Type: "session.text.delta", Data: json.RawMessage(`{"sessionID":"other","delta":"unrelated"}`)},
		{Type: "session.text.delta", Data: json.RawMessage(`{"sessionID":"s","delta":"an"}`)},
		{Type: "session.text.delta", Data: json.RawMessage(`{"sessionID":"s","delta":"swer"}`)},
		{Type: "session.text.ended", Data: json.RawMessage(`{"sessionID":"s","text":"answer"}`)},
	} {
		if !turn.handleEvent(context.Background(), ev) {
			t.Fatalf("unexpected stop at %s", ev.Type)
		}
	}
	if len(turn.out) != 4 {
		t.Fatalf("got %d events", len(turn.out))
	}
	for _, want := range []backend.Event{backend.ThinkingStatus(), backend.TextDelta("an"), backend.TextDelta("swer")} {
		if got := <-turn.out; got.Type != want.Type || string(got.Raw) != string(want.Raw) {
			t.Fatalf("got %s %s, want %s %s", got.Type, got.Raw, want.Type, want.Raw)
		}
	}
	committed := <-turn.out
	data, err := os.ReadFile(turn.path)
	if err != nil || committed.Type != "assistant" || !strings.Contains(string(data), "answer") || strings.TrimSpace(string(data)) != string(committed.Raw) {
		t.Fatalf("wrong shadow %s, err=%v", data, err)
	}
}

func TestRejectedModelNeverPostsPrompt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	var acknowledgements atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/persistent":
			_, _ = w.Write([]byte(`{"data":{"model":{"providerID":"p","id":"m","variant":"persistent"}}}`))
		case "/api/session/s", "/api/session/ignored":
			_, _ = w.Write([]byte(`{"data":{"model":{"providerID":"p","id":"m","variant":"low"}}}`))
		case "/api/session/ignored/model":
			acknowledgements.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case "/api/session/s/model":
			var payload struct {
				Model struct{ ProviderID, ID, Variant string }
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Model.ID != "m" || payload.Model.ProviderID != "p" || payload.Model.Variant != "high" {
				t.Errorf("model request=%+v err=%v", payload, err)
			}
			http.Error(w, "rejected", 400)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	if err := os.MkdirAll(filepath.Dir(v2ServicePath()), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v2Service{URL: srv.URL})
	if err := os.WriteFile(v2ServicePath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	rt := NewAPIRuntime("true", dir, nil, nil, nil)
	if err := rt.confirmModel(t.Context(), "persistent", "p/m"); err == nil {
		t.Fatal("persistent variant remained active after selecting the default")
	}
	if err := rt.confirmModel(t.Context(), "persistent", "p/m#persistent"); err != nil {
		t.Fatal(err)
	}
	if ch, err := rt.SendWithModel(t.Context(), "s", "blocked", dir, "p/m#high"); err == nil || ch != nil || !strings.Contains(err.Error(), "switch model") {
		t.Fatalf("unexpected send result: %v %v", ch, err)
	}
	if ch, err := rt.SendWithModel(t.Context(), "ignored", "blocked", dir, "p/m#high"); err == nil || ch != nil || !strings.Contains(err.Error(), "p/m#low") || acknowledgements.Load() != 1 {
		t.Fatalf("expected one acknowledged request and a mismatch: calls=%d err=%v", acknowledgements.Load(), err)
	}
}

func TestFormUsesFieldKeysAndNativeValues(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	var received atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(true)
		var body struct {
			Answer map[string]any `json:"answer"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		raw, _ := json.Marshal(body.Answer)
		if r.URL.Path != "/api/session/s/form/f/reply" || string(raw) != `{"a":"v","b":["a, b","c"]}` {
			t.Errorf("reply %s %s", r.URL.Path, raw)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := os.MkdirAll(filepath.Dir(v2ServicePath()), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v2Service{URL: srv.URL})
	if err := os.WriteFile(v2ServicePath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	h := hook.New("")
	pending, stop := h.SubscribePending()
	defer stop()
	turn := &apiTurn{id: "s", rt: NewAPIRuntime("true", dir, nil, h, nil)}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		turn.answerForm(ctx, v2Form{ID: "f", Fields: []v2FormField{{Key: "a", Title: "Select"}, {Key: "b", Title: "Select", Type: "multiselect"}}})
	}()
	select {
	case p := <-pending:
		if err := h.Respond(p.ID, hook.Response{Behavior: "allow", Values: map[string][]string{"a": {"v"}, "b": {"a, b", "c"}}}); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("no pending form")
	}
	select {
	case <-done:
		if !received.Load() {
			t.Fatal("form reply did not reach service")
		}
	case <-ctx.Done():
		t.Fatal("form not submitted")
	}
}

func TestCompletionRequiresCurrentIdleStamp(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	var idle atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/s" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"time": map[string]int64{"idle": idle.Load()}}})
	}))
	defer srv.Close()
	if err := os.MkdirAll(filepath.Dir(v2ServicePath()), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(v2Service{URL: srv.URL})
	if err := os.WriteFile(v2ServicePath(), data, 0600); err != nil {
		t.Fatal(err)
	}
	turn := apiTurn{rt: NewAPIRuntime("true", dir, nil, nil, nil), id: "s", startedMs: 100}
	for _, kind := range []string{"session.execution.succeeded", "session.execution.failed"} {
		ev := sseEvent{Type: kind, Data: json.RawMessage(`{"sessionID":"s"}`)}
		idle.Store(90)
		if turn.confirmCompletion(t.Context(), ev) {
			t.Fatalf("late %s closed a new prompt", kind)
		}
		idle.Store(110)
		if !turn.confirmCompletion(t.Context(), ev) {
			t.Fatalf("lost current %s", kind)
		}
	}
}

func TestToolOutputAndMetadataSurviveShadow(t *testing.T) {
	nonzero := 2
	for _, tc := range []struct {
		name  string
		state toolState
		want  string
	}{
		{"bash", toolState{Status: "completed", Output: "failed test", Metadata: &toolMeta{Exit: &nonzero}}, "Exit 2"},
		{"edit", toolState{Status: "error", Output: "partial", Error: "missing", Metadata: &toolMeta{Diff: "@@ -1 +1 @@\n-before\n+after"}}, ""},
	} {
		p := partPayload{CallID: "c", Tool: tc.name, State: &tc.state}
		a := jsonl.NewAssembler()
		a.FeedLineParts(assistantLine("s", toolUseBlocks(p), time.Now()))
		_, parts := a.FeedLineParts(toolResultLine("s", "/repo", p, time.Now()))
		if len(parts) != 1 || !parts[0].Failed || parts[0].ToolDetail != tc.want || !strings.Contains(parts[0].Content, tc.state.Output) {
			t.Fatal(tc.name, parts)
		}
		if tc.name == "edit" && (len(parts[0].ToolEdits) != 1 || !strings.Contains(parts[0].Content, "missing")) {
			t.Fatal(parts[0])
		}
	}
}

func TestInsertIntoRunningOpenCode(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Text, Delivery string
			Resume         *bool
		}
		if r.URL.Path != "/api/session/s/prompt" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&p) != nil || p.Delivery != "steer" || p.Resume == nil || *p.Resume || p.Text != "update" {
			t.Error("wrong insertion payload")
		}
		_, _ = w.Write([]byte(`{"data":{"sessionID":"s","id":"m","delivery":"steer"}}`))
	}))
	defer srv.Close()
	if err := os.MkdirAll(filepath.Dir(v2ServicePath()), 0700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v2Service{URL: srv.URL})
	if err := os.WriteFile(v2ServicePath(), b, 0600); err != nil {
		t.Fatal(err)
	}
	rt := NewAPIRuntime("true", dir, nil, nil, nil)
	turn := &apiTurn{accepting: true}
	rt.inflight["s"] = turn
	if err := rt.Inject(t.Context(), "s", "update"); err != nil || rt.inflight["s"] != turn {
		t.Fatal("stream replaced or injection failed", err)
	}
	turn.accepting = false
	if rt.CanSteer("s") || rt.Inject(t.Context(), "s", "update") == nil {
		t.Fatal("injected into settled session")
	}
}
