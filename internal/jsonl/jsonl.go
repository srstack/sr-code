// Package jsonl parses Claude Code's session log files.
//
// Each session lives at ~/.claude/projects/<sanitized-cwd>/<id>.jsonl, one
// JSON object per line. Lines have heterogeneous shape — type values seen so
// far include: queue-operation, user, assistant, last-prompt, attachment,
// ai-title, file-history-snapshot, permission-mode. We unmarshal common fields
// into Event and keep Raw for downstream typed projections.
package jsonl

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/core"
)

// Event is one line of a session jsonl. Common fields are extracted; the full
// raw payload is retained for type-specific decoding by callers.
type Event struct {
	TurnUsage *core.TokenUsage `json:"turn_usage,omitempty"`
	Type      string           `json:"type"`
	Subtype   string           `json:"subtype,omitempty"` // e.g. "turn_duration" on type=system
	SessionID string           `json:"sessionId,omitempty"`
	Timestamp time.Time        `json:"timestamp,omitempty"`
	Cwd       string           `json:"cwd,omitempty"`
	UUID      string           `json:"uuid,omitempty"`
	Message   json.RawMessage  `json:"message,omitempty"`

	// ToolUseResult is a line-level sibling of Message that Claude Code attaches
	// to tool_result events. It carries the rich payload — Edit/Write diff
	// (structuredPatch), Read file content, Bash stdout/stderr — that the inline
	// message.content does not, so it is the source for rendering tool turns.
	ToolUseResult json.RawMessage `json:"toolUseResult,omitempty"`

	AITitle string `json:"aiTitle,omitempty"`

	// AttributionAgent is the subagent type ("Explore", "general-purpose", …)
	// Claude Code stamps on the lines of a subagent (sidechain) transcript. It
	// makes a far better row label than the opaque agent-<hash> filename.
	AttributionAgent string `json:"attributionAgent,omitempty"`

	// SRCodeFork marks a copied automation prompt in an independent branch.
	SRCodeFork bool `json:"srcodeFork,omitempty"`

	// IsMeta marks harness-injected context (e.g. skill content loaded after
	// a Skill tool call). These are user-role messages but not real user input.
	IsMeta          bool   `json:"isMeta,omitempty"`
	SourceToolUseID string `json:"sourceToolUseID,omitempty"`

	Raw json.RawMessage `json:"-"`
}

// ParseLine decodes one jsonl line into an Event.
func ParseLine(line []byte) (Event, error) {
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil {
		return ev, err
	}
	ev.Raw = append(json.RawMessage(nil), line...)
	return ev, nil
}

// Compatibility aliases keep parser callers source-compatible while the
// backend-neutral transcript contract lives in core.
type SessionMeta = core.SessionMeta

