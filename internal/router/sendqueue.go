package router

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/core"
)

var (
	ErrInterrupt    = errors.New("interrupt failed")
	ErrQueueFull    = errors.New("session queue is full")
	ErrTurnChanged  = errors.New("this turn is no longer active")
	ErrStopping     = errors.New("this turn is stopping")
	ErrQueueChanged = errors.New("the queue has changed")
)

// Publish an invalidation only. Pending prompts belong to the session viewer,
// not to global subscribers (push, plugins, etc.).
const EventSendState = "send.state"

type QueueItem struct {
	Managed     bool   `json:"managed,omitempty"` // external queue entries may have relay callbacks
	ID          string `json:"id"`
	Text        string `json:"text"`
	Model       string `json:"model,omitempty"`
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
}

type SendState struct {
	Activity     *Activity   `json:"activity,omitempty"`
	CanSteer     bool        `json:"can_steer,omitempty"`
	Revision     uint64      `json:"revision"`
	Preview      string      `json:"preview,omitempty"` // only sent on initial SSE subscription
	AnswerParts  []string    `json:"answer_parts,omitempty"`
	Active       string      `json:"active"`
	ActivePrompt string      `json:"active_prompt,omitempty"`
	Stopping     bool        `json:"stopping"`
	Paused       bool        `json:"paused"`
	Queue        []QueueItem `json:"queue"`
}

func (r *Router) SendState(id string) SendState {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	return r.sendStateLocked(id)
}

// SubscribeWithState returns an in-flight answer only to the session's
// viewer, never in the sidebar, queue responses or global event stream.
func (r *Router) SubscribeWithState(id string) (<-chan broker.Event, func(), SendState) {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	s := r.sendStateLocked(id)
	if tok := r.activeSend[id]; tok != nil {
		tok.previewMu.Lock()
		defer tok.previewMu.Unlock()
		s.Preview = tok.preview.String()
		s.AnswerParts = append([]string(nil), tok.answerParts...)
	}
	ch, cancel := r.broker.Subscribe(id)
	return ch, cancel, s
}

func (r *Router) sendStateLocked(id string) SendState {
	q := r.sendQueue[id]
	s := SendState{Revision: r.sendRevision, Queue: make([]QueueItem, len(q))}
	tok := r.activeSend[id]
	if tok != nil {
		s.Active, s.Stopping = tok.id, tok.stopping
		tok.previewMu.Lock()
		activity := tok.activity
		inserted := tok.inserted
		tok.previewMu.Unlock()
		if activity.Phase != "" {
			s.Activity = &activity
		}
		if rt, ok := r.backends[tok.backend].Runtime.(steerer); ok && !tok.stopping && !tok.finished && tok.steering == nil {
			s.CanSteer = rt.CanSteer(id)
		}
		if tok.webPrompt != nil {
			s.ActivePrompt = tok.webPrompt.Text
		}
		if inserted != "" {
			s.ActivePrompt = inserted
		}
	}
	s.Paused = len(q) > 0 && (tok == nil || tok.hold)
	for i, p := range q {
		s.Queue[i] = p.QueueItem
		s.Queue[i].Managed = !p.web
	}
	return s
}

func (r *Router) sendChangedLocked(id string) {
	r.sendRevision++
	if r.broker != nil {
		r.broker.Publish(broker.Event{SessionID: id, Type: EventSendState})
	}
}

