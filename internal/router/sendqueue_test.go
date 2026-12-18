package router

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
)

type heldTurn struct {
	ctx         context.Context
	text, model string
	out         chan backend.Event
}

type heldRuntime struct {
	routerStubRuntime
	turns     chan heldTurn
	interrupt func() error
	start     func(string) error
}

func (rt *heldRuntime) Send(ctx context.Context, id, prompt, cwd string) (<-chan backend.Event, error) {
	return rt.SendWithModel(ctx, id, prompt, cwd, "")
}

func (rt *heldRuntime) SendWithModel(ctx context.Context, id, prompt, cwd, model string) (<-chan backend.Event, error) {
	if rt.start != nil {
		if err := rt.start(prompt); err != nil {
			return nil, err
		}
	}
	out := make(chan backend.Event)
	rt.turns <- heldTurn{ctx, prompt, model, out}
	return out, nil
}

func (rt *heldRuntime) Interrupt(string) error { return rt.interrupt() }

func (rt *heldRuntime) next(t *testing.T) heldTurn {
	t.Helper()
	select {
	case turn := <-rt.turns:
		return turn
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not start")
		return heldTurn{}
	}
}

func newHeldRouter(t *testing.T) (*Router, *heldRuntime) {
	r := newQueueTestRouter(t)
	r.runTurn = nil
	rt := &heldRuntime{turns: make(chan heldTurn, 4)}
	be := r.backends["claude"]
	be.Runtime = rt
	r.backends["claude"] = be
	return r, rt
}