// ReadSessionMeta scans the file at path and produces a SessionMeta. It walks
// every line because cwd, title, and the first-prompt fallback can each appear
// at different positions; long sessions are read once at discovery and cached
// by the discovery layer.
// ReadSessionMetaTail refreshes the volatile tail-derived fields of a known
// session (LastEventAt, latest usage) by scanning only the trailing window of
// the file — the streaming hot path, where full re-parses dominated CPU.
func ReadSessionMetaTail(path string) (SessionMeta, error) {
	meta := SessionMeta{ID: strings.TrimSuffix(filepath.Base(path), ".jsonl")}
	f, err := os.Open(path)
	if err != nil {
		return meta, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return meta, err
	}
	const window = 256 * 1024
	start := int64(0)
	if fi.Size() > window {
		start = fi.Size() - window
	}
	if _, err := f.Seek(start, 0); err != nil {
		return meta, err
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	if start > 0 {
		sc.Scan() // discard the partial first line after a mid-line seek
	}
	for sc.Scan() {
		ev, err := ParseLine(sc.Bytes())
		if err != nil {
			continue
		}
		if !ev.Timestamp.IsZero() {
			meta.LastEventAt = ev.Timestamp
		}
		if ev.Type == "assistant" && len(ev.Message) > 0 {
			updateClaudeRuntime(&meta.Runtime, ev.Message)
		}
	}
	return meta, sc.Err()
}

// ReadSessionMeta reads the lightweight listing descriptor: id, cwd, first
// timestamps, latest runtime, and the first real user prompt as the title
// fallback. It parses the whole file; callers on the streaming hot path
// should prefer ReadSessionMetaTail for already-known sessions.
func ReadSessionMeta(path string) (SessionMeta, error) {
	return ReadSessionMetaWithParent(path, "")
}

// ReadSessionMetaWithParent keeps sidechain transcripts attached to their
// native parent even when a delegated prompt contains an automation marker.
func ReadSessionMetaWithParent(path, parent string) (SessionMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return SessionMeta{}, err
	}
	defer f.Close()

	meta := SessionMeta{
		ID:         strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		ParentID:   parent,
		IsSubagent: parent != "",
	}

	sc := bufio.NewScanner(f)
	// Some events (assistant message with usage stats, large attachments)
	// can exceed bufio's default 64K line limit.
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	var firstUserPrompt string
	var inherited bool
	for sc.Scan() {
		ev, err := ParseLine(sc.Bytes())
		if err != nil {
			continue // skip malformed lines, do not fail the whole read
		}
		if meta.StartedAt.IsZero() && !ev.Timestamp.IsZero() {
			meta.StartedAt = ev.Timestamp
		}
		if !ev.Timestamp.IsZero() {
			meta.LastEventAt = ev.Timestamp
		}
		if meta.Cwd == "" && ev.Cwd != "" {
			meta.Cwd = ev.Cwd
		}
		if ev.Type == "ai-title" && ev.AITitle != "" {
			meta.Title = ev.AITitle
		}
		if meta.AgentName == "" && ev.AttributionAgent != "" {
			meta.AgentName = ev.AttributionAgent
		}
		if ev.Type == "assistant" && len(ev.Message) > 0 {
			updateClaudeRuntime(&meta.Runtime, ev.Message)
		}
		if ev.Type == "user" && len(ev.Message) > 0 {
			content := extractUserContent(ev.Message)
			// A genuine typed prompt — not a tool_result echo or the
			// "[Request interrupted ...]" marker claude writes on Ctrl-C.
			if ev.IsMeta || hasToolResult(ev.Message) || strings.HasPrefix(content, "[Request interrupted") {
				continue
			}
			if firstUserPrompt == "" {
				firstUserPrompt = content
				inherited = ev.SRCodeFork
			}
			if !ev.Timestamp.IsZero() {
				meta.LastInputAt = ev.Timestamp
			}
		}
	}

	if firstUserPrompt != "" {
		if !inherited {
			meta.ApplyAutomationMarker(firstUserPrompt)
		}
		meta.Prompt = truncate(firstUserPrompt, 60)
	}
	return meta, sc.Err()
}

