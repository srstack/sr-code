// Package hook brokers backend interactions through usher's web UI. Claude's
// stdio permission callback, Codex app-server approvals, and the command hook
// used for AskUserQuestion all submit here and wait for a UI response.
package hook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Option retains the native decision ID. Multiple choices can share a kind.
type Option struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// Pending describes a permission request waiting for a user decision.
type Pending struct {
	ID        string          `json:"id"`
	SessionID string          `json:"session_id"`
	Event     string          `json:"event"`
	ToolName  string          `json:"tool_name,omitempty"`
	ToolInput json.RawMessage `json:"tool_input,omitempty"`
	Cwd       string          `json:"cwd,omitempty"`
	// AllowAlways is true only when the originating backend advertised a
	// native rule or repeated-approval decision for this request.
	AllowAlways bool      `json:"allow_always"`
	Options     []Option  `json:"options,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type pendingEntry struct {
	Pending
	response   chan Response
	deliver    func(string, Response) error
	delivering bool
}

// Response is the user's decision on a pending interaction.
type Response struct {
	Behavior string `json:"behavior"` // allow | deny
	Reason   string `json:"reason,omitempty"`
	// Scope is "once" (default) or "session". "session" is the historical API
	// spelling for the UI's "always" choice; the backend owns its exact scope.
	Scope string `json:"scope,omitempty"`
	// Answers resolves an AskUserQuestion tool call: each entry maps a
	// question (verbatim from the tool input) to the option label the user
	// chose in the web UI. When set, the server merges it into the tool's
	// updatedInput so claude proceeds with the answer instead of blocking on
	// the pane TUI selector. Behavior is "allow" in this case.
	Answers map[string]string `json:"answers,omitempty"`
	// Values preserves field identity and boundaries even for repeated titles
	// or labels containing commas. Answers remains compatible with Claude and IM.
	Values   map[string][]string `json:"values,omitempty"`
	OptionID string              `json:"option_id,omitempty"`
}

// Event is the input usher receives from `usher hook` and forwards to Submit.
type Event struct {
	SessionID   string
	ToolUseID   string
	Event       string
	ToolName    string
	ToolInput   json.RawMessage
	Cwd         string
	AllowAlways bool
	Options     []Option
}

// Manager owns pending interactions and the per-session blanket auto-approve
// flag. Auto-approve is persisted to disk so the trust boundary survives
// restarts.
type Manager struct {
	mu      sync.Mutex
	pending map[string]*pendingEntry

	autoMu      sync.Mutex
	autoApprove map[string]bool // sessionID → true when blanket-allow is on
	autoPath    string          // empty = no disk persistence (tests)

	subMu       sync.Mutex
	pendingSubs map[*pendingSub]struct{} // notified when a new interaction is submitted

	dedupMu sync.Mutex
	dedup   map[string]*dedupDecision
}

type dedupDecision struct {
	done     chan struct{}
	response Response
	err      error
}

// pendingSub subscribes to new-pending notifications. Buffered and drop-on-full,
// like the broker: a stalled consumer never blocks Submit.
type pendingSub struct {
	ch chan Pending
}

// New constructs a Manager. autoPath is the file backing the auto-approve
// flag map; pass "" to disable persistence (e.g. in tests). If the file
// exists at construction time, its state is loaded; subsequent calls to
// SetAutoApprove rewrite it atomically.
func New(autoPath string) *Manager {
	m := &Manager{
		pending:     map[string]*pendingEntry{},
		autoApprove: map[string]bool{},
		autoPath:    autoPath,
		pendingSubs: map[*pendingSub]struct{}{},
		dedup:       map[string]*dedupDecision{},
	}
	if autoPath != "" {
		m.loadAutoApprove()
	}
	return m
}

// loadAutoApprove reads autoPath into m.autoApprove. Best-effort: a missing
// file is normal on first run; a corrupt file is logged and treated as empty.
func (m *Manager) loadAutoApprove() {
	data, err := os.ReadFile(m.autoPath)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("auto-approve: read", "path", m.autoPath, "err", err)
		}
		return
	}
	var loaded map[string]bool
	if err := json.Unmarshal(data, &loaded); err != nil {
		slog.Warn("auto-approve: decode", "path", m.autoPath, "err", err)
		return
	}
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	for k, v := range loaded {
		if v {
			m.autoApprove[k] = true
		}
	}
}

// persistAutoApprove writes the current map to autoPath via temp-file +
// rename so a partial write can't corrupt the on-disk state. Caller must
// hold m.autoMu. Best-effort: failures are logged but don't surface.
func (m *Manager) persistAutoApprove() {
	if m.autoPath == "" {
		return
	}
	data, err := json.Marshal(m.autoApprove)
	if err != nil {
		slog.Warn("auto-approve: encode", "err", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(m.autoPath), 0o700); err != nil {
		slog.Warn("auto-approve: mkdir", "err", err)
		return
	}
	tmp := m.autoPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		slog.Warn("auto-approve: write tmp", "err", err)
		return
	}
	if err := os.Rename(tmp, m.autoPath); err != nil {
		slog.Warn("auto-approve: rename", "err", err)
	}
}

// UpdatedInput preserves Claude's original fields when returning a tool answer.
func (r Response) UpdatedInput(raw json.RawMessage) json.RawMessage {
	if len(r.Answers) == 0 {
		return raw
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		input = make(map[string]json.RawMessage)
	}
	input["answers"], _ = json.Marshal(r.Answers)
	updated, _ := json.Marshal(input)
	return updated
}

func IsQuestion(name string) bool {
	switch strings.ToLower(strings.ReplaceAll(name, "_", "")) {
	case "askuserquestion", "askuser", "requestuserinput":
		return true
	}
	return false
}

// NeedsChoice reports when a generic allow/deny action loses the user's intent.
func NeedsChoice(name string, options []Option) bool {
	if IsQuestion(name) {
		return true
	}
	seen := map[string]bool{}
	for _, opt := range options {
		if seen[opt.Kind] {
			return true
		}
		seen[opt.Kind] = true
	}
	return len(options) > 0 && !seen["allow_once"]
}

// QuickDecide settles ev from blanket auto-approve without UI; returns
// (zero, false) when input is needed.
func (m *Manager) QuickDecide(ev Event) (Response, bool) {
	// AskUserQuestion can't be settled without a chosen answer: a bare allow
	// from blanket auto-approve would let the tool run and block on the pane TUI
	// selector — the very thing usher routes around.
	// Always defer it to the web UI for an explicit per-call choice.
	if NeedsChoice(ev.ToolName, ev.Options) {
		return Response{}, false
	}
	if m.IsAutoApprove(ev.SessionID) {
		return Response{
			Behavior: "allow",
			Reason:   "auto-approve",
		}, true
	}
	return Response{}, false
}

// Submit blocks until the user responds via Respond or ctx is cancelled.
// Short-circuits via QuickDecide first.
func (m *Manager) Submit(ctx context.Context, ev Event) (Response, error) {
	if ev.ToolUseID == "" {
		return m.submit(ctx, ev)
	}
	key := ev.SessionID + "\x00" + ev.ToolUseID
	m.dedupMu.Lock()
	d := m.dedup[key]
	if d == nil {
		d = &dedupDecision{done: make(chan struct{})}
		m.dedup[key] = d
		m.dedupMu.Unlock()
		d.response, d.err = m.submit(ctx, ev)
		close(d.done)
		time.AfterFunc(time.Minute, func() {
			m.dedupMu.Lock()
			if m.dedup[key] == d {
				delete(m.dedup, key)
			}
			m.dedupMu.Unlock()
		})
		return d.response, d.err
	}
	m.dedupMu.Unlock()
	select {
	case <-ctx.Done():
		return Response{}, ctx.Err()
	case <-d.done:
		return d.response, d.err
	}
}

func (m *Manager) register(ev Event, deliver func(string, Response) error) *pendingEntry {
	p := &pendingEntry{
		Pending: Pending{
			ID:          newID(),
			SessionID:   ev.SessionID,
			Event:       ev.Event,
			ToolName:    ev.ToolName,
			ToolInput:   ev.ToolInput,
			Cwd:         ev.Cwd,
			AllowAlways: ev.AllowAlways,
			Options:     ev.Options,
			CreatedAt:   time.Now().UTC(),
		},
		response: make(chan Response, 1), deliver: deliver,
	}
	m.mu.Lock()
	m.pending[p.ID] = p
	m.mu.Unlock()
	m.notifyPending(p.Pending)

	return p
}

// OfferQuestion leaves a nonblocking question visible until the answer is
// delivered, skipped, or withdrawn. Delivery errors keep the form retryable.
func (m *Manager) OfferQuestion(session string, input json.RawMessage, deliver func(string, Response) error) {
	m.register(Event{SessionID: session, Event: "AsyncQuestion", ToolName: "AskUserQuestion", ToolInput: input}, deliver)
}

func (m *Manager) WithdrawQuestions(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, p := range m.pending {
		if p.SessionID == session && p.deliver != nil {
			delete(m.pending, id)
		}
	}
}

func (m *Manager) Pending(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pending[id] != nil
}

func (m *Manager) submit(ctx context.Context, ev Event) (Response, error) {
	if resp, ok := m.QuickDecide(ev); ok {
		return resp, nil
	}

	p := m.register(ev, nil)
	defer func() {
		m.mu.Lock()
		delete(m.pending, p.ID)
		m.mu.Unlock()
	}()

	select {
	case r := <-p.response:
		return r, nil
	case <-ctx.Done():
		return Response{}, ctx.Err()
	}
}

// List returns a snapshot of all currently-pending interactions.
func (m *Manager) List() []Pending {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Pending, 0, len(m.pending))
	for _, p := range m.pending {
		out = append(out, p.Pending)
	}
	sort.Slice(out, func(i, j int) bool {
		// Surface blocking prompts before optional async questions.
		if (out[i].Event == "AsyncQuestion") != (out[j].Event == "AsyncQuestion") {
			return out[j].Event == "AsyncQuestion"
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// SubscribePending returns a buffered channel that receives each new pending
// interaction as it is submitted, plus a cancel function. The web UI polls
// List() instead; this push path lets the web-push dispatcher surface permission
// prompts as notifications without polling. Drop-on-full, so a slow consumer
// never blocks Submit.
func (m *Manager) SubscribePending() (<-chan Pending, func()) {
	sub := &pendingSub{ch: make(chan Pending, 64)}
	m.subMu.Lock()
	m.pendingSubs[sub] = struct{}{}
	m.subMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			m.subMu.Lock()
			delete(m.pendingSubs, sub)
			m.subMu.Unlock()
			close(sub.ch)
		})
	}
	return sub.ch, cancel
}

func (m *Manager) notifyPending(p Pending) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	for sub := range m.pendingSubs {
		select {
		case sub.ch <- p:
		default:
		}
	}
}

// Respond delivers the user's decision to the matching pending interaction.
// Returns an error if the ID is unknown or the entry has already been resolved.
func (m *Manager) Respond(id string, r Response) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pending[id]
	if !ok {
		return errors.New("interaction not found")
	}
	if r.Behavior == "allow" && r.OptionID == "" && NeedsChoice(p.ToolName, p.Options) && r.Answers == nil && r.Values == nil {
		return errors.New("this interaction requires a choice")
	}
	if r.Scope == "session" {
		if r.Behavior != "allow" {
			return errors.New("session scope is only valid for allow")
		}
		if !p.AllowAlways {
			return errors.New("session approval is not available for this interaction")
		}
	}
	if p.deliver != nil {
		if p.delivering {
			return errors.New("already submitting")
		}
		if r.Behavior == "deny" {
			delete(m.pending, id)
			return nil
		}
		p.delivering = true
		m.mu.Unlock()
		err := p.deliver(id, r)
		m.mu.Lock()
		p.delivering = false
		if err == nil {
			delete(m.pending, id)
		}
		return err
	}
	select {
	case p.response <- r:
		delete(m.pending, id)
		return nil
	default:
		return errors.New("already resolved")
	}
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SetAutoApprove flips the blanket "allow every tool call" flag for a
// session and persists the change to disk so it survives restarts.
func (m *Manager) SetAutoApprove(sessionID string, enabled bool) {
	m.SetApproval(sessionID, enabled, false)
}

// Reserve a non-path key in the existing preferences file. Older versions
// continue to read native review sessions as manual approval.
const reviewPrefix = "\x00agy-review:"

func (m *Manager) IsAutoReview(id string) bool {
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	return m.autoApprove[reviewPrefix+id]
}

func (m *Manager) SetApproval(sessionID string, enabled, review bool) {
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	delete(m.autoApprove, reviewPrefix+sessionID)
	if review {
		m.autoApprove[reviewPrefix+sessionID] = true
		enabled = false
	}
	if enabled {
		m.autoApprove[sessionID] = true
	} else {
		delete(m.autoApprove, sessionID)
	}
	m.persistAutoApprove()
}

// IsAutoApprove reports whether sessionID is currently in blanket-allow mode.
func (m *Manager) IsAutoApprove(sessionID string) bool {
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	return m.autoApprove[sessionID]
}