// Reserve the next owner before releasing sendMu. No other send can slip
// between a terminal event and its successor, even during an interrupt RPC.
func (r *Router) reserveLocked(id string, sess core.Session, p pendingSend) func() {
	if p.question == "" && r.hooks != nil {
		r.hooks.WithdrawQuestions(id)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tok := &sendToken{id: p.ID, backend: sess.Backend, cancel: cancel, activity: waitingActivity()}
	if p.web {
		item := p.QueueItem
		tok.webPrompt = &item
	}
	if r.runTurn == nil {
		tok.starting = make(chan struct{})
	}
	r.activeSend[id] = tok
	return func() {
		if p.pre != nil {
			p.pre()
		}
		r.startTurn(ctx, id, p.Text, sess.Cwd, p.Model, tok)
	}
}

func (r *Router) promoteLocked(id string) (func(), error) {
	q := r.sendQueue[id]
	sess, ok := r.discovery.Get(id)
	if !ok {
		sess, ok = r.creating[id]
	}
	if !ok {
		delete(r.sendQueue, id)
		return func() {
			for _, p := range q {
				if p.abort != nil {
					p.abort(ErrSessionNotFound)
				}
			}
		}, ErrSessionNotFound
	}
	p := q[0]
	q[0] = pendingSend{}
	if len(q) == 1 {
		delete(r.sendQueue, id)
	} else {
		r.sendQueue[id] = q[1:]
	}
	return r.reserveLocked(id, sess, p), nil
}

func (r *Router) ResumeQueue(id, head string) error {
	r.sendMu.Lock()
	q := r.sendQueue[id]
	if len(q) == 0 || q[0].ID != head || r.activeSend[id] != nil {
		r.sendMu.Unlock()
		return ErrQueueChanged
	}
	start, err := r.promoteLocked(id)
	r.sendChangedLocked(id)
	r.sendMu.Unlock()
	start()
	return err
}

func (r *Router) RemoveQueued(id, item string) error {
	r.sendMu.Lock()
	if t := r.activeSend[id]; t != nil && t.steering != nil {
		r.sendMu.Unlock()
		return ErrTurnChanged
	}
	q := r.sendQueue[id]
	for i, p := range q {
		if p.ID != item {
			continue
		}
		copy(q[i:], q[i+1:])
		q[len(q)-1] = pendingSend{}
		if len(q) == 1 {
			delete(r.sendQueue, id)
			if r.activeSend[id] == nil {
				delete(r.creating, id)
			}
		} else {
			r.sendQueue[id] = q[:len(q)-1]
		}
		r.sendChangedLocked(id)
		r.sendMu.Unlock()
		if p.abort != nil {
			p.abort(errors.New("removed from queue"))
		}
		return nil
	}
	r.sendMu.Unlock()
	return ErrQueueChanged
}

// Submit admits a web prompt immediately or appends a follow-up to the
// FIFO. A late follow-up cannot restart a turn the user just stopped.
func (r *Router) Submit(id, text, model, after string) (bool, error) {
	return r.submit(id, after, pendingSend{QueueItem: QueueItem{Text: text, Model: model}, web: true})
}

func (r *Router) submit(id, after string, p pendingSend) (bool, error) {
	sess, ok := r.discovery.Get(id)
	if !ok {
		r.sendMu.Lock()
		sess, ok = r.creating[id]
		r.sendMu.Unlock()
	}
	if !ok {
		return false, ErrSessionNotFound
	}
	if r.subagentReadOnly(sess) {
		return false, errors.New("subagent transcripts are read-only")
	}
	if b, ok := r.backends[sess.Backend]; ok && b.Runtime == nil {
		return false, readOnlyError(sess.Backend)
	}
	if b := r.backends[sess.Backend]; p.Model != "" && b.Models != nil {
		if err := r.ValidateModel(context.Background(), sess.Backend, p.Model); err != nil {
			return false, err
		}
	}
	p.ID = rand.Text()
	r.sendMu.Lock()
	tok := r.activeSend[id]
	if p.question != "" && (tok != nil || !r.hooks.Pending(p.question) || len(r.sendQueue[id]) > 0) {
		r.sendMu.Unlock()
		return false, ErrTurnChanged
	}
	if after != "" && (tok == nil || tok.id != after) {
		r.sendMu.Unlock()
		return false, ErrTurnChanged
	}
	if tok != nil && tok.stopping {
		r.sendMu.Unlock()
		return false, ErrStopping
	}
	capacity := maxQueuedSends
	if tok != nil && tok.webPrompt != nil {
		capacity--
	}
	if len(r.sendQueue[id]) >= capacity {
		r.sendMu.Unlock()
		return false, ErrQueueFull
	}
	var start func()
	if tok != nil || len(r.sendQueue[id]) > 0 {
		r.sendQueue[id] = append(r.sendQueue[id], p)
	} else {
		start = r.reserveLocked(id, sess, p)
	}
	r.sendChangedLocked(id)
	r.sendMu.Unlock()
	r.discovery.MarkInput(id, time.Now().UTC())
	if start != nil {
		start()
	}
	return start == nil, nil
}

func (r *Router) releaseSend(id string, tok *sendToken) {
	r.sendMu.Lock()
	tok.finished = true
	if gate := tok.steering; gate != nil {
		r.sendMu.Unlock()
		<-gate
		r.sendMu.Lock()
	}
	if tok.starting != nil {
		close(tok.starting)
		tok.starting = nil
	}
	if gate := tok.interrupt; gate != nil {
		r.sendMu.Unlock()
		<-gate
		r.sendMu.Lock()
	}
	defer tok.cancel()
	if r.activeSend[id] != tok {
		r.sendMu.Unlock()
		return
	}
	// Some runtimes close the stream on cancellation without a final event.
	// Close relay collectors before a new one can subscribe.
	if !tok.terminal && r.runTurn == nil {
		reason := "stream_closed"
		if tok.stopping {
			reason = "cancelled"
		}
		raw, _ := json.Marshal(map[string]string{"reason": reason})
		r.broker.Publish(broker.Event{SessionID: id, Type: backend.EventProcessExit, Raw: raw})
	}
	// ACP can reject a prompt asynchronously, after the worker emitted its
	// local echo. Retain the original selection, pause for explicit retry
	// and never replay an ambiguous delivery automatically.
	if tok.restore && tok.webPrompt != nil && !tok.stopping {
		item := *tok.webPrompt
		item.ID = rand.Text()
		item.Unconfirmed = true
		r.sendQueue[id] = append([]pendingSend{{QueueItem: item, web: true}}, r.sendQueue[id]...)
		tok.hold = true
	}
	delete(r.activeSend, id)
	if tok.stopping && r.hooks != nil {
		r.hooks.WithdrawQuestions(id)
	}
	if tok.stopped != nil {
		close(tok.stopped)
	}
	r.bumpForeignBaseLocked(id)
	var start func()
	if !tok.hold && len(r.sendQueue[id]) > 0 && !r.sendQueue[id][0].Unconfirmed {
		start, _ = r.promoteLocked(id)
	}
	// A fast queue can outrun discovery of a newly created transcript.
	// Keep the creation overlay until the last follow-up is settled.
	if r.activeSend[id] == nil && len(r.sendQueue[id]) == 0 {
		delete(r.creating, id)
	}
	r.sendChangedLocked(id)
	r.sendMu.Unlock()
	if start != nil {
		start()
	}
}

// StopTurn targets the observed turn. Keep the user's follow-ups paused.
// The legacy CancelSend contract still discards pending sends on success.
func (r *Router) StopTurn(id, expected string) error {
	if expected == "" {
		return ErrTurnChanged
	}
	return r.interruptSend(id, expected, true)
}

func (r *Router) CancelSend(id string) error {
	return r.interruptSend(id, "", false)
}

func (r *Router) interruptSend(id, expected string, keep bool) error {
	r.sendMu.Lock()
	tok := r.activeSend[id]
	if tok == nil || expected != "" && tok.id != expected {
		r.sendMu.Unlock()
		return ErrTurnChanged
	}
	if tok.stopping {
		r.sendMu.Unlock()
		return ErrStopping
	}
	if tok.finished || tok.steering != nil {
		r.sendMu.Unlock()
		return ErrTurnChanged
	}
	tok.stopping, tok.hold = true, true
	tok.interrupt = make(chan struct{})
	ready := tok.starting
	r.sendChangedLocked(id)
	r.sendMu.Unlock()

	// The worker may still be resuming. Interrupting before Send returns can
	// target an empty worker and leave the just-started turn running.
	var err error
	if ready != nil {
		select {
		case <-ready:
		case <-time.After(15 * time.Second):
			err = errors.New("the agent is still starting")
		}
	}
	r.sendMu.Lock()
	finished := tok.finished
	r.sendMu.Unlock()
	if !finished && err == nil {
		rt := r.senderForBackend(tok.backend)
		if tok.backend == "" {
			rt = r.senderFor(id)
		}
		if rt != nil {
			err = rt.Interrupt(id)
		}
	}

	var dropped []pendingSend
	var stopped chan struct{}
	r.sendMu.Lock()
	if err != nil {
		tok.stopping = false
	} else if !keep {
		dropped = r.sendQueue[id]
		delete(r.sendQueue, id)
		tok.cancel()
	} else {
		// An interrupt acknowledgement is not a completed turn. Keep reading
		// until the runtime closes its stream, including any last log entries.
		stopped = make(chan struct{})
		tok.stopped = stopped
	}
	close(tok.interrupt)
	tok.interrupt = nil
	r.sendChangedLocked(id)
	r.sendMu.Unlock()
	for _, p := range dropped {
		if p.abort != nil {
			p.abort(errors.New("cancelled"))
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInterrupt, err)
	}
	if stopped != nil {
		select {
		case <-stopped:
		case <-time.After(15 * time.Second):
			r.sendMu.Lock()
			defer r.sendMu.Unlock()
			if r.activeSend[id] == tok {
				tok.stopping = false
				tok.stopped = nil
				r.sendChangedLocked(id)
				return fmt.Errorf("%w: agent has not confirmed the stop yet, try again", ErrInterrupt)
			}
		}
	}
	return nil
}

type steerer interface {
	CanSteer(string) bool
	Inject(context.Context, string, string) error
}

// Match only the managed upload lines hidden by the web and Android
// editors. Keep paths in the queue rather than round-tripping them in UI.
var queuedUpload = regexp.MustCompile(`(?m)^(\[file: /(?:[^\r\n]*?/)?attachments/[^/\r\n]+/[^/\r\n]+?\])(?: .*)?\r?$`)

// ChangeQueued preserves attachments, model and position on edit. A new ID
// invalidates any concurrent action that referred to the original content.
func (r *Router) ChangeQueued(id, item, action, text string) error {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	tok := r.activeSend[id]
	if tok != nil && (tok.steering != nil || tok.stopping) {
		return ErrTurnChanged
	}
	q := r.sendQueue[id]
	for i, p := range q {
		if p.ID != item || !p.web || p.Unconfirmed {
			continue
		}
		switch action {
		case "next":
			if q[0].Unconfirmed {
				return ErrQueueChanged
			}
			copy(q[1:i+1], q[:i])
			q[0] = p
		case "edit":
			for _, ref := range queuedUpload.FindAllStringSubmatch(p.Text, -1) {
				if text != "" {
					text += "\n"
				}
				text += ref[1]
			}
			if strings.TrimSpace(text) == "" {
				return ErrQueueChanged
			}
			q[i].ID = rand.Text()
			q[i].Text = text
		default:
			return ErrQueueChanged
		}
		r.sendChangedLocked(id)
		return nil
	}
	return ErrQueueChanged
}

func (t *sendToken) logsInsert() bool { return t.backend == "codex" || t.backend == "pi" }

// Called with previewMu held. The original FIFO item stays intact for recovery.
func (t *sendToken) beginReply(text string) {
	t.inserted = text
	t.answerParts = nil
	t.preview.Reset()
	t.activity = waitingActivity()
}

func (r *Router) Steer(ctx context.Context, id, expected, text string) error {
	return r.Insert(ctx, id, expected, text, "")
}

// Pin the observed turn and queue item while the RPC runs. Normal appends
// remain available, but release, removal and editing cannot race promotion.
func (r *Router) Insert(ctx context.Context, id, expected, text, item string) error {
	r.sendMu.Lock()
	t := r.activeSend[id]
	if t == nil || t.id != expected || t.finished || t.stopping || t.steering != nil {
		r.sendMu.Unlock()
		return ErrTurnChanged
	}
	rt, ok := r.backends[t.backend].Runtime.(steerer)
	if !ok || !rt.CanSteer(id) {
		r.sendMu.Unlock()
		return ErrTurnChanged
	}
	index := -1
	if item != "" {
		for i, p := range r.sendQueue[id] {
			if p.ID == item && p.web && !p.Unconfirmed {
				index = i
				text = p.Text
				break
			}
		}
		if index < 0 {
			r.sendMu.Unlock()
			return ErrQueueChanged
		}
	}
	t.steering = make(chan struct{})
	r.sendChangedLocked(id)
	r.sendMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := rt.Inject(ctx, id, text)
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	defer func() { close(t.steering); t.steering = nil; r.sendChangedLocked(id) }()
	if index >= 0 {
		q := r.sendQueue[id]
		if index >= len(q) || q[index].ID != item {
			return ErrQueueChanged
		}
		if err != nil {
			// An RPC timeout may mean the provider got the message. Never
			// automatically replay that entry when the active turn finishes.
			q[index].Unconfirmed = true
		} else {
			q = slices.Delete(q, index, index+1)
			if len(q) == 0 {
				delete(r.sendQueue, id)
			} else {
				r.sendQueue[id] = q
			}
		}
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	r.discovery.MarkInput(id, now)
	if !t.logsInsert() {
		raw, _ := json.Marshal(map[string]any{"role": "user", "content": text, "ts": now, "steered": true})
		t.previewMu.Lock()
		t.beginReply(text)
		r.broker.Publish(broker.Event{SessionID: id, Type: backend.EventTurnUser, Raw: raw})
		t.previewMu.Unlock()
	}
	return nil
}