func updateClaudeRuntime(runtime *core.SessionRuntime, raw json.RawMessage) {
	var msg struct {
		Model  string `json:"model"`
		Effort string `json:"effort"`
		Usage  struct {
			Input         int64 `json:"input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			Output        int64 `json:"output_tokens"`
			// Not a Claude field: opencode shadow writers stamp the model's
			// context limit here so synced sessions (no live runtime event)
			// still know their window.
			ContextWindow int64 `json:"context_window"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	model, variant, _ := strings.Cut(msg.Model, "#")
	if msg.Effort != "" {
		variant = msg.Effort
	}
	runtime.MergeModel(model, variant)
	cached := msg.Usage.CacheCreation + msg.Usage.CacheRead
	context := msg.Usage.Input + cached + msg.Usage.Output
	if context > 0 {
		runtime.ContextTokens = context
	}
	if msg.Usage.ContextWindow > 0 {
		runtime.ContextWindow = msg.Usage.ContextWindow
	}
}

// messageModel extracts the model id from a message body (assistant events).
func messageModel(msg json.RawMessage) string {
	var m struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return ""
	}
	return m.Model
}

// messageUsage maps a Claude message.usage block onto core.TokenUsage, or nil
// when the message carries no usage object. The field mapping matches the
// session-level path in updateClaudeRuntime; opencode shadow sessions write
// the same shape, so they flow through here unchanged.
func messageUsage(msg json.RawMessage) *core.TokenUsage {
	var m struct {
		Usage *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(msg, &m); err != nil || m.Usage == nil {
		return nil
	}
	return &core.TokenUsage{
		Input:      m.Usage.Input,
		Output:     m.Usage.Output,
		CacheRead:  m.Usage.CacheRead,
		CacheWrite: m.Usage.CacheCreation,
	}
}

// addUsage sums one assistant message's usage into the turn's running total
// (usher's display unit is the turn; a turn spanning several assistant
// messages carries their sum).
func addUsage(t *Turn, msg json.RawMessage) {
	u := messageUsage(msg)
	if u == nil {
		return
	}
	if t.Usage == nil {
		t.Usage = u
		return
	}
	t.Usage.Input += u.Input
	t.Usage.Output += u.Output
	t.Usage.CacheRead += u.CacheRead
	t.Usage.CacheWrite += u.CacheWrite
}

// extractUserContent pulls a representative text from a user message body. The
// body's content can be either a plain string or an array of content blocks.
func extractUserContent(msg json.RawMessage) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(m.Content, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(m.Content, &blocks); err == nil {
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				return b.Text
			}
		}
	}
	return ""
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ---------- Turn (grouped, display-ready projection) ----------

type toolInfo = core.TurnPart

type TurnPart = core.TurnPart
type Turn = core.Turn

// IsTurnComplete reports Claude Code's persisted end-of-turn marker.
func IsTurnComplete(raw []byte) bool {
	var o struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	return json.Unmarshal(raw, &o) == nil && o.Type == "system" && o.Subtype == "turn_duration"
}

// Assembler is the single grouping engine behind both transcript reads and
// the live event stream: feed it user/assistant events in file order and it
// yields the same turns/parts ReadTurns serves in batch. ReadTurns is itself
// built on an Assembler, so a part streamed live and the same turn fetched
// later from /transcript can never disagree on grouping or rendering.
type Assembler struct {
	toolMap map[string]toolInfo
	cur     *Turn
	// pendingTool tracks placeholder tool parts (emitted when a tool_use
	// appears, before its result) by tool_use id, so the result replaces the
	// placeholder instead of appending a second card.
	pendingTool map[string]int
}

func NewAssembler() *Assembler {
	return &Assembler{toolMap: map[string]toolInfo{}, pendingTool: map[string]int{}}
}

// Feed consumes one session event. completed holds turns this event finished
// (a real user prompt first flushes the in-progress assistant turn, then
// commits itself as a user turn). part is set when the event appended a part
// to the in-progress assistant turn — the per-event increment a live stream
// publishes (it is a copy; later Feeds don't mutate it). Events that are not
// user/assistant lines are ignored.
func (a *Assembler) Feed(ev Event) (completed []Turn, part *TurnPart) {
	completed, parts := a.feed(ev)
	if len(parts) > 0 {
		return completed, parts[0]
	}
	return completed, nil
}

func (a *Assembler) feed(ev Event) (completed []Turn, parts []*TurnPart) {
	if ev.Type == "system" && ev.Subtype == "agy-usage" && a.cur != nil && ev.TurnUsage != nil {
		a.cur.Usage = ev.TurnUsage
		return nil, nil
	}
	if ev.Type == "system" && ev.Subtype == "compact_boundary" {
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		return append(completed, Turn{
			Role:    "system",
			Content: "Context compacted",
			Time:    ev.Timestamp,
		}), nil
	}
	if ev.Type != "user" && ev.Type != "assistant" {
		return nil, nil
	}

	if ev.Type == "user" && !(ev.IsMeta && ev.SourceToolUseID != "") {
		if results := toolResults(ev.Message); len(results) > 0 {
			return nil, a.feedResults(ev, results)
		}
		// Real user prompt — flush any in-progress assistant turn.
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		if text := extractUserText(ev.Message); text != "" {
			completed = append(completed, Turn{
				Role:    "user",
				Content: compactTaskNotification(text),
				Time:    ev.Timestamp,
			})
		}
		return completed, nil
	}

	// isMeta user message with sourceToolUseID (e.g. skill content after a
	// Skill tool call): append text to the matching tool part.
	if ev.IsMeta && ev.SourceToolUseID != "" && ev.Type == "user" {
		text := extractUserText(ev.Message)
		if text == "" {
			return nil, nil
		}
		if a.cur == nil {
			a.cur = &Turn{Role: "assistant", Time: ev.Timestamp}
		}
		if ev.UUID != "" {
			a.cur.UUID = ev.UUID
		}
		a.cur.Touch(ev.Timestamp)
		if ev.SourceToolUseID != "" {
			for i := len(a.cur.Parts) - 1; i >= 0; i-- {
				if a.cur.Parts[i].Type == "tool" && a.cur.Parts[i].ToolUseID == ev.SourceToolUseID {
					a.cur.Parts[i].Content = core.ToolOutput(a.cur.Parts[i].Content + "\n" + text)
					return nil, []*TurnPart{&a.cur.Parts[i]}
				}
			}
		}
		ti := a.toolMap[ev.SourceToolUseID]
		p := TurnPart{
			Type:       "tool",
			Content:    core.ToolOutput(text),
			ToolName:   ti.ToolName,
			ToolTarget: ti.ToolTarget,
			ToolUseID:  ev.SourceToolUseID,
			Time:       ev.Timestamp,
		}
		a.cur.Parts = append(a.cur.Parts, p)
		return nil, []*TurnPart{&p}
	}

	a.touchAssistant(ev)
	addUsage(a.cur, ev.Message)
	// Collect tool_use id→info for later matching, and stand up an empty
	// card for each call so long-running tools are visible while running
	// instead of appearing only when they finish.
	collectToolUses(ev.Message, a.toolMap)
	before := len(a.cur.Parts)
	for _, block := range assistantContentBlocks(ev.Message) {
		if block.kind == "tool_use" {
			a.appendToolPlaceholder(block.id, ev.Timestamp)
		}
	}
	// Append a text part (skip tool_use/thinking-only messages).
	if text := extractAssistantText(ev.Message); text != "" {
		p := TurnPart{Type: "text", Content: text, Time: ev.Timestamp}
		a.cur.Parts = append(a.cur.Parts, p)
		return nil, []*TurnPart{&p}
	}
	if len(a.cur.Parts) > before {
		return nil, []*TurnPart{&a.cur.Parts[before]}
	}
	return nil, nil
}

func (a *Assembler) touchAssistant(ev Event) {
	// Start a new assistant turn if needed (tool_result lines carry no model;
	// messageModel simply yields "" for them).
	if a.cur == nil {
		a.cur = &Turn{
			Role:  "assistant",
			Time:  ev.Timestamp,
			Model: messageModel(ev.Message),
		}
	} else if m := messageModel(ev.Message); m != "" && a.cur.Model == "" {
		a.cur.Model = m
	}
	// Track the turn's last event — its fork point and end time — even when
	// the event contributes no visible part.
	if ev.UUID != "" {
		a.cur.UUID = ev.UUID
	}
	a.cur.Touch(ev.Timestamp)
}

// A user record can return several parallel calls, in any order. Only
// attach a record-level rich payload if it belongs to one unambiguous call.
func (a *Assembler) feedResults(ev Event, results []resultBlock) []*TurnPart {
	a.touchAssistant(ev)
	var rich toolUseResultData
	if len(results) == 1 && len(ev.ToolUseResult) > 0 {
		_ = json.Unmarshal(ev.ToolUseResult, &rich)
	}
	var parts []*TurnPart
	for _, b := range results {
		p := a.toolMap[b.ID]
		delete(a.toolMap, b.ID)
		p.Type, p.Time, p.ToolUseID, p.Failed = "tool", ev.Timestamp, b.ID, b.Failed
		if b.ExitCode != nil {
			p.RecordExit(*b.ExitCode)
		}
		if len(rich.StructuredPatch) > 0 {
			change := core.RecordedPatch(p.ToolTarget, patchBody(rich.StructuredPatch))
			p.ToolEdits = []core.ToolEdit{change}
			p.Content = fence("diff", change.Patch)
		} else if out := rich.render(); out != "" {
			p.Content = out
			p.ToolFenced = true
		} else {
			body := flattenToolResult(b.Content)
			if patch, rest, ok := resultPatch(p.ToolName, body); ok {
				change := core.RecordedPatch(p.ToolTarget, patch)
				p.ToolEdits = []core.ToolEdit{change}
				// Keep legacy readers' diff fence in sync with the preview.
				p.Content = fence("diff", change.Patch)
				if rest != "" {
					p.Content += "\n" + core.ToolOutput(rest)
				}
			} else {
				if body == "" && b.ID == "" {
					continue
				}
				p.Content = core.ToolOutput(body)
			}
		}
		parts = append(parts, a.finishTool(p, ev.Timestamp))
	}
	return parts
}

// OpenCode's shadow format puts a native patch before accompanying output.
// Only recognize this on edit operations. A Read may contain a literal diff.
func resultPatch(name, body string) (string, string, bool) {
	switch strings.ToLower(name) {
	case "edit", "write", "apply_patch", "multiedit":
	default:
		return "", "", false
	}
	head, rest, ok := strings.Cut(body, "\n")
	ticks, lang := strings.CutSuffix(head, "diff")
	if !ok || !lang || len(ticks) < 3 || strings.Trim(ticks, "`") != "" || !strings.HasPrefix(rest, "@@") {
		return "", "", false
	}
	patch, out, ok := strings.Cut(rest, "\n"+ticks)
	return patch, strings.TrimPrefix(out, "\n"), ok
}

func (a *Assembler) finishTool(p TurnPart, at time.Time) *TurnPart {
	tuID := p.ToolUseID
	if idx, ok := a.pendingTool[tuID]; ok && idx < len(a.cur.Parts) {
		delete(a.pendingTool, tuID)
		// Fill the placeholder in place, keeping the call's start time so the
		// card can show how long the tool ran.
		if start := a.cur.Parts[idx].Time; !start.IsZero() {
			p.Time = start
			if d := at.Sub(start); d > 0 {
				p.DurationMs = d.Milliseconds()
			}
		}
		a.cur.Parts[idx] = p
		return &a.cur.Parts[idx]
	}
	a.cur.Parts = append(a.cur.Parts, p)
	return &p
}

// A tool's result replaces the pending part in its original position.
func (a *Assembler) appendToolPlaceholder(id string, ts time.Time) {
	if _, dup := a.pendingTool[id]; dup || id == "" {
		return
	}
	ti := a.toolMap[id]
	a.pendingTool[id] = len(a.cur.Parts)
	ti.Type, ti.ToolUseID, ti.Time = "tool", id, ts
	a.cur.Parts = append(a.cur.Parts, ti)
}

// FeedLineParts is the multi-part entry point: one record can carry several
// display parts (e.g. an assistant line with a thinking block followed by
// text), and callers that stream parts live need each one.
func (a *Assembler) FeedLineParts(raw []byte) (completed []Turn, parts []*TurnPart) {
	ev, err := ParseLine(raw)
	if err != nil {
		return nil, nil
	}
	if ev.Type != "assistant" {
		return a.feed(ev)
	}
	blocks := assistantContentBlocks(ev.Message)
	if len(blocks) == 0 {
		return a.feed(ev)
	}
	a.touchAssistant(ev)
	collectToolUses(ev.Message, a.toolMap)
	addUsage(a.cur, ev.Message)
	// Preserve wire order. Publishing a tool before its preceding text
	// would split the live preview before the matching text can replace it.
	before := len(a.cur.Parts)
	for _, b := range blocks {
		if b.kind == "tool_use" {
			a.appendToolPlaceholder(b.id, ev.Timestamp)
		} else {
			a.cur.Parts = append(a.cur.Parts, TurnPart{Type: b.kind, Content: b.text, Time: ev.Timestamp})
		}
	}
	for i := before; i < len(a.cur.Parts); i++ {
		parts = append(parts, &a.cur.Parts[i])
	}
	return nil, parts
}

type contentBlock struct {
	kind string // "thinking" | "text" | "tool_use"
	text string
	id   string
}

// assistantContentBlocks extracts the displayable blocks of an assistant
// message in order. String content is one text block.
func assistantContentBlocks(msg json.RawMessage) []contentBlock {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return nil
	}
	var s string
	if err := json.Unmarshal(m.Content, &s); err == nil {
		if s == "" {
			return nil
		}
		return []contentBlock{{kind: "text", text: s}}
	}
	var blocks []struct {
		Type     string `json:"type"`
		ID       string `json:"id"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	}
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return nil
	}
	var out []contentBlock
	for _, b := range blocks {
		switch b.Type {
		case "tool_use":
			out = append(out, contentBlock{kind: "tool_use", id: b.ID})
		case "text":
			if b.Text != "" {
				out = append(out, contentBlock{kind: "text", text: b.Text})
			}
		case "thinking":
			if b.Thinking != "" {
				out = append(out, contentBlock{kind: "thinking", text: b.Thinking})
			}
		}
	}
	return out
}

// FeedLine parses one raw jsonl line and feeds it, the uniform entry point
// shared with other backends' assemblers (a malformed line is ignored).
func (a *Assembler) FeedLine(raw []byte) (completed []Turn, part *TurnPart) {
	ev, err := ParseLine(raw)
	if err != nil {
		return nil, nil
	}
	return a.Feed(ev)
}

// Model returns the model id of the in-progress assistant turn ("" if none).
func (a *Assembler) Model() string {
	if a.cur == nil {
		return ""
	}
	return a.cur.Model
}

// Flush commits and returns the in-progress assistant turn, or nil when there
// is none (or it gathered no parts). Call at end-of-input; a real user prompt
// flushes implicitly via Feed.
func (a *Assembler) Flush() *Turn {
	t := a.cur
	a.cur = nil
	if t == nil || len(t.Parts) == 0 {
		return nil
	}
	t.StampPartDurations()
	return t
}

// ReadTurns returns the user/assistant turns of the session at path, grouped
// so that each assistant turn is a single Turn with Parts (text blocks
// interleaved with tool call/result pairs). limit > 0 keeps only the most
// recent N turns. total is the turn count before that trim, so callers can
// tell whether older turns exist beyond the window.
func ReadTurns(path string, limit int) (turns []Turn, total int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	asm := NewAssembler()
	window := core.TurnWindow{Limit: limit}
	for sc.Scan() {
		completed, _ := asm.FeedLineParts(sc.Bytes())
		window.Add(completed...)
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	if t := asm.Flush(); t != nil {
		window.Add(*t)
	}
	turns, total = window.Result()
	return turns, total, nil
}

// collectToolUses records tool_use id→name+target from an assistant message.
func collectToolUses(msg json.RawMessage, dst map[string]toolInfo) {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return
	}
	var blocks []struct {
		Type  string          `json:"type"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
		Edits []core.ToolEdit `json:"toolEdits"`
	}
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return
	}
	for _, b := range blocks {
		if b.Type == "tool_use" && b.ID != "" && b.Name != "" {
			part := toolInfo{ToolName: b.Name, ToolTarget: toolTarget(b.Input)}
			part.RecordToolInput(b.Input)
			if len(b.Edits) > 0 {
				part.ToolEdits = b.Edits
				if b.Edits[0].Path != "" {
					part.ToolTarget = b.Edits[0].Path
				}
			}
			dst[b.ID] = part
		}
	}
}

