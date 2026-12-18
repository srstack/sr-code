package router

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/agy"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/dsh"
	"github.com/nexustar/usher/internal/kimi"
	"github.com/nexustar/usher/internal/kiro"
	"github.com/nexustar/usher/internal/transcript"
)

// Exercise the actual worker lifecycle across turn contexts. No CLI or
// credentials are needed. Hold the first RPC until the queue is populated.
func TestACPQueueAcrossSessionSwitch(t *testing.T) {
	const child = `#!/bin/sh
echo start >> calls
i=0
while IFS= read -r line; do
    i=$((i+1))
    result='{"configOptions":[{"id":"model","currentValue":"fake"},{"id":"thought_level","currentValue":"low"}]}'
    case "$line" in
        *session/prompt*)
            case "$line" in
                *'"text":"first"'*)
                    echo first >> calls
                    while [ ! -f ready ]; do sleep 0.01; done ;;
                *'"text":"second"'*)
                    echo second >> calls
                    echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"SESSION","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"partial"}}}}'
                    printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"failed after output"}}\n' "$i"
                    continue ;;
                *'"text":"reject"'*)
                    echo reject >> calls
                    printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"busy"}}\n' "$i"
                    continue ;;
                *) echo unexpected >> calls ;;
            esac
            result='{"stopReason":"end_turn"}' ;;
    esac
    printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$i" "$result"
done
`
	for _, name := range []string{"dsh", "kimi", "kiro", "kiro-legacy", "agy"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := filepath.Join(dir, "agent")
			id := "11111111-2222-3333-4444-555555555555"
			var b backend.Backend
			switch name {
			case "dsh":
				b = backend.Backend{Runtime: dsh.NewRuntime(cmd, nil, nil), Transcript: dsh.Transcript{}}
			case "kimi":
				id = "session_" + id
				b = backend.Backend{Runtime: kimi.NewRuntime(cmd, nil, 2, nil), Transcript: kimi.Transcript{}}
			case "kiro", "kiro-legacy":
				b = backend.Backend{Runtime: kiro.NewRuntime(cmd, dir, 2, nil, nil), Transcript: kiro.LegacyTranscript{}}
				if name == "kiro" {
					id = "sess_queue"
					b.Transcript = kiro.Transcript{}
				}
			case "agy":
				b = backend.Backend{Runtime: agy.NewRuntime(cmd, dir, 2, nil, nil), Transcript: transcript.Claude{}}
			}
			t.Cleanup(b.Runtime.Shutdown)
			if err := os.WriteFile(cmd, []byte(strings.ReplaceAll(child, "SESSION", id)), 0o700); err != nil {
				t.Fatal(err)
			}
			r := newQueueTestRouter(t)
			r.runTurn = nil
			r.backends[name] = b
			// Simulate a new conversation whose log is not yet discoverable.
			r.creating[id] = core.Session{ID: id, Backend: name, Cwd: dir}
			_, leave := r.SubscribeSession(id)
			for i, prompt := range []string{"first", "second", "reject", "tail"} {
				if queued, err := r.Submit(id, prompt, "", ""); err != nil || queued != (i > 0) {
					t.Fatalf("submit %q: queued=%t, err=%v", prompt, queued, err)
				}
			}
			leave()
			if s := r.SendState(id); s.ActivePrompt != "first" || len(s.Queue) != 3 || len(r.SendState("abc12345").Queue) != 0 {
				t.Fatalf("state after leaving: %+v", s)
			}
			if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			events, unsub := r.SubscribeSession(id)
			defer unsub()
			timeout := time.After(5 * time.Second)
			for r.SendState(id).Active != "" {
				select {
				case <-events:
				case <-timeout:
					t.Fatalf("queue stuck: %+v", r.SendState(id))
				}
			}
			// "second" failed after producing output and must not replay.
			// "reject" failed before any output and must wait for the user.
			s := r.SendState(id)
			if !s.Paused || s.ActivePrompt != "" || len(s.Queue) != 2 || s.Queue[0].Text != "reject" || !s.Queue[0].Unconfirmed || s.Queue[1].Text != "tail" {
				t.Fatalf("lost rejected prompt or advanced past it: %+v", s)
			}
			if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != "start\nfirst\nsecond\nreject\n" {
				t.Fatalf("expected a single worker and ordered prompts, got %q (%v)", calls, err)
			}
		})
	}
}
