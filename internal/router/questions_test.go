package router

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/transcript"
)

type steeringRuntime struct {
	routerStubRuntime
	id, turn, text string
	err            error
}

func (rt *steeringRuntime) Steer(_ context.Context, id, turn, text string) error {
	rt.id, rt.turn, rt.text = id, turn, text
	return rt.err
}

func TestAsyncQuestionLive(t *testing.T) {
	h := hook.New("")
	h.SetAutoApprove("s", true)
	rt := &steeringRuntime{err: errors.New("interrupted")}
	tok := &sendToken{backend: "codex", id: "send"}
	r := &Router{hooks: h, broker: broker.New(), backends: map[string]backend.Backend{"codex": {Runtime: rt}}, activeSend: map[string]*sendToken{"s": tok}}
	asm := transcript.Codex{}.NewAssembler()
	for _, line := range []string{
		`{"type":"response_item","payload":{"type":"function_call","name":"request_user_input_async","call_id":"call_1"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"native","item":{"type":"AgentMessage","id":"call_1","content":[{"type":"Text","text":"Pick?\n- A\n- B"}],"delivery":"async","questions":[{"title":"Pick?","options":["A","B"]},{"title":"Pick?"}]}}}`,
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"{\"accepted\":true}"}}`,
	} {
		var head struct{ Type string }
		if err := json.Unmarshal([]byte(line), &head); err != nil {
			t.Fatal(err)
		}
		r.publishTurn("s", tok, asm, backend.Event{Type: head.Type, Raw: json.RawMessage(line)}, time.Time{})
	}
	ps := h.List()
	if len(ps) != 1 || ps[0].ToolName != "AskUserQuestion" || len(tok.answerParts) != 1 {
		t.Fatalf("prompts: %+v, answer: %v", ps, tok.answerParts)
	}
	var input struct {
		Questions []struct {
			ID      string
			Options []struct{ Label string }
		}
	}
	if json.Unmarshal(ps[0].ToolInput, &input) != nil || len(input.Questions) != 2 || input.Questions[1].ID != "1" || input.Questions[0].Options[1].Label != "B" {
		t.Fatal(string(ps[0].ToolInput))
	}
	answer := hook.Response{Behavior: "allow", Values: map[string][]string{"0": {"B"}, "1": {"custom"}}}
	if err := h.Respond(ps[0].ID, answer); !errors.Is(err, rt.err) || len(h.List()) != 1 {
		t.Fatalf("failed response not retryable: %v", err)
	}
	rt.err = nil
	if err := h.Respond(ps[0].ID, answer); err != nil {
		t.Fatal(err)
	}
	if rt.id != "s" || rt.turn != "native" || rt.text != "Question: Pick?\nAnswer: B\n\nQuestion: Pick?\nAnswer: custom" || len(h.List()) != 0 {
		t.Fatalf("delivery: %+v", rt)
	}
	if err := h.Respond(ps[0].ID, answer); err == nil {
		t.Fatal("duplicate submission")
	}
}

func TestAsyncQuestionAfterTurn(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	r.hooks = hook.New("")
	offer := func() string {
		r.offerQuestion(id, "done", core.TurnPart{QuestionID: "call", Questions: []core.AsyncQuestion{{Title: "Pick?"}}})
		return r.hooks.List()[0].ID
	}
	if err := r.RespondInteraction(offer(), hook.Response{Behavior: "deny"}); err != nil || len(r.hooks.List()) != 0 {
		t.Fatalf("skip %v", err)
	}
	if err := r.RespondInteraction(offer(), hook.Response{Behavior: "allow", Answers: map[string]string{"Pick?": "A"}}); err != nil {
		t.Fatal(err)
	}
	next := rt.next(t)
	defer close(next.out)
	if next.text != "Question: Pick?\nAnswer: A" {
		t.Fatal(next.text)
	}
}

func TestAsyncQuestionSuperseded(t *testing.T) {
	r, rt := newHeldRouter(t)
	r.hooks = hook.New("")
	r.offerQuestion("abc12345", "done", core.TurnPart{QuestionID: "call", Questions: []core.AsyncQuestion{{Title: "Pick?"}}})
	if _, err := r.Submit("abc12345", "new", "", ""); err != nil {
		t.Fatal(err)
	}
	close(rt.next(t).out)
	if len(r.hooks.List()) != 0 {
		t.Fatal("stale prompt")
	}
}
