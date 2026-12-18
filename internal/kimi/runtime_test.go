package kimi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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
	path := filepath.Join(t.TempDir(), "session_demo.lock")
	if err := os.WriteFile(path, []byte(`{"pid":123}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitForIdle(ctx, path, 123, exited); err != context.Canceled {
		t.Fatalf("ignored cancellation: %v", err)
	}
	close(exited)
	if err := waitForIdle(t.Context(), path, 123, exited); err == nil {
		t.Fatal("worker exited with a stale lock but turn reported success")
	}
	if err := waitForIdle(t.Context(), path, 456, exited); err != nil {
		t.Fatalf("waited for a different client: %v", err)
	}
}
