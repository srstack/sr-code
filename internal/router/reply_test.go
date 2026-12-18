package router

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/dsh"
	"github.com/nexustar/usher/internal/kimi"
	"github.com/nexustar/usher/internal/kiro"
	"github.com/nexustar/usher/internal/pi"
	"github.com/nexustar/usher/internal/transcript"
)

func TestReplySnapshotAcrossBackends(t *testing.T) {
	const claude = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"first"}]}}`
	const codex = `{"type":"event_msg","payload":{"type":"agent_message","message":"first"}}`
	const piLine = `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"first"}]}}`
	const part = `{"role":"assistant","part":{"type":"text","content":"first"}}`
	for _, tt := range []struct {
		name      string
		asm       backend.Assembler
		kind, raw string
	}{
		{"claude", transcript.Claude{}.NewAssembler(), "assistant", claude},
		{"codex", transcript.Codex{}.NewAssembler(), "event_msg", codex},
		{"opencode2", transcript.Claude{}.NewAssembler(), "assistant", claude},
		{"agy", transcript.Claude{}.NewAssembler(), "assistant", claude},
		{"pi", pi.NewAssembler(), "message", piLine},
		{"kiro", kiro.Transcript{}.NewAssembler(), backend.EventPart, part},
		{"kiro-legacy", kiro.LegacyTranscript{}.NewAssembler(), backend.EventPart, part},
		{"dsh", dsh.Transcript{}.NewAssembler(), backend.EventPart, part},
		{"kimi", kimi.Transcript{}.NewAssembler(), backend.EventPart, part},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tok := &sendToken{id: "turn", backend: tt.name}
			r := &Router{broker: broker.New(), activeSend: map[string]*sendToken{"s": tok}}
			emit := func(ev backend.Event) { r.publishTurn("s", tok, tt.asm, ev, time.Time{}) }
			emit(backend.ThinkingStatus())
			if tt.name != "dsh" {
				emit(backend.TextDelta("first"))
			}
			// Protocol deltas can be ahead of the corresponding log lines.
			ahead := tt.name == "claude" || tt.name == "codex" || tt.name == "pi"
			if ahead {
				emit(backend.TextDelta("second"))
			}
			emit(backend.Event{Type: tt.kind, Raw: json.RawMessage(tt.raw)})
			want := ""
			if tt.name != "dsh" {
				want = "second"
				if !ahead {
					emit(backend.TextDelta(want))
				}
			}
			emit(backend.Event{Type: backend.EventPart, Raw: json.RawMessage(`{"role":"assistant","part":{"type":"tool","content":"tool output"}}`)})
			_, leave, s := r.SubscribeWithState("s")
			leave()
			if !reflect.DeepEqual(s.AnswerParts, []string{"first"}) || s.Preview != want {
				t.Fatalf("reconnect snapshot = %+v", s)
			}
			if q := r.SendState("s"); q.AnswerParts != nil || q.Preview != "" {
				t.Fatal("reply leaked into the queue API")
			}
		})
	}
}
