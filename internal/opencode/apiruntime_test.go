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

	"github.com/nexustar/usher/internal/backend"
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
	if ch, err := rt.SendWithModel(t.Context(), "s", "blocked", dir, "p/m#high"); err == nil || ch != nil || !strings.Contains(err.Error(), "switch model") {
		t.Fatalf("unexpected send result: %v %v", ch, err)
	}
	if ch, err := rt.SendWithModel(t.Context(), "ignored", "blocked", dir, "p/m#high"); err == nil || ch != nil || !strings.Contains(err.Error(), "p/m#low") || acknowledgements.Load() != 1 {
		t.Fatalf("expected one acknowledged request and a mismatch: calls=%d err=%v", acknowledgements.Load(), err)
	}
}
