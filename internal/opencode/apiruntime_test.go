package opencode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
