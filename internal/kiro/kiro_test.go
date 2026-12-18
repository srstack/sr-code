package kiro

import (
	"encoding/json"
	"testing"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
)

func TestLiveTextAndThoughts(t *testing.T) {
	for _, id := range []string{"legacy-id", "sess_v3"} {
		u := acp.Update{SessionUpdate: "agent_thought_chunk", RawContent: json.RawMessage(`{"type":"text","text":"private"}`)}
		if ev := translateUpdate(id, u); ev == nil || ev.Type != backend.EventTurnStatus || string(ev.Raw) != `{"status":"thinking"}` {
			t.Fatalf("%s thought = %+v", id, ev)
		}
		u.SessionUpdate, u.RawContent = "agent_message_chunk", json.RawMessage(`{"type":"text","text":"answer"}`)
		if ev := translateUpdate(id, u); ev == nil || ev.Type != backend.EventPartDelta || string(ev.Raw) != `{"delta":"answer"}` {
			t.Fatalf("%s reply = %+v", id, ev)
		}
	}
}
