package kimi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/hook"
)

type testWeb string

func (w testWeb) Ready() bool        { return true }
func (w testWeb) ChildURL() string   { return string(w) }
func (w testWeb) StartQuery() string { return "#token=test%2Bvalue" }

func TestKimiTaskContinuationAndWebImport(t *testing.T) {
	// A task notification can start another turn after the prompt RPC
	// returns. Force a permission round trip while it still owns the lock.
	const script = `#!/bin/sh
set -eu
read -r init
echo '{"id":1,"result":{}}'
read -r new
echo '{"id":2,"result":{"sessionId":"session_demo"}}'
read -r prompt
lock="$KIMI_CODE_HOME/locks/sessions/session_demo.lock"
printf '{"pid":%d}' "$$" > "$lock"
echo '{"id":3,"result":{"stopReason":"end_turn"}}'
sleep 0.1
echo '{"id":"p","method":"session/request_permission","params":{"sessionId":"session_demo","toolCall":{"toolCallId":"tool","title":"Shell"},"options":[{"optionId":"yes","kind":"allow_once"}]}}'
read -r reply
case "$reply" in *'"optionId":"yes"'*) ;; *) exit 2 ;; esac
echo '{"method":"session/update","params":{"sessionId":"session_demo","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"task done"}}}}'
rm "$lock"
read -r follow
echo '{"id":4,"result":{"stopReason":"end_turn"}}'
read -r close
echo '{"id":5,"result":{}}'
`
	dir := t.TempDir()
	t.Setenv("KIMI_CODE_HOME", dir)
	locks := filepath.Join(dir, "locks", "sessions")
	if err := os.MkdirAll(locks, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "kimi")
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var imports atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		imports.Add(1)
		if req.Method != "POST" || req.URL.Path != "/api/v1/sessions:import" || req.Header.Get("Authorization") != "Bearer test+value" {
			t.Error("unexpected Kimi Web request")
		}
		if _, err := os.Stat(filepath.Join(locks, "session_demo.lock")); !os.IsNotExist(err) {
			t.Error("import raced active writer")
		}
		var body struct {
			IDs    []string
			Target string
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil || !reflect.DeepEqual(body.IDs, []string{"session_demo"}) || body.Target != "cli" {
			t.Errorf("unexpected import %+v", body)
		}
		fmt.Fprint(w, `{"data":{"results":[{"id":"session_demo","ok":true}]}}`)
	}))
	defer srv.Close()
	h := hook.New("")
	pending, unsub := h.SubscribePending()
	defer unsub()
	r := NewRuntime(bin, h, 1, nil)
	r.Web = testWeb(srv.URL)
	defer r.Shutdown()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id, ch, err := r.Start(ctx, backend.StartRequest{Cwd: dir, Prompt: "start"})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var exits int
	for ev := range ch {
		switch ev.Type {
		case backend.EventError:
			t.Fatalf("turn error: %s", ev.Raw)
		case backend.EventPartDelta:
			var delta backend.PartDeltaPayload
			if err := json.Unmarshal(ev.Raw, &delta); err != nil {
				t.Fatal(err)
			}
			text += delta.Delta
		case backend.EventProcessExit:
			exits++
			if text != "task done" {
				t.Fatal("exit before task completion")
			}
		case backend.EventProcessStarted:
			select {
			case p := <-pending:
				if !r.Has(id) || imports.Load() != 0 {
					t.Fatal("turn released early")
				}
				if err := h.Respond(p.ID, hook.Response{Behavior: "allow"}); err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("lost permission request after RPC")
			}
		}
	}
	if exits != 1 || r.Has(id) || imports.Load() != 1 {
		t.Fatalf("exits=%d imports=%d", exits, imports.Load())
	}
	follow, err := r.Send(ctx, id, "follow", dir)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range follow {
		if ev.Type == backend.EventError {
			t.Fatalf("follow-up: %s", ev.Raw)
		}
	}
	if imports.Load() != 1 {
		t.Fatal("reimported an existing conversation")
	}
}

func TestWebImportRejectsFailedItem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, `{"data":{"results":[{"id":"session_demo","ok":false}]}}`)
	}))
	defer srv.Close()
	if err := importSession(t.Context(), testWeb(srv.URL), "session_demo"); err == nil {
		t.Fatal("HTTP success alone cannot confirm import")
	}
}
