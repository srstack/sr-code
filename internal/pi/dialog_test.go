package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/hook"
)

func TestExtensionDialogs(t *testing.T) {
	for _, tt := range []struct{ method, answer, want string }{
		{"select", "A, B", `"value":"A, B"`},
		{"confirm", "No", `"confirmed":false`},
		{"input", "free", `"value":"free"`},
		{"editor", "a\nb", `"value":"a\nb"`},
		{"select", "", `"cancelled":true`},
	} {
		t.Run(tt.method, func(t *testing.T) {
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer read.Close()
			defer write.Close()
			r := &Runtime{hooks: hook.New("")}
			r.hooks.SetAutoApprove("s", true)
			ch, stop := r.hooks.SubscribePending()
			defer stop()
			raw, _ := json.Marshal(extensionUIRequest{ID: "q", Method: tt.method, Title: "Choose", Options: []string{"Red", "A, B"}})
			go r.handleExtensionUI(t.Context(), "s", &worker{c: &client{in: write}}, raw)
			select {
			case p := <-ch:
				if p.ToolName != "AskUserQuestion" {
					t.Fatalf("%+v", p)
				}
				resp := hook.Response{Behavior: "allow", Values: map[string][]string{"q": {tt.answer}}}
				if tt.answer == "" {
					resp.Behavior = "deny"
				}
				if err := r.hooks.Respond(p.ID, resp); err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("question missing")
			}
			_ = read.SetReadDeadline(time.Now().Add(time.Second))
			var result map[string]any
			if err := json.NewDecoder(read).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if result["type"] != "extension_ui_response" || result["id"] != "q" {
				t.Fatal(result)
			}
			delete(result, "type")
			delete(result, "id")
			b, _ := json.Marshal(result)
			if string(b) != "{"+tt.want+"}" {
				t.Fatalf("reply %s", b)
			}
		})
	}
}

func TestDialogBeforePromptAcknowledgement(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-pi")
	const script = `#!/bin/sh
IFS= read -r prompt
echo '{"type":"extension_ui_request","method":"select","id":"ask","title":"Pick","options":["A","B"]}'
IFS= read -r answer
case "$answer" in
  *'"value":"B"'*) echo '{"type":"response","id":"1","success":true}' ;;
  *) exit 1 ;;
esac
echo '{"type":"agent_settled"}'
IFS= read -r stop
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c, err := startClient(bin, dir, "", dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.stop()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	h := hook.New("")
	ch, unsub := h.SubscribePending()
	defer unsub()
	r := &Runtime{hooks: h, workers: map[string]*worker{"s": {c: c, cwd: dir}}}
	done := make(chan error, 1)
	go func() {
		out, err := r.Send(ctx, "s", "choose", dir)
		if err == nil {
			for range out {
			}
		}
		done <- err
	}()
	select {
	case q := <-ch:
		if err := h.Respond(q.ID, hook.Response{Behavior: "allow", Answers: map[string]string{"Pick": "B"}}); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("extension dialog blocked by prompt")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPiSteerChecksNativeState(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	c := &client{in: writer, pending: map[string]chan rpcResponse{}}
	r := &Runtime{workers: map[string]*worker{"s": {busy: true, streaming: true, c: c}}}
	decoder := json.NewDecoder(reader)
	_ = reader.SetReadDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	resp := func(kind, data string) {
		var req struct{ ID, Type, Message string }
		if err := decoder.Decode(&req); err != nil || req.Type != kind || kind == "steer" && req.Message != "update" {
			t.Fatal(req, err)
		}
		c.mu.Lock()
		ch := c.pending[req.ID]
		delete(c.pending, req.ID)
		c.mu.Unlock()
		ch <- rpcResponse{Success: true, Data: json.RawMessage(data)}
	}
	done := make(chan error, 1)
	go func() { done <- r.Inject(ctx, "s", "update") }()
	resp("get_state", `{"sessionId":"s","isStreaming":true}`)
	resp("steer", `{}`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	go func() { done <- r.Inject(ctx, "s", "update") }()
	resp("get_state", `{"sessionId":"s","isStreaming":false}`)
	if err := <-done; err == nil {
		t.Fatal("accepted insertion after turn ended")
	}
}
