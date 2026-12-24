package kimi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

// Kimi returns literal model aliases and uses "thinking" as the option ID.
// Confirm each selection before sending, then produce one committed answer
// from the two streamed chunks.
func TestSelectionAndStream(t *testing.T) {
	const script = `#!/bin/sh
test "$1" = acp || exit 1
model="demo/base"
effort=low
i=0
while IFS= read -r line; do
  i=$((i+1))
  case "$line" in
    *'"configId":"model"'*'"value":"demo/fast"'*) model=demo/fast ;;
    *'"configId":"thinking"'*'"value":"max"'*) effort=max ;;
    *session/prompt*)
        test "$model:$effort" = "demo/fast:max" || exit 2
        for text in one two; do
            printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session_test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s"}}}}\n' "$text"
        done ;;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"session_test","configOptions":[{"id":"model","currentValue":"%s","options":[{"value":"demo/base"},{"value":"demo/fast"}]},{"id":"thinking","currentValue":"%s","options":[{"value":"low"},{"value":"max"}]}]}}\n' "$i" "$model" "$effort"
done
`
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "kimi")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewRuntime(bin, nil, 2, nil)
	defer r.Shutdown()
	id, ch, err := r.Start(ctx, backend.StartRequest{Cwd: dir, Prompt: "hello", Model: "demo/fast#max"})
	if err != nil {
		t.Fatal(err)
	}
	var deltas, answers []string
	for ev := range ch {
		switch ev.Type {
		case backend.EventError:
			t.Fatalf("prompt failed: %s", ev.Raw)
		case backend.EventPartDelta:
			var delta backend.PartDeltaPayload
			if err := json.Unmarshal(ev.Raw, &delta); err != nil {
				t.Fatal(err)
			}
			deltas = append(deltas, delta.Delta)
		case backend.EventPart:
			var part struct{ Part core.TurnPart }
			if err := json.Unmarshal(ev.Raw, &part); err != nil {
				t.Fatal(err)
			}
			answers = append(answers, part.Part.Content)
		}
	}
	if !reflect.DeepEqual(deltas, []string{"one", "two"}) || !reflect.DeepEqual(answers, []string{"onetwo"}) {
		t.Fatalf("deltas %v, answers %v", deltas, answers)
	}
	if ch, err := r.SendWithModel(ctx, id, "invalid", dir, "demo/fast#medium"); err == nil || ch != nil || r.Has(id) {
		t.Fatal("invalid effort must not dispatch a turn or retain a busy slot")
	}
}

func TestWaitForIdleStopsAtWorkerBoundary(t *testing.T) {
	home := t.TempDir()
	const id = "session_demo"
	path := filepath.Join(home, "locks", "sessions", id+".lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"pid":123}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := waitForIdle(ctx, home, id, 123, exited, time.Now()); err != context.Canceled {
		t.Fatalf("ignored cancellation: %v", err)
	}
	close(exited)
	if _, err := waitForIdle(t.Context(), home, id, 123, exited, time.Now()); err == nil {
		t.Fatal("worker exited with a stale lock but turn reported success")
	}
	if _, err := waitForIdle(t.Context(), home, id, 456, exited, time.Now()); err != nil {
		t.Fatalf("waited for a different client: %v", err)
	}
}

func TestBackgroundOnly(t *testing.T) {
	const end = `{"type":"turn.ended","time":1100,"agentId":"main","reason":"completed","continuation":"background"}` + "\n"
	const done = `{"type":"prompt.completed","time":1101,"agentId":"main","reason":"completed"}` + "\n"
	path := filepath.Join(t.TempDir(), "wire.jsonl")
	for _, tc := range []struct {
		name, wire string
		want       bool
	}{
		{"background", end + done, true},
		{"pending", end, false},
		{"prompt alone", done, false},
		{"chained", strings.Replace(end, "background", "turn", 1) + done, false},
		{"ordinary", strings.Replace(end, "background", "none", 1) + done, false},
		{"cancelled", end + strings.Replace(done, "completed\"}", "cancelled\"}", 1), false},
		{"next turn", end + done + `{"type":"turn.prompt","time":1200}`, false},
		{"task finishing", end + done + `{"type":"task.terminated","time":1200}`, false},
		{"partial", end + done + `{"type":`, false},
		{"another agent", strings.ReplaceAll(end+done, "main", "child"), false},
		{"previous prompt", strings.ReplaceAll(end+done, "110", "90"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.wire), 0600); err != nil {
				t.Fatal(err)
			}
			if got := backgroundOnly(path, time.UnixMilli(1000)); got != tc.want {
				t.Fatalf("backgroundOnly=%v", got)
			}
		})
	}
}

func TestForegroundCompletesWithBackgroundLock(t *testing.T) {
	home := t.TempDir()
	const id = "session_demo"
	wire := filepath.Join(home, "sessions", "wd_demo", id, "agents", "main", "wire.jsonl")
	lock := filepath.Join(home, "locks", "sessions", id+".lock")
	for path, body := range map[string]string{lock: `{"pid":123}`, wire: `{"type":"turn.ended","time":1100,"reason":"completed","continuation":"background"}
{"type":"prompt.completed","time":1101,"reason":"completed"}
`} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if bg, err := waitForIdle(ctx, home, id, 123, make(chan struct{}), time.UnixMilli(1000)); err != nil || !bg {
		t.Fatalf("background=%v err=%v", bg, err)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("worker's lock removed")
	}
}

func TestNegotiatedSteerWhilePromptIsOpen(t *testing.T) {
	const script = `#!/bin/sh
i=0
while IFS= read -r line; do
 i=$((i+1))
 case "$line" in
  *initialize*) result='{"_meta":{"steering":{"supported":true}}}' ;;
  *session/new*) result='{"sessionId":"session_test"}' ;;
  *session/prompt*) turn=$i; printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session_test","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ready"}}}}';continue ;;
  *_session/steering*inject*) result='{"outcome":"injected"}' ;;
  *_session/steering*) result='{"outcome":"promptRequired"}' ;;
  *) result='{}' ;;
 esac
 printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$i" "$result"
 case "$result" in
  *injected*) printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$turn" ;;
 esac
done
`
	dir := t.TempDir()
	bin := filepath.Join(dir, "kimi")
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(bin, nil, 2, nil)
	defer rt.Shutdown()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	id, ch, err := rt.Start(ctx, backend.StartRequest{Cwd: dir, Prompt: "start"})
	if err != nil {
		t.Fatal(err)
	}
	injected := false
	for ev := range ch {
		if ev.Type == backend.EventPartDelta {
			if !rt.CanSteer(id) {
				t.Fatal("steering capability missing")
			}
			if err := rt.Inject(ctx, id, "late"); err == nil {
				t.Fatal("promptRequired must preserve draft")
			}
			if err := rt.Inject(ctx, id, "inject"); err != nil {
				t.Fatal(err)
			}
			injected = true
		}
	}
	if !injected || rt.CanSteer(id) {
		t.Fatal("incorrect steering lifecycle")
	}
}