func TestStopPausesFIFOAndGuardsNextTurn(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	events, unsub := r.SubscribeSession(id)
	defer unsub()
	for i, model := range []string{"first", "remove", "keep", "last"} {
		if queued, err := r.Submit(id, "same", model, ""); err != nil || queued != (i > 0) {
			t.Fatalf("submit %d: queued=%t, err=%v", i, queued, err)
		}
	}
	first := rt.next(t)
	s := r.SendState(id)
	if s.Active == "" || len(s.Queue) != 3 || s.Paused {
		t.Fatalf("before stop: %+v", s)
	}
	// The stream may close while the interrupt RPC is still running. Do
	// not release ownership or start a successor until both have finished.
	ack := make(chan struct{})
	rt.interrupt = func() error {
		close(first.out)
		<-ack
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- r.StopTurn(id, s.Active) }()
	<-first.out
	if _, err := r.Submit(id, "too soon", "", s.Active); !errors.Is(err, ErrStopping) {
		t.Fatalf("submit during stop: %v", err)
	}
	if err := r.StopTurn(id, s.Active); !errors.Is(err, ErrStopping) {
		t.Fatalf("double stop: %v", err)
	}
	close(ack)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := r.Submit(id, "late", "", s.Active); !errors.Is(err, ErrTurnChanged) {
		t.Fatalf("late submit: %v", err)
	}
	paused := r.SendState(id)
	if !paused.Paused || paused.Active != "" || paused.Stopping || paused.Revision <= s.Revision || len(paused.Queue) != 3 {
		t.Fatalf("after stop: %+v", paused)
	}
	exits := 0
	for len(events) > 0 {
		if (<-events).Type == backend.EventProcessExit {
			exits++
		}
	}
	if exits != 1 {
		t.Fatalf("silent stream ended with %d exits", exits)
	}
	if err := r.RemoveQueued(id, s.Queue[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := r.ResumeQueue(id, s.Queue[0].ID); !errors.Is(err, ErrQueueChanged) {
		t.Fatalf("resumed stale queue: %v", err)
	}
	if err := r.ResumeQueue(id, s.Queue[1].ID); err != nil {
		t.Fatal(err)
	}
	second := rt.next(t)
	if second.model != "keep" || r.SendState(id).Active != s.Queue[1].ID {
		t.Fatal("wrong queue head")
	}
	if err := r.StopTurn(id, s.Active); !errors.Is(err, ErrTurnChanged) {
		t.Fatalf("stale stop: %v", err)
	}
	close(second.out)
	last := rt.next(t)
	if last.model != "last" || len(r.SendState(id).Queue) != 0 {
		t.Fatal("wrong final turn")
	}
	close(last.out)
	<-last.ctx.Done()
	if r.SendState(id).Active != "" {
		t.Fatal("turn remained active")
	}
}

func TestStopFailurePreservesRunningTurnAndQueue(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	for _, prompt := range []string{"running", "queued"} {
		if err := r.SendToSession(id, prompt); err != nil {
			t.Fatal(err)
		}
	}
	first := rt.next(t)
	token := r.SendState(id).Active
	rejected := errors.New("rejected")
	rt.interrupt = func() error { return rejected }
	if err := r.StopTurn(id, token); !errors.Is(err, rejected) {
		t.Fatalf("got %v", err)
	}
	if s := r.SendState(id); s.Active != token || s.Stopping || !s.Paused || len(s.Queue) != 1 || first.ctx.Err() != nil {
		t.Fatalf("lost state on failed interrupt: %+v", s)
	}
	rt.interrupt = func() error { close(first.out); return nil }
	if err := r.StopTurn(id, token); err != nil {
		t.Fatal(err)
	}
	if queued, err := r.Submit(id, "added", "", ""); err != nil || !queued {
		t.Fatalf("paused submit: %t %v", queued, err)
	}
	if s := r.SendState(id); s.Active != "" || !s.Paused || len(s.Queue) != 2 {
		t.Fatalf("retry: %+v", s)
	}
}

func TestQueuedStartFailureWaitsForExplicitRetry(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	fail := true
	rt.start = func(prompt string) error {
		if prompt == "second" && fail {
			fail = false
			return errors.New("worker busy")
		}
		return nil
	}
	for _, prompt := range []string{"first", "second", "third"} {
		if _, err := r.Submit(id, prompt, "model#high", ""); err != nil {
			t.Fatal(err)
		}
	}
	q := r.SendState(id).Queue
	events, unsub := r.SubscribeSession(id)
	defer unsub()
	close(rt.next(t).out)
	timeout := time.After(3 * time.Second)
	for r.SendState(id).Active != "" {
		select {
		case <-events:
		case <-timeout:
			t.Fatal("failed start did not pause the queue")
		}
	}
	paused := r.SendState(id)
	if !paused.Paused || len(paused.Queue) != 2 || paused.Queue[0].ID == q[0].ID || paused.Queue[1] != q[1] {
		t.Fatalf("failed prompt not retained ahead of successor: %+v", paused)
	}
	if err := r.ResumeQueue(id, paused.Queue[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"second", "third"} {
		turn := rt.next(t)
		if turn.text != want || turn.model != "model#high" {
			t.Fatalf("retry delivered %q with %q", turn.text, turn.model)
		}
		close(turn.out)
		<-turn.ctx.Done()
	}
}

func TestStopDoesNotRequeueUnconfirmedPrompt(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	for _, text := range []string{"cancel me", "keep me"} {
		if _, err := r.Submit(id, text, "model#high", ""); err != nil {
			t.Fatal(err)
		}
	}
	first := rt.next(t)
	rt.interrupt = func() error {
		first.out <- backend.Event{Type: backend.EventError, Unconfirmed: true, Raw: []byte(`{"message":"cancelled"}`)}
		close(first.out)
		return nil
	}
	if err := r.StopTurn(id, r.SendState(id).Active); err != nil {
		t.Fatal(err)
	}
	s := r.SendState(id)
	if !s.Paused || len(s.Queue) != 1 || s.Queue[0].Text != "keep me" || s.Queue[0].Model != "model#high" {
		t.Fatalf("stop restored the cancelled prompt or changed the queue: %+v", s)
	}
}

func TestStopDuringStartup(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	release := make(chan struct{})
	rt.start = func(string) error { <-release; return nil }
	interrupted := make(chan struct{})
	rt.interrupt = func() error { close(interrupted); return nil }
	events, unsub := r.SubscribeSession(id)
	defer unsub()
	if err := r.SendToSession(id, "wait"); err != nil {
		t.Fatal(err)
	}
	token := r.SendState(id).Active
	done := make(chan error, 1)
	go func() { done <- r.StopTurn(id, token) }()
	timeout := time.After(3 * time.Second)
	for !r.SendState(id).Stopping {
		select {
		case <-events:
		case <-timeout:
			t.Fatal("stop never registered")
		}
	}
	select {
	case <-interrupted:
		t.Fatal("interrupted before the worker started")
	default:
	}
	close(release)
	turn := rt.next(t)
	select {
	case <-interrupted:
	case <-timeout:
		t.Fatal("interrupt never reached the worker")
	}
	select {
	case <-done:
		t.Fatal("stop reported success before the worker finished")
	default:
	}
	close(turn.out)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestImmediateModelFailureKeepsWebMessage(t *testing.T) {
	const id = "abc12345"
	r, rt := newHeldRouter(t)
	events, unsub := r.SubscribeSession(id)
	defer unsub()
	rt.start = func(string) error { return errors.New("model change rejected") }
	if queued, err := r.Submit(id, "preserve this", "model#high", ""); err != nil || queued {
		t.Fatalf("submit: %v %v", queued, err)
	}
	timeout := time.After(3 * time.Second)
	for r.SendState(id).Active != "" {
		select {
		case <-events:
		case <-timeout:
			t.Fatal("send did not settle")
		}
	}
	s := r.SendState(id)
	if !s.Paused || len(s.Queue) != 1 || s.Queue[0].Text != "preserve this" || s.Queue[0].Model != "model#high" {
		t.Fatalf("failed send lost: %+v", s)
	}
}