// compactTaskNotification rewrites Claude Code's self-injected
// <task-notification> prompt (background task completion — one summary line
// plus a machine payload that dwarfs it) to the short form the TUI itself
// displays. Any other text passes through unchanged. This is a
// display/transcript transform only; the raw line stays on disk untouched.
func compactTaskNotification(text string) string {
	if !strings.HasPrefix(strings.TrimSpace(text), "<task-notification>") {
		return text
	}
	if s := xmlTagContent(text, "summary"); s != "" {
		return "[task notification] " + s
	}
	if s := xmlTagContent(text, "status"); s != "" {
		return "[task notification] background task " + s
	}
	return "[task notification]"
}

// xmlTagContent returns the trimmed text between the first <tag>…</tag> pair,
// or "" — a narrow scan for Claude Code's notification markup, not an XML
// parser.
func xmlTagContent(s, tag string) string {
	open, end := "<"+tag+">", "</"+tag+">"
	i := strings.Index(s, open)
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], end)
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(s[i+len(open) : i+j])
}

// extractUserText gets the text content from a real user message (not tool_result).
func extractUserText(msg json.RawMessage) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(m.Content, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(m.Content, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// extractAssistantText extracts only the text blocks from an assistant message,
// skipping tool_use and thinking blocks.
func extractAssistantText(msg json.RawMessage) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(m.Content, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func hasToolResult(msg json.RawMessage) bool {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(msg, &m); err != nil {
		return false
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return false
	}
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return true
		}
	}
	return false
}

type resultBlock struct {
	ExitCode *int            `json:"exitCode"`
	Type     string          `json:"type"`
	ID       string          `json:"tool_use_id"`
	Failed   bool            `json:"is_error"`
	Content  json.RawMessage `json:"content"`
}

func toolResults(msg json.RawMessage) []resultBlock {
	var m struct {
		Content []resultBlock `json:"content"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return nil
	}
	results := m.Content[:0]
	for _, b := range m.Content {
		if b.Type == "tool_result" {
			results = append(results, b)
		}
	}
	return results
}

func flattenToolResult(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		var parts []string
		for _, b := range blocks {
			switch b.Type {
			case "text":
				parts = append(parts, b.Text)
			case "image":
				parts = append(parts, "[Image]")
			case "document":
				parts = append(parts, "[Document]")
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// patchHunk is one hunk of a Claude Code structuredPatch. Its Lines already
// carry the unified-diff prefix (' ', '+', '-'), so they drop straight into a
// diff fence.
type patchHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// toolUseResultData decodes the shapes of toolUseResult we render richly. Edit
// and Write carry structuredPatch; Read carries File; Bash carries Stdout/
// Stderr. Unknown shapes leave every field zero and render() returns "".
type toolUseResultData struct {
	StructuredPatch []patchHunk `json:"structuredPatch"`
	File            *struct {
		Content string `json:"content"`
	} `json:"file"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

// render turns the structured payload into a fenced markdown block, or "" when
// the shape is not one we special-case (caller falls back to inline text).
func (t toolUseResultData) render() string {
	switch {
	case t.File != nil && t.File.Content != "":
		return fence("", core.ToolOutput(t.File.Content))
	case t.Stdout != "" || t.Stderr != "":
		out := t.Stdout
		if t.Stderr != "" {
			if out != "" {
				out += "\n"
			}
			out += "[stderr]\n" + t.Stderr
		}
		return fence("", core.ToolOutput(out))
	}
	return ""
}

// patchBody renders structuredPatch hunks as unified-diff text (no fence).
func patchBody(hunks []patchHunk) string {
	var b strings.Builder
	for i, h := range hunks {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, ln := range h.Lines {
			b.WriteByte('\n')
			b.WriteString(ln)
		}
	}
	return b.String()
}

// toolTarget picks the most informative argument to show beside a tool name: a
// file path, else a shell command (first line), else a search pattern.
func toolTarget(input json.RawMessage) string {
	if p := inputString(input, "file_path"); p != "" {
		return p
	}
	if cmd := inputString(input, "command"); cmd != "" {
		return firstLine(cmd)
	}
	if pat := inputString(input, "pattern"); pat != "" {
		return pat
	}
	return ""
}

// inputString reads a string field from a tool_use input object, "" if absent.
func inputString(input json.RawMessage, key string) string {
	if len(input) == 0 {
		return ""
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(input, &m); err != nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(m[key], &s); err != nil {
		return ""
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// fence wraps body in a markdown code fence whose backtick run is widened past
// any run inside body, so a payload containing ``` cannot close the block early.
func fence(lang, body string) string {
	longest, run := 0, 0
	for _, r := range body {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	ticks := strings.Repeat("`", max(3, longest+1))
	return ticks + lang + "\n" + body + "\n" + ticks
}
