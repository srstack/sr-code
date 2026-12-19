package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/hook"
)

func TestWorkerInteractions(t *testing.T) {
	// Exercise a real stdio exchange. DSH sends only a toolCallId, Kimi
	// can send a form or several choices with identical ACP kinds.
	script := `IFS= read -r init
printf '%s\n' "$init" > log
printf '%s\n' '{"id":1,"result":{}}'
IFS= read -r prompt
printf '%s\n' '{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"ref","title":"Shell","rawInput":{"command":"make test"}}}}'
printf '%s\n' '{"id":"p","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"ref"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}'
IFS= read -r reply
printf '%s\n' "$reply" >> log
printf '%s\n' '{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"color","name":"ask_user_question","content":[{"type":"content","content":{"text":"Pick a color"}}]}}}'
printf '%s\n' '{"id":"q","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"color"},"options":[{"optionId":"q0_opt_0","name":"Red","kind":"allow_once"},{"optionId":"q0_opt_1","name":"Blue","kind":"allow_once"}]}}'
IFS= read -r reply
printf '%s\n' "$reply" >> log
printf '%s\n' '{"id":"form","method":"elicitation/create","params":{"sessionId":"s","mode":"form","message":"Choose","requestedSchema":{"required":["q0","q1"],"properties":{"q0":{"type":"string","title":"Same","oneOf":[{"const":"x","title":"X"}]},"q1":{"type":"array","title":"Same","items":{"anyOf":[{"const":"a, b","title":"Both"},{"const":"c","title":"Third"}]}}}}}}'
IFS= read -r reply
printf '%s\n' "$reply" >> log
printf '%s\n' '{"id":2,"result":{"stopReason":"end_turn"}}'
IFS= read -r eof
`
	dir := t.TempDir()
	h := hook.New("")
	ch, unsubscribe := h.SubscribePending()
	defer unsubscribe()
	c, err := StartWorker("sh", []string{"-c", script}, dir, h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.StreamPrompt(ctx, "s", "go", func(Update) {}); done <- err }()
	next := func() hook.Pending {
		t.Helper()
		select {
		case p := <-ch:
			return p
		case <-ctx.Done():
			t.Fatal("missing prompt")
			return hook.Pending{}
		}
	}
	p := next()
	if p.ToolName != "Shell" || !strings.Contains(string(p.ToolInput), "make test") {
		t.Fatalf("incomplete tool: %+v", p)
	}
	h.SetAutoApprove("s", true)
	if err := h.Respond(p.ID, hook.Response{Behavior: "deny"}); err != nil {
		t.Fatal(err)
	}
	p = next()
	if p.ToolName != "AskUserQuestion" || len(p.Options) != 2 || !strings.Contains(string(p.ToolInput), "Pick a color") {
		t.Fatalf("missing choices: %+v", p)
	}
	if err := h.Respond(p.ID, hook.Response{Behavior: "allow"}); err == nil {
		t.Fatal("accepted bare approval for a question")
	}
	if err := h.Respond(p.ID, hook.Response{Behavior: "allow", OptionID: "q0_opt_1"}); err != nil {
		t.Fatal(err)
	}
	p = next()
	if p.ToolName != "AskUserQuestion" || !strings.Contains(string(p.ToolInput), `"multiSelect":true`) {
		t.Fatalf("bad form: %s", p.ToolInput)
	}
	if err := h.Respond(p.ID, hook.Response{Behavior: "allow", Values: map[string][]string{"q0": {"x"}, "q1": {"a, b", "c"}}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"elicitation":{"form":{}}`, `"optionId":"no"`, `"optionId":"q0_opt_1"`, `"content":{"q0":"x","q1":["a, b","c"]}`} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("missing %s in %s", want, log)
		}
	}
}

func TestNoApprovalFallback(t *testing.T) {
	h := hook.New("")
	var p PermissionParams
	if err := json.Unmarshal([]byte(`{"toolCall":{"title":"Run"},"options":[{"optionId":"allow","kind":"allow_once"}]}`), &p); err != nil {
		t.Fatal(err)
	}
	ch, unsubscribe := h.SubscribePending()
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() { done <- p.choose(ctx, h, hook.Event{SessionID: "s"}, Update{}) }()
	select {
	case req := <-ch:
		if err := h.Respond(req.ID, hook.Response{Behavior: "deny"}); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("missing approval")
	}
	if got := <-done; got != "" {
		t.Fatalf("deny selected %q", got)
	}
}

func TestCancelWithdrawsApproval(t *testing.T) {
	script := `IFS= read -r prompt
printf '%s\n' '{"method":"session/request_permission","id":7,"params":{"sessionId":"s","toolCall":{"title":"Run"},"options":[{"optionId":"yes","kind":"allow_once"}]}}'
IFS= read -r cancel
IFS= read -r reply
case "$reply" in
 *'"outcome":"cancelled"'*) printf '%s\n' '{"id":1,"result":{"stopReason":"cancelled"}}' ;;
 *) printf '%s\n' '{"id":1,"error":{"code":-1,"message":"expected cancellation"}}' ;;
esac
IFS= read -r eof
`
	h := hook.New("")
	pending, stop := h.SubscribePending()
	defer stop()
	c, err := StartWorker("sh", []string{"-c", script}, t.TempDir(), h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.StreamPrompt(ctx, "s", "hi", func(Update) {}); done <- err }()
	select {
	case <-pending:
	case <-ctx.Done():
		t.Fatal("no approval")
	}
	if err := c.Cancel(ctx, "s"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(h.List()) != 0 {
		t.Fatal("approval survived cancellation")
	}
}

func TestBackgroundApprovalAfterPrompt(t *testing.T) {
	// Use a second RPC as a barrier so requests arrive strictly after
	// StreamPromptUntil has detached the foreground handler.
	script := `IFS= read -r prompt
echo '{"id":1,"result":{"stopReason":"end_turn"}}'
IFS= read -r barrier
echo '{"id":"wrong","method":"session/request_permission","params":{"sessionId":"other","toolCall":{"title":"Other"}}}'
IFS= read -r reply
case "$reply" in *'"outcome":"cancelled"'*) ;; *) exit 1 ;; esac
echo '{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"late","title":"Shell","rawInput":{"command":"echo finished"}}}}'
echo '{"id":"late","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"late"},"options":[{"optionId":"yes","kind":"allow_once"}]}}'
IFS= read -r reply
case "$reply" in *'"optionId":"yes"'*) ;; *) exit 2 ;; esac
echo '{"id":2,"result":{}}'
IFS= read -r eof
`
	h := hook.New("")
	pending, unsubscribe := h.SubscribePending()
	defer unsubscribe()
	c, err := StartWorker("sh", []string{"-c", script}, t.TempDir(), h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	foreground, end := context.WithCancel(ctx)
	_, err = c.StreamPromptUntil(foreground, "s", "go", func(Update) {}, func(context.Context) error {
		c.SetBackgroundInteractions("s", true)
		return nil
	})
	end()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, "barrier", nil)
		done <- err
	}()
	select {
	case p := <-pending:
		if p.SessionID != "s" || p.ToolName != "Shell" || !strings.Contains(string(p.ToolInput), "echo finished") {
			t.Fatalf("wrong approval: %+v", p)
		}
		if err := h.Respond(p.ID, hook.Response{Behavior: "allow"}); err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("missing approval: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
