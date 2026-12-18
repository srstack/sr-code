package kiro

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

func TestLiveTextAndThoughts(t *testing.T) {
	const script = `IFS= read -r line
update() {
  printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"SESSION","update":{"sessionUpdate":"%s","content":{"type":"text","text":"%s"}}}}\n' "$1" "$2"
}
update agent_message_chunk one
update agent_message_chunk two
update agent_thought_chunk private
update agent_message_chunk last
echo '{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}'
IFS= read -r line`
	for _, id := range []string{"legacy-id", "sess_v3"} {
		t.Run(id, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dir := t.TempDir()
			conn, err := acp.Start(ctx, "sh", []string{"-c", strings.ReplaceAll(script, "SESSION", id)}, dir, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			r := NewRuntime("", dir, 1, nil, nil)
			var got []string
			for ev := range r.runTurn(ctx, &worker{id: id, cwd: dir, conn: conn}, "test", false) {
				switch ev.Type {
				case backend.EventPartDelta:
					var d backend.PartDeltaPayload
					if err := json.Unmarshal(ev.Raw, &d); err != nil {
						t.Fatal(err)
					}
					got = append(got, "delta "+d.Delta)
				case backend.EventPart:
					var p struct {
						Part core.TurnPart `json:"part"`
					}
					if err := json.Unmarshal(ev.Raw, &p); err != nil {
						t.Fatal(err)
					}
					got = append(got, p.Part.Type+" "+p.Part.Content)
				case backend.EventTurnStatus:
					got = append(got, string(ev.Raw))
				case backend.EventError:
					t.Fatal(string(ev.Raw))
				case backend.EventProcessExit:
					got = append(got, "exit")
				}
			}
			want := []string{"delta one", "delta two", "text onetwo", `{"status":"thinking"}`, "delta last", "text last", "exit"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestImageToolCalls(t *testing.T) {
	u := acp.Update{ToolCallID: "i", Title: "Show image", Name: "@srcode/show_image", RawInput: json.RawMessage(`{"file_path":"plot.png"}`)}
	for _, legacy := range []bool{false, true} {
		var asm backend.Assembler = NewAssembler()
		line := kiroToolCallLine("sess_test", u)
		if legacy {
			asm = NewLegacyAssembler()
			line = legacyToolCallLine(u)
		}
		_, part := asm.FeedLine(line)
		if part == nil || !core.IsImageTool(part.ToolName) || part.ToolTarget != "plot.png" {
			t.Fatalf("legacy %t: %+v", legacy, part)
		}
	}
}
