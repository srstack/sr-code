package router

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/sessionmeta"
	"github.com/nexustar/usher/internal/transcript"
)

func TestUnreadTerminalEvents(t *testing.T) {
	const id = "abc12345"
	r := newQueueTestRouter(t)
	r.meta = sessionmeta.New("", 0)
	for _, tc := range []struct {
		name            string
		stopped, failed bool
		raw             string
		want            bool
	}{
		{"success", false, false, `{"code":0}`, true},
		{"cancel", true, false, `{}`, false},
		{"error", false, true, `{"code":0}`, false},
		{"failure", false, false, `{"code":1}`, false},
		{"local command", false, false, `{"reason":"local_command"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := &sendToken{stopping: tc.stopped}
			a := transcript.Claude{}.NewAssembler()
			r.publishTurn(id, tok, a, backend.Event{Type: backend.EventPart, Raw: json.RawMessage(`{"role":"assistant","part":{"type":"text","content":"reply"}}`)}, time.Time{})
			if r.UnreadAt(id) != "" {
				t.Fatal("mid-turn reply marked unread")
			}
			if tc.failed {
				r.publishTurn(id, tok, a, backend.Event{Type: backend.EventError, Raw: json.RawMessage(`{"message":"failed"}`)}, time.Time{})
			}
			r.publishTurn(id, tok, a, backend.Event{Type: backend.EventProcessExit, Raw: json.RawMessage(tc.raw)}, time.Time{})
			stamp := r.UnreadAt(id)
			if (stamp != "") != tc.want {
				t.Fatalf("unexpected receipt %q", stamp)
			}
			r.MarkRead(id, stamp)
		})
	}
}

func TestEmptyExitDoesNotMarkUnread(t *testing.T) {
	const id = "abc12345"
	r := newQueueTestRouter(t)
	r.meta = sessionmeta.New("", 0)
	r.publishTurn(id, &sendToken{}, transcript.Claude{}.NewAssembler(), backend.Event{
		Type: backend.EventProcessExit, Raw: json.RawMessage(`{"code":0}`),
	}, time.Now())
	if r.UnreadAt(id) != "" {
		t.Fatal("exit without an assistant reply marked unread")
	}
}

func TestUnreadForeignCompletion(t *testing.T) {
	const id = "abc12345"
	r := newQueueTestRouter(t)
	r.meta = sessionmeta.New("", 0)
	r.scanForeignTurns()
	path, _ := r.discovery.Path(id)
	appendFile(t, path, foreignTurn)
	r.scanForeignTurns()
	if r.UnreadAt(id) != "" {
		t.Fatal("history or unfinished turn marked unread")
	}
	appendFile(t, path, `{"type":"system","subtype":"turn_duration"}`+"\n")
	r.scanForeignTurns()
	if r.UnreadAt(id) == "" {
		t.Fatal("missed foreign answer")
	}
}
