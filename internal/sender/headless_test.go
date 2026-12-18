package sender

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/codexrollout"
)

func TestDrainTailKeepsFinalPartsAfterProtocolResult(t *testing.T) {
	events := make(chan StreamEvent, 2)
	out := make(chan StreamEvent, 2)
	tailCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		// Model a protocol result arriving just before the tailer's next poll.
		time.Sleep(20 * time.Millisecond)
		events <- StreamEvent{Type: "part"}
		events <- StreamEvent{Type: "subprocess.exit"}
		close(events)
	}()

	drainTail(context.Background(), out, events, cancel, time.Second,
		slog.New(slog.NewTextHandler(io.Discard, nil)), "timeout", "session_id", "s1")

	if tailCtx.Err() != nil {
		t.Fatal("tail was cancelled before its completion marker")
	}
	if first, second := (<-out).Type, (<-out).Type; first != "part" || second != "subprocess.exit" {
		t.Fatalf("events = [%s %s], want [part subprocess.exit]", first, second)
	}
}

func TestLogCannotFinishActiveProtocolTurn(t *testing.T) {
	for _, tc := range []struct {
		name, marker, content string
		complete              func([]byte) bool
	}{
		{"claude", `{"type":"system","subtype":"turn_duration"}`, "assistant", isTurnComplete},
		{"codex", `{"type":"event_msg","payload":{"type":"task_complete"}}`, "response_item", codexrollout.IsTurnComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "log.jsonl")
			record := `{"type":"` + tc.content + `"}`
			if err := os.WriteFile(path, []byte(tc.marker+"\n"+record+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{}, 1)
			deltas := make(chan string, 1)
			ch := mergeLoggedTurn(t.Context(), loggedTurnConfig[struct{}, string]{
				backend: tc.name, path: path, tail: tailConfig{poll: time.Millisecond, turnComplete: tc.complete},
				done: done, deltas: deltas, drainWait: time.Second, logger: slog.Default(),
				result: func(_ context.Context, out chan<- StreamEvent, _ struct{}) { out <- StreamEvent{Type: "result"} },
				delta:  func(s string) (string, string, bool) { return "text", s, true },
			})
			expect := func(want string) {
				t.Helper()
				select {
				case ev := <-ch:
					if ev.Type != want {
						t.Fatalf("got %q while waiting for %q", ev.Type, want)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("missing %s", want)
				}
			}
			expect("subprocess.started")
			expect(tc.content)
			deltas <- "still running"
			expect("part.delta")
			done <- struct{}{}
			expect("result")
			appendLines(path, 5*time.Millisecond, record, tc.marker)
			expect(tc.content)
			expect("subprocess.exit")
			if rest := collect(t, ch, time.Second); len(rest) != 0 {
				t.Fatalf("unexpected events %v", types(rest))
			}
		})
	}
}
