// Package codexrollout parses OpenAI Codex CLI "rollout" session logs into the
// the backend-neutral core display model consumed by router, web, and agents.
//
// A rollout lives at ~/.codex/sessions/YYYY/MM/DD/rollout-<ts>-<uuid>.jsonl,
// one JSON object per line: {"timestamp","type","payload":{...}}. The first
// line is a session_meta carrying the session id, cwd, and start time. The
// conversation is reconstructed from the UI event stream (event_msg
// user_message / agent_message — the clean text the user saw) interleaved with
// the model-item stream's tool calls (response_item function_call /
// function_call_output, linked by call_id). A turn is finished by an event_msg
// task_complete, the analog of Claude Code's system/turn_duration marker.
//
// Codex ≥0.146 "paginated" rollouts (history_mode in session_meta) drop the
// user_message/agent_message events; their clean UI stream is event_msg
// item_completed UserMessage/AgentMessage items, handled alongside.
//
// Shared display and metadata types live in package core; this package owns
// only the Codex wire format and its projection into that contract.
package codexrollout

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/nexustar/usher/internal/core"
)

// line is the uniform envelope of every rollout record.
type line struct {
	Timestamp time.Time       `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// Codex can copy ancestor rollouts, including their session_meta records,
// immediately after a spawned thread's own header. Only the first header
// describes this thread. Keep all events unless Codex marks a history boundary.
type rolloutDecoder struct {
	seenHeader bool
	inherited  int
}

func (d *rolloutDecoder) decode(raw []byte) (line, bool) {
	if d.inherited > 0 {
		d.inherited--
		return line{}, false
	}
	// A malformed timestamp must not discard an event or its payload.
	var wire struct {
		Timestamp json.RawMessage `json:"timestamp"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return line{}, false
	}
	if wire.Type == "session_meta" {
		if d.seenHeader {
			return line{}, false
		}
		d.seenHeader = true
		var header struct {
			Start int `json:"subagent_history_start_ordinal"`
		}
		if json.Unmarshal(wire.Payload, &header) == nil && header.Start > 1 {
			// Ordinal zero is the thread's own header, already consumed.
			d.inherited = header.Start - 1
		}
	}
	l := line{Type: wire.Type, Payload: wire.Payload}
	if len(wire.Timestamp) != 0 {
		_ = json.Unmarshal(wire.Timestamp, &l.Timestamp)
	}
	return l, true
}

// uuidRe matches a v4/v7-shaped UUID; the session id is the UUID embedded at the
// end of the rollout filename (the leading timestamp also contains hyphens, so a
// plain split is ambiguous — anchor on the UUID pattern instead).
var uuidRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// SessionIDFromPath extracts the session UUID from a rollout filename, or "" if
// the name carries none (so discovery can cheaply key off the path).
func SessionIDFromPath(path string) string {
	return uuidRe.FindString(filepath.Base(path))
}

// envelope is the minimal rollout record shape for the line predicates below —
// unlike `line` it skips the timestamp, so a malformed timestamp can't fail an
// unrelated check.
type envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// IsTurnComplete reports whether a rollout line is the end-of-turn marker. The
// sender/tail layer uses it the same way it uses Claude's system/turn_duration:
// the signal that the model has truly finished, not merely emitted a message.
func IsTurnComplete(raw []byte) bool {
	var l envelope
	if err := json.Unmarshal(raw, &l); err != nil || l.Type != "event_msg" {
		return false
	}
	var p struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return false
	}
	// task_complete is the v1 wire name; turn_complete its announced v2 rename.
	return isTurnCompleteType(p.Type)
}

func isTurnCompleteType(t string) bool {
	return t == "task_complete" || t == "turn_complete"
}

// IsTurnAborted reports an explicit abort marker: the turn is over but no
// completion marker will follow. Error events are deliberately NOT matched —
// codex may retry and continue after one, and cutting a live turn short is
// worse than the wait it would save.
func IsTurnAborted(raw []byte) bool {
	var l envelope
	if err := json.Unmarshal(raw, &l); err != nil || l.Type != "event_msg" {
		return false
	}
	var p struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return false
	}
	switch p.Type {
	case "task_aborted", "turn_aborted", "task_cancelled", "turn_cancelled":
		return true
	default:
		return false
	}
}

// IsTurnActivity reports whether a rollout line is model output — proof a real
// turn is in flight. The records codex logs at submit time (turn_context, the
// user's own message) don't count: they appear whether or not the model runs.
func IsTurnActivity(raw []byte) bool {
	var l envelope
	if err := json.Unmarshal(raw, &l); err != nil {
		return false
	}
	switch l.Type {
	case "event_msg":
		var p struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(l.Payload, &p); err != nil {
			return false
		}
		// task_started (v1 wire name; turn_started its announced v2 rename) is
		// persisted at submit time, so the latch arms as soon as a turn begins.
		return p.Type == "task_started" || p.Type == "turn_started" ||
			strings.HasPrefix(p.Type, "agent_")
	case "response_item":
		var p struct {
			Type string `json:"type"`
			Role string `json:"role"`
		}
		if err := json.Unmarshal(l.Payload, &p); err != nil {
			return false
		}
		switch p.Type {
		case "message":
			return p.Role == "assistant"
		case "reasoning", "function_call", "function_call_output", "local_shell_call", "web_search_call", "custom_tool_call":
			return true
		}
	}
	return false
}

// ReadSessionMeta reads the lightweight descriptor: id/cwd/start from the
// session_meta header, last-activity from the final timestamped line, and a
// title from the first real user prompt.
func ReadSessionMeta(path string) (core.SessionMeta, error) {
	f, err := Open(path)
	if err != nil {
		return core.SessionMeta{}, err
	}
	defer f.Close()

	meta := core.SessionMeta{ID: SessionIDFromPath(path)}
	sc := newScanner(f)
	var decoder rolloutDecoder
	var firstPrompt string
	var execRun, automation bool
	var parentID string
	for sc.Scan() {
		l, ok := decoder.decode(sc.Bytes())
		if !ok {
			continue
		}
		if meta.StartedAt.IsZero() && !l.Timestamp.IsZero() {
			meta.StartedAt = l.Timestamp
		}
		if !l.Timestamp.IsZero() {
			meta.LastEventAt = l.Timestamp
		}
		switch l.Type {
		case "session_meta":
			var p struct {
				ID             string          `json:"id"`
				Cwd            string          `json:"cwd"`
				ParentThreadID string          `json:"parent_thread_id"`
				ThreadSource   string          `json:"thread_source"`
				ForkedFromID   string          `json:"forked_from_id"`
				Source         json.RawMessage `json:"source"`
				AgentNickname  string          `json:"agent_nickname"`
				AgentPath      string          `json:"agent_path"`
			}
			if err := json.Unmarshal(l.Payload, &p); err == nil {
				if p.ID != "" {
					meta.ID = p.ID
				}
				meta.Cwd = p.Cwd
				var origin string
				_ = json.Unmarshal(p.Source, &origin)
				// An ordinary fork can inherit the entire original prompt.
				parentID = p.ParentThreadID
				execRun = origin == "exec" && p.ForkedFromID == ""
				automation = (origin == "automation" || p.ThreadSource == "automation") && p.ForkedFromID == ""
				// Older rollouts put spawn metadata under source.subagent.
				// Review threads only record forked_from_id, which on its
				// own is also used for ordinary, independently resumable forks.
				var source struct {
					Subagent json.RawMessage `json:"subagent"`
				}
				_ = json.Unmarshal(p.Source, &source)
				var sub struct {
					Other string `json:"other"`
					Spawn struct {
						Parent string `json:"parent_thread_id"`
						Name   string `json:"agent_nickname"`
						Role   string `json:"agent_role"`
						Path   string `json:"agent_path"`
					} `json:"thread_spawn"`
				}
				var kind string
				_ = json.Unmarshal(source.Subagent, &sub)
				_ = json.Unmarshal(source.Subagent, &kind)
				// A worktree changes cwd, never ownership. A parent-only header
				// can identify a spawned thread, but our ordinary forks also
				// carry parent_thread_id alongside forked_from_id.
				parentOnly := !automation && !execRun && p.ParentThreadID != "" && p.ForkedFromID == "" && p.ThreadSource == ""
				meta.IsSubagent = p.ThreadSource == "subagent" || kind != "" || sub.Other != "" || sub.Spawn.Parent != "" || parentOnly
				if meta.IsSubagent {
					meta.ParentID = cmp.Or(p.ParentThreadID, sub.Spawn.Parent, p.ForkedFromID)
					meta.AgentName = cmp.Or(p.AgentNickname, sub.Spawn.Name, p.AgentPath, sub.Spawn.Path, sub.Spawn.Role, kind, sub.Other)
				}
			}
		case "response_item":
			if !meta.IsSubagent && !automation && !execRun && bytes.Contains(l.Payload, []byte("codex queue --thread")) {
				if key := monitorSetup(l.Payload, meta.ID); key != "" {
					meta.AutomationJobs = append(meta.AutomationJobs, key)
				}
			}
		case "event_msg":
			var usage struct {
				Type string `json:"type"`
				Info *struct {
					Last struct {
						Total int64 `json:"total_tokens"`
					} `json:"last_token_usage"`
					ContextWindow int64 `json:"model_context_window"`
				} `json:"info"`
			}
			if json.Unmarshal(l.Payload, &usage) == nil && usage.Type == "token_count" && usage.Info != nil {
				meta.Runtime.ContextTokens = usage.Info.Last.Total
				meta.Runtime.ContextWindow = usage.Info.ContextWindow
			}
			if msg, ok := userMessage(l.Payload); ok {
				if firstPrompt == "" {
					firstPrompt = msg
				}
				// user_message is codex's clean typed prompt — the sort key
				// (core.SessionMeta.LastInputAt).
				if !l.Timestamp.IsZero() {
					meta.LastInputAt = l.Timestamp
				}
			}
			// Paginated rollouts have no user_message events; their clean user
			// stream is item_completed UserMessage items (context envelopes
			// like the AGENTS.md injection are already excluded there).
			if msg, ok := completedUserMessage(l.Payload); ok {
				if firstPrompt == "" {
					firstPrompt = msg
				}
				if !l.Timestamp.IsZero() {
					meta.LastInputAt = l.Timestamp
				}
			}
		case "turn_context":
			var p struct {
				Model  string `json:"model"`
				Effort string `json:"effort"`
			}
			if json.Unmarshal(l.Payload, &p) == nil {
				meta.Runtime.MergeModel(p.Model, p.Effort)
			}
		}
	}
	if firstPrompt != "" {
		meta.Prompt = truncate(firstPrompt, 60)
	}
	if !meta.IsSubagent {
		meta.IsAutomation = automation
		if (execRun || automation) && !meta.ApplyAutomationMarker(firstPrompt) {
			if key := monitorKey(strings.TrimSpace(firstPrompt)); key != "" {
				meta.IsAutomation = true
				meta.AutomationKey = key
				meta.Title = truncate("Monitor "+key, 60)
			}
		}
		if meta.IsAutomation && parentID != "" && parentID != meta.ID {
			meta.ParentID = parentID
		}
	}
	return meta, sc.Err()
}

// Non-interactive runs also include ad hoc commands. Only recognize opt-in
// markers and the existing PR watcher's template, never a directory or cadence.
var monitorPrompt = regexp.MustCompile(`^Carry out one authorized monitoring pass on https://github\.com/([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+)/pull/([0-9]+)(?:[.\s]|$)`)

func monitorKey(prompt string) string {
	if match := monitorPrompt.FindStringSubmatch(prompt); match != nil {
		return match[1] + "#" + match[2]
	}
	return ""
}

// A legacy watch runs in a new thread. Use the script creation call in the
// original rollout, never a mention in chat, a tool result or the checkout.
func monitorSetup(payload json.RawMessage, id string) string {
	var call struct{ Type, Name, Arguments, Input string }
	if id == "" || json.Unmarshal(payload, &call) != nil {
		return ""
	}
	var cmd string
	switch {
	case call.Type == "function_call" && call.Name == "exec_command":
		var args struct{ Cmd string }
		if json.Unmarshal([]byte(call.Arguments), &args) != nil {
			return ""
		}
		cmd = args.Cmd
	case call.Type == "custom_tool_call" && call.Name == "apply_patch":
		cmd = call.Input
	default:
		return ""
	}
	if !strings.Contains(cmd, "codex exec ") || !strings.Contains(cmd, "codex queue --thread "+id+" ") {
		return ""
	}
	var key string
	for _, line := range strings.Split(cmd, "\n") {
		if k := monitorKey(strings.TrimSpace(strings.TrimPrefix(line, "+"))); k != "" {
			if key != "" && key != k {
				return ""
			}
			key = k
		}
	}
	return key
}

// ReadTurns returns the grouped user/assistant turns of the rollout at path,
// matching jsonl.ReadTurns' contract (limit>0 keeps the most recent N; total is
// the count before trimming).
func ReadTurns(path string, limit int) (turns []core.Turn, total int, err error) {
	f, err := Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	asm := NewAssembler()
	window := core.TurnWindow{Limit: limit}
	sc := newScanner(f)
	for sc.Scan() {
		completed, _ := asm.Feed(sc.Bytes())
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

// Assembler groups rollout lines into turns, mirroring jsonl.Assembler so a part
// streamed live and the same turn re-read from /transcript never disagree. Feed
// it raw lines in file order.
type Assembler struct {
	decoder rolloutDecoder
	cur     *core.Turn
	pending map[string]toolStash // call_id -> tool call awaiting its output
	seenMCP map[string]struct{}  // canonical/legacy/response-item deduplication
	model   string               // last model seen on a turn_context line (sticky)
}

type toolStash struct {
	name      string
	target    string
	skip      bool
	partIndex int // position of the running placeholder card, -1 if none
}

func NewAssembler() *Assembler {
	return &Assembler{pending: map[string]toolStash{}, seenMCP: map[string]struct{}{}}
}

// Feed consumes one rollout line. completed holds turns this line finished (a
// real user prompt flushes the in-progress assistant turn, then commits itself);
// part is set when the line appended a part to the in-progress assistant turn
// (the per-event increment a live stream publishes — a copy, not mutated later).
func (a *Assembler) Feed(raw []byte) (completed []core.Turn, part *core.TurnPart) {
	l, ok := a.decoder.decode(raw)
	if !ok {
		return nil, nil
	}
	switch l.Type {
	case "event_msg":
		return a.feedEvent(l)
	case "response_item":
		return nil, a.feedResponseItem(l)
	case "turn_context":
		a.feedTurnContext(l)
	}
	return nil, nil
}

// feedTurnContext captures the per-turn model Codex records on each turn_context
// line (the session_meta header carries only a provider). It's sticky: the model
// holds for subsequent turns until a later turn_context changes it.
func (a *Assembler) feedTurnContext(l line) {
	var p struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil || p.Model == "" {
		return
	}
	a.model = p.Model
	if a.cur != nil && a.cur.Model == "" {
		a.cur.Model = p.Model
	}
}

func (a *Assembler) feedEvent(l line) (completed []core.Turn, part *core.TurnPart) {
	var p struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		TurnID  string `json:"turn_id"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return nil, nil
	}
	switch p.Type {
	case "context_compacted":
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		return append(completed, core.Turn{
			Role:    "system",
			Content: "Context compacted",
			Time:    l.Timestamp,
		}), nil
	case "user_message":
		// Real user prompt — flush any in-progress assistant turn, then commit.
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		if p.Message != "" {
			completed = append(completed, core.Turn{
				Role:    "user",
				Content: p.Message,
				Time:    l.Timestamp,
			})
		}
		return completed, nil
	case "agent_message":
		if p.Message == "" {
			return nil, nil
		}
		a.ensureTurn(l.Timestamp)
		tp := core.TurnPart{Type: "text", Content: p.Message}
		a.cur.Parts = append(a.cur.Parts, tp)
		return nil, &tp
	case "mcp_tool_call_end":
		// The same call can also have item_completed and function_call_output
		// records. Keep a single result regardless of arrival order.
		return nil, a.mcpToolPart(l)
	case "item_completed":
		return a.completedItemPart(l)
	case "patch_apply_end":
		return nil, a.patchApplyPart(l)
	case "exec_command_end":
		return nil, a.execCommandPart(l)
	case "web_search_end":
		return nil, a.simpleEventToolPart(l, "WebSearch")
	case "image_generation_end":
		return nil, a.imageGenerationPart(l)
	case "view_image_tool_call":
		return nil, a.simpleEventToolPart(l, "ViewImage")
	case "dynamic_tool_call_response":
		return nil, a.dynamicToolPart(l)
	case "token_count":
		// token_count fires once per model response within the turn;
		// last_token_usage is that response's accounting. Sum them onto the
		// in-progress turn (usher's display unit is the turn, not the
		// response), mirroring jsonl's per-message sum. A token_count with no
		// turn in flight attaches nowhere.
		a.addUsage(l.Payload)
		return nil, nil
	case "task_complete", "turn_complete": // kept explicit for the switch; predicate is shared elsewhere
		// End-of-turn marker: stamp the turn with its turn_id (the fork point a
		// client passes back to ForkCopy) and flush the assistant turn it closes.
		if a.cur != nil {
			a.cur.UUID = p.TurnID
			a.cur.Touch(l.Timestamp)
		}
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		return completed, nil
	}
	return nil, nil
}

// addUsage sums one token_count event's last_token_usage into the in-progress
// turn's running total. The wire's input_tokens INCLUDES cached_input_tokens,
// but core.TokenUsage follows the Claude convention (Input is UNCACHED input,
// cache is separate), so normalize here: Input = input_tokens -
// cached_input_tokens (clamped at 0 for malformed wires), CacheRead =
// cached_input_tokens. Codex has no cache-write accounting, so CacheWrite
// stays zero.
func (a *Assembler) addUsage(payload json.RawMessage) {
	var p struct {
		Info *struct {
			Last *struct {
				Input  int64 `json:"input_tokens"`
				Output int64 `json:"output_tokens"`
				Cached int64 `json:"cached_input_tokens"`
			} `json:"last_token_usage"`
		} `json:"info"`
	}
	if err := json.Unmarshal(payload, &p); err != nil || p.Info == nil || p.Info.Last == nil || a.cur == nil {
		return
	}
	if a.cur.Usage == nil {
		a.cur.Usage = &core.TokenUsage{}
	}
	uncached := max(p.Info.Last.Input-p.Info.Last.Cached, 0)
	a.cur.Usage.Input += uncached
	a.cur.Usage.Output += p.Info.Last.Output
	a.cur.Usage.CacheRead += p.Info.Last.Cached
}

func (a *Assembler) appendTool(ts time.Time, name, target, body string) *core.TurnPart {
	a.ensureTurn(ts)
	tp := core.TurnPart{Type: "tool", ToolName: name, ToolTarget: target, Time: ts}
	setToolBody(&tp, body)
	a.cur.Parts = append(a.cur.Parts, tp)
	return &a.cur.Parts[len(a.cur.Parts)-1]
}

func (a *Assembler) runningTool(id string, stash toolStash) *core.TurnPart {
	if a.cur == nil || stash.partIndex < 0 || stash.partIndex >= len(a.cur.Parts) {
		return nil
	}
	part := &a.cur.Parts[stash.partIndex]
	if part.Type != "tool" || part.ToolUseID != id {
		return nil
	}
	return part
}

func (a *Assembler) patchApplyPart(l line) *core.TurnPart {
	var p struct {
		Stdout  string `json:"stdout"`
		Stderr  string `json:"stderr"`
		Success *bool  `json:"success"`
		Status  string `json:"status"`
		Changes map[string]struct {
			UnifiedDiff string `json:"unified_diff"`
		} `json:"changes"`
	}
	if json.Unmarshal(l.Payload, &p) != nil {
		return nil
	}
	paths := make([]string, 0, len(p.Changes))
	for path := range p.Changes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var out strings.Builder
	var edits []core.ToolEdit
	for _, path := range paths {
		change := core.RecordedPatch(path, p.Changes[path].UnifiedDiff)
		edits = append(edits, change)
		d := change.Patch
		if d != "" {
			out.WriteString(fenceLang("diff", d))
			out.WriteByte('\n')
		}
	}
	if p.Stdout != "" {
		out.WriteString(fence(core.ToolOutput(p.Stdout)))
		out.WriteByte('\n')
	}
	if p.Stderr != "" {
		out.WriteString(fence(core.ToolOutput("[stderr]\n" + p.Stderr)))
		out.WriteByte('\n')
	}
	body := strings.TrimRight(out.String(), "\n")
	if body == "" && p.Status != "" {
		body = fence(core.ToolOutput(p.Status))
	}
	// Keep the fenced rendering for transcript clients, and preserve path
	// boundaries even for names containing commas or edits without a diff.
	part := a.appendTool(l.Timestamp, "Edit", strings.Join(paths, ", "), "")
	if body != "" {
		part.Content = body
		part.ToolFenced = true
	}
	part.Failed = (p.Success != nil && !*p.Success) || p.Status == "failed"
	part.ToolEdits = edits
	return part
}

func (a *Assembler) execCommandPart(l line) *core.TurnPart {
	var p struct {
		Command          []string `json:"command"`
		AggregatedOutput string   `json:"aggregated_output"`
		Stdout           string   `json:"stdout"`
		Stderr           string   `json:"stderr"`
		ExitCode         *int     `json:"exit_code"`
		Cwd              string   `json:"cwd"`
	}
	if json.Unmarshal(l.Payload, &p) != nil {
		return nil
	}
	body := p.AggregatedOutput
	if body == "" {
		body = p.Stdout
		if p.Stderr != "" {
			if body != "" && !strings.HasSuffix(body, "\n") {
				body += "\n"
			}
			body += "[stderr]\n" + p.Stderr
		}
	}
	part := a.appendTool(l.Timestamp, "Shell", strings.Join(p.Command, " "), body)
	if p.Cwd != "" {
		part.ToolDetail = "In " + p.Cwd
	}
	if p.ExitCode != nil {
		part.RecordExit(*p.ExitCode)
	}
	return part
}

func (a *Assembler) simpleEventToolPart(l line, name string) *core.TurnPart {
	var p struct {
		Query  string          `json:"query"`
		Path   string          `json:"path"`
		Action json.RawMessage `json:"action"`
	}
	if json.Unmarshal(l.Payload, &p) != nil {
		return nil
	}
	target := p.Query
	if target == "" {
		target = p.Path
	}
	body := ""
	if len(p.Action) > 0 && string(p.Action) != "null" {
		body = string(p.Action)
	}
	return a.appendTool(l.Timestamp, name, target, body)
}

func (a *Assembler) imageGenerationPart(l line) *core.TurnPart {
	var p struct {
		Status        string `json:"status"`
		RevisedPrompt string `json:"revised_prompt"`
		SavedPath     string `json:"saved_path"`
	}
	if json.Unmarshal(l.Payload, &p) != nil {
		return nil
	}
	body := p.Status
	if p.RevisedPrompt != "" {
		body = strings.TrimSpace(body + "\n" + p.RevisedPrompt)
	}
	part := a.appendTool(l.Timestamp, "ImageGeneration", p.SavedPath, body)
	part.Failed = p.Status == "failed"
	return part
}

// Project only the displayable part of a tool block. Binary payloads can
// be large and should never end up as base64 text in the transcript.
type outputBlock struct{ Type, Text string }

func outputTexts(blocks []outputBlock) []string {
	var texts []string
	for _, b := range blocks {
		switch {
		case b.Text != "":
			texts = append(texts, b.Text)
		case b.Type == "input_image" || b.Type == "image":
			texts = append(texts, "[Image]")
		case b.Type == "audio":
			texts = append(texts, "[Audio]")
		}
	}
	return texts
}

func (a *Assembler) dynamicToolPart(l line) *core.TurnPart {
	var p struct {
		Namespace    string                     `json:"namespace"`
		Tool         string                     `json:"tool"`
		Arguments    map[string]json.RawMessage `json:"arguments"`
		ContentItems []outputBlock              `json:"content_items"`
		Error        string                     `json:"error"`
	}
	if json.Unmarshal(l.Payload, &p) != nil || p.Tool == "" {
		return nil
	}
	name := p.Tool
	if p.Namespace != "" {
		name = p.Namespace + "__" + name
	}
	body := outputTexts(p.ContentItems)
	if p.Error != "" {
		body = append(body, p.Error)
	}
	part := a.appendTool(l.Timestamp, name, toolTargetMap(p.Arguments), strings.Join(body, "\n"))
	part.Failed = p.Error != ""
	return part
}

func (a *Assembler) mcpToolPart(l line) *core.TurnPart {
	var p struct {
		CallID     string `json:"call_id"`
		Invocation struct {
			Server    string                     `json:"server"`
			Tool      string                     `json:"tool"`
			Arguments map[string]json.RawMessage `json:"arguments"`
		} `json:"invocation"`
		Result struct {
			Err json.RawMessage `json:"Err"`
			OK  *struct {
				IsError bool          `json:"isError"`
				Content []outputBlock `json:"content"`
			} `json:"Ok"`
		} `json:"result"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil || p.Invocation.Tool == "" {
		return nil
	}
	if !a.markMCP(p.CallID) {
		return nil
	}
	var texts []string
	if p.Result.OK != nil {
		texts = outputTexts(p.Result.OK.Content)
	}
	failed := len(p.Result.Err) > 0 && string(p.Result.Err) != "null"
	if failed {
		var msg string
		if json.Unmarshal(p.Result.Err, &msg) != nil {
			var err struct{ Message string }
			_ = json.Unmarshal(p.Result.Err, &err)
			msg = err.Message
		}
		if msg != "" {
			texts = append(texts, msg)
		}
	}
	part := a.appendMCPPart(l.Timestamp, p.CallID, p.Invocation.Server, p.Invocation.Tool, p.Invocation.Arguments, texts)
	part.Failed = failed || p.Result.OK != nil && p.Result.OK.IsError
	return part
}

// completedItem is the item payload of an event_msg item_completed line.
type completedItem struct {
	ID        string               `json:"id"`
	Delivery  string               `json:"delivery"`
	Questions []core.AsyncQuestion `json:"questions"`
	Type      string               `json:"type"`
	Content   []struct {
		Text string `json:"text"`
	} `json:"content"`
}

// text joins the item's text blocks; empty when the item carries none.
func (it completedItem) text() string {
	var texts []string
	for _, c := range it.Content {
		if strings.TrimSpace(c.Text) != "" {
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// completedItemPart dispatches event_msg item_completed lines. Paginated
// rollouts (Codex ≥0.146, history_mode "paginated") carry no
// user_message/agent_message events at all — their clean UI text stream is
// item_completed UserMessage/AgentMessage items, so those drive turn grouping
// there the way the legacy events do in older rollouts. ContextCompaction is
// the paginated analog of the context_compacted event. MCP tool calls keep
// their existing normalization; every other item type (Reasoning,
// CommandExecution, FileChange, …) duplicates a response_item the assembler
// already renders and is ignored.
func (a *Assembler) completedItemPart(l line) (completed []core.Turn, part *core.TurnPart) {
	var p struct {
		Item   completedItem `json:"item"`
		TurnID string        `json:"turn_id"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return nil, nil
	}
	switch p.Item.Type {
	case "UserMessage":
		// Real user prompt — flush any in-progress assistant turn, then commit.
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		if text := p.Item.text(); text != "" {
			completed = append(completed, core.Turn{
				Role:    "user",
				Content: text,
				Time:    l.Timestamp,
			})
		}
		return completed, nil
	case "AgentMessage", "agentMessage":
		text := p.Item.text()
		// The function result only acknowledges delivery. The user can
		// answer separately, even after the current turn finishes.
		part := core.TurnPart{Type: "text", Content: text}
		if p.Item.Delivery == "async" && p.Item.ID != "" && len(p.Item.Questions) > 0 {
			part.QuestionID, part.QuestionTurn, part.Questions = p.Item.ID, p.TurnID, p.Item.Questions
			if text == "" {
				var lines []string
				for _, q := range part.Questions {
					lines = append(lines, q.Title)
					for _, option := range q.Options {
						lines = append(lines, "- "+option)
					}
				}
				part.Content = strings.TrimSpace(strings.Join(lines, "\n"))
			}
		}
		if part.Content == "" {
			return nil, nil
		}
		a.ensureTurn(l.Timestamp)
		a.cur.Parts = append(a.cur.Parts, part)
		return nil, &part
	case "ContextCompaction":
		if t := a.Flush(); t != nil {
			completed = append(completed, *t)
		}
		return append(completed, core.Turn{
			Role:    "system",
			Content: "Context compacted",
			Time:    l.Timestamp,
		}), nil
	default:
		return nil, a.completedMCPToolPart(l)
	}
}

func (a *Assembler) completedMCPToolPart(l line) *core.TurnPart {
	var p struct {
		Item struct {
			Type      string                     `json:"type"`
			ID        string                     `json:"id"`
			Server    string                     `json:"server"`
			Tool      string                     `json:"tool"`
			Arguments map[string]json.RawMessage `json:"arguments"`
			Result    *struct {
				IsError bool          `json:"isError"`
				Content []outputBlock `json:"content"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"item"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil || (p.Item.Type != "mcp_tool_call" && p.Item.Type != "McpToolCall") || p.Item.Tool == "" {
		return nil
	}
	if !a.markMCP(p.Item.ID) {
		return nil
	}
	var texts []string
	if p.Item.Result != nil {
		texts = outputTexts(p.Item.Result.Content)
	}
	if p.Item.Error != nil && p.Item.Error.Message != "" {
		texts = append(texts, p.Item.Error.Message)
	}
	part := a.appendMCPPart(l.Timestamp, p.Item.ID, p.Item.Server, p.Item.Tool, p.Item.Arguments, texts)
	part.Failed = p.Item.Error != nil || p.Item.Result != nil && p.Item.Result.IsError
	return part
}

func (a *Assembler) markMCP(callID string) bool {
	if callID == "" {
		return true
	}
	if _, ok := a.seenMCP[callID]; ok {
		return false
	}
	a.seenMCP[callID] = struct{}{}
	return true
}

func (a *Assembler) appendMCPPart(ts time.Time, id, server, tool string, arguments map[string]json.RawMessage, texts []string) *core.TurnPart {
	name := tool
	if server != "" {
		name = "mcp__" + server + "__" + tool
	}
	target := toolTargetMap(arguments)
	body := strings.Join(texts, "\n")
	if stash, ok := a.pending[id]; ok {
		if target == "" {
			target = stash.target
		}
		if part := a.runningTool(id, stash); part != nil {
			a.cur.Touch(ts)
			part.ToolName, part.ToolTarget = name, target
			setToolBody(part, body)
			return part
		}
	}
	part := a.appendTool(ts, name, target, body)
	part.ToolUseID = id
	return part
}

// feedResponseItem handles the model-item stream. Only tool calls/outputs are
// taken from here; message text is sourced from the cleaner event_msg stream.
func (a *Assembler) feedResponseItem(l line) (part *core.TurnPart) {
	var p struct {
		Type      string          `json:"type"`
		Name      string          `json:"name"`
		Namespace string          `json:"namespace"`
		Arguments string          `json:"arguments"`
		Input     string          `json:"input"`
		CallID    string          `json:"call_id"`
		Output    json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(l.Payload, &p); err != nil {
		return nil
	}
	switch p.Type {
	case "reasoning":
		// Reasoning summaries are the displayable trace of the model's
		// intermediate thinking (the raw chain stays encrypted). Emit them as
		// thinking parts, collapsed by default in the web UI.
		var r struct {
			Summary []struct {
				Text string `json:"text"`
			} `json:"summary"`
		}
		if json.Unmarshal(l.Payload, &r) != nil {
			return nil
		}
		var texts []string
		for _, s := range r.Summary {
			if strings.TrimSpace(s.Text) != "" {
				texts = append(texts, s.Text)
			}
		}
		if len(texts) == 0 {
			return nil
		}
		a.ensureTurn(l.Timestamp)
		tp := core.TurnPart{Type: "thinking", Content: strings.Join(texts, "\n\n")}
		a.cur.Parts = append(a.cur.Parts, tp)
		return &tp
	case "function_call":
		if p.Name == "request_user_input_async" {
			a.pending[p.CallID] = toolStash{skip: true, partIndex: -1}
			return nil
		}
		if _, done := a.seenMCP[p.CallID]; done {
			return nil
		}
		// Stand up an empty card immediately — long-running commands stay
		// visible for their whole run instead of appearing at completion.
		name := prettyToolName(p.Name)
		if p.Namespace != "" {
			name = p.Namespace + "__" + p.Name
		}
		target := toolTarget(p.Arguments)
		// A running image placeholder would fetch an unfinished file and
		// could send the same image twice to a messaging frontend.
		if core.IsImageTool(name) {
			a.pending[p.CallID] = toolStash{name: name, target: target, partIndex: -1}
			return nil
		}
		a.ensureTurn(l.Timestamp)
		tp := core.TurnPart{Type: "tool", ToolName: name, ToolTarget: target, ToolUseID: p.CallID}
		tp.RecordToolInput([]byte(p.Arguments))
		a.cur.Parts = append(a.cur.Parts, tp)
		a.pending[p.CallID] = toolStash{name: name, target: target, partIndex: len(a.cur.Parts) - 1}
		return &tp
	case "custom_tool_call":
		target := customExecTarget(p.Input)
		name := prettyToolName(p.Name)
		skip := customCallHasCanonicalEvent(p.Name, p.Input)
		if skip {
			// A canonical event elsewhere renders this call (e.g. apply_patch);
			// no placeholder, or it would dangle as an eternally-running card.
			a.pending[p.CallID] = toolStash{name: name, target: target, skip: true, partIndex: -1}
			return nil
		}
		a.ensureTurn(l.Timestamp)
		tp := core.TurnPart{Type: "tool", ToolName: name, ToolTarget: target, ToolUseID: p.CallID}
		a.cur.Parts = append(a.cur.Parts, tp)
		a.pending[p.CallID] = toolStash{name: name, target: target, partIndex: len(a.cur.Parts) - 1}
		return &tp
	case "function_call_output", "custom_tool_call_output":
		stash, known := a.pending[p.CallID]
		delete(a.pending, p.CallID)
		if stash.skip || (!known && p.Type == "custom_tool_call_output") {
			return nil
		}
		if _, done := a.seenMCP[p.CallID]; done {
			return nil
		}
		if strings.HasPrefix(stash.name, "mcp__") || core.IsImageTool(stash.name) {
			a.markMCP(p.CallID)
			// Some rollouts encode the MCP content array as a JSON string.
			var encoded string
			var blocks []outputBlock
			if json.Unmarshal(p.Output, &encoded) == nil && json.Unmarshal([]byte(encoded), &blocks) == nil && len(blocks) > 0 {
				p.Output = json.RawMessage(encoded)
			}
		}
		a.ensureTurn(l.Timestamp)
		if known {
			if part := a.runningTool(p.CallID, stash); part != nil {
				recordOutput(part, p.Output)
				return part
			}
		}
		tp := core.TurnPart{Type: "tool", ToolUseID: p.CallID, ToolName: stash.name, ToolTarget: stash.target}
		recordOutput(&tp, p.Output)
		a.cur.Parts = append(a.cur.Parts, tp)
		return &tp
	}
	return nil
}

// FeedLine is Feed under the name the cross-backend assembler interface expects
// (jsonl.Assembler exposes the same method), so the router can drive either.
func (a *Assembler) FeedLine(raw []byte) (completed []core.Turn, part *core.TurnPart) {
	return a.Feed(raw)
}

// Model returns the most recent model seen on a turn_context line, or "" before
// the first one (the session_meta header carries only a provider, not the model).
func (a *Assembler) Model() string { return a.model }

func (a *Assembler) ensureTurn(ts time.Time) {
	if a.cur == nil {
		a.cur = &core.Turn{Role: "assistant", Time: ts, Model: a.model}
	}
	a.cur.Touch(ts)
}

// Flush commits and returns the in-progress assistant turn, or nil when there is
// none (or it gathered no parts). Call at end-of-input; a user prompt or
// task_complete flushes implicitly via Feed.
func (a *Assembler) Flush() *core.Turn {
	t := a.cur
	a.cur = nil
	if t == nil || len(t.Parts) == 0 {
		return nil
	}
	return t
}

// --- payload helpers ---

// userMessage returns the text of an event_msg user_message payload.
func userMessage(payload json.RawMessage) (string, bool) {
	var p struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(payload, &p); err != nil || p.Type != "user_message" {
		return "", false
	}
	return p.Message, p.Message != ""
}

// completedUserMessage returns the text of an event_msg item_completed payload
// carrying a UserMessage item (the paginated rollouts' user-prompt stream).
func completedUserMessage(payload json.RawMessage) (string, bool) {
	var p struct {
		Type string        `json:"type"`
		Item completedItem `json:"item"`
	}
	if err := json.Unmarshal(payload, &p); err != nil || p.Type != "item_completed" || p.Item.Type != "UserMessage" {
		return "", false
	}
	text := p.Item.text()
	return text, text != ""
}

// toolTarget pulls the most informative argument out of a function_call's
// arguments (itself a JSON-encoded string): a shell command, else a file path.
func toolTarget(arguments string) string {
	if arguments == "" {
		return ""
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &m); err != nil {
		return ""
	}
	return toolTargetMap(m)
}

func toolTargetMap(m map[string]json.RawMessage) string {
	for _, key := range []string{"cmd", "command", "file_path", "path"} {
		if raw, ok := m[key]; ok {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && s != "" {
				return firstLine(s)
			}
		}
	}
	return ""
}

// The command envelope is metadata. Never infer a failure from a log line
// in the body, even when a command prints another tool's output.
func recordOutput(part *core.TurnPart, output json.RawMessage) {
	body := renderOutputBody(output)
	if header, rest, ok := strings.Cut(body, "\nOutput:\n"); ok && (strings.HasPrefix(header, "Command: ") || strings.HasPrefix(header, "Chunk ID: ") || strings.HasPrefix(header, "Wall time: ")) {
		for _, line := range strings.Split(header, "\n") {
			if value, ok := strings.CutPrefix(line, "Process exited with code "); ok {
				if code, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
					part.RecordExit(code)
				}
			} else if value, ok := strings.CutPrefix(line, "Wall time: "); ok {
				if d, err := time.ParseDuration(strings.TrimSuffix(value, " seconds") + "s"); err == nil && d > 0 {
					part.DurationMs = d.Milliseconds()
				}
			} else if strings.HasPrefix(line, "Process running with session ID ") {
				if part.ToolDetail != "" {
					part.ToolDetail += " · "
				}
				part.ToolDetail += line
			}
		}
		body = rest
	}
	setToolBody(part, body)
}

func setToolBody(part *core.TurnPart, body string) {
	part.Content = "(no output)"
	if body != "" {
		part.ToolFenced = true
		part.Content = fence(core.ToolOutput(body))
	}
}

func renderOutputBody(output json.RawMessage) string {
	if len(output) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(output, &s) == nil {
		return s
	}
	var items []outputBlock
	if json.Unmarshal(output, &items) == nil {
		if texts := outputTexts(items); len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return string(output)
}

var customCmdRe = regexp.MustCompile(`(?s)\b(?:cmd|command)\s*:\s*("(?:\\.|[^"\\])*")`)

func customExecTarget(input string) string {
	m := customCmdRe.FindStringSubmatch(input)
	if len(m) != 2 {
		return ""
	}
	var command string
	if json.Unmarshal([]byte(m[1]), &command) != nil {
		return ""
	}
	return firstLine(command)
}

func customCallHasCanonicalEvent(name, input string) bool {
	if name != "exec" {
		return false
	}
	for _, marker := range []string{"tools.apply_patch", "tools.mcp__", "tools.image_gen__", "tools.web__"} {
		if strings.Contains(input, marker) {
			return true
		}
	}
	return false
}

// prettyToolName maps Codex's internal tool names to friendlier labels; unknown
// names pass through unchanged (low-maintenance, honest about new tools).
func prettyToolName(name string) string {
	switch name {
	case "exec", "exec_command", "shell", "local_shell":
		return "Shell"
	case "apply_patch":
		return "Edit"
	case "":
		return ""
	default:
		return name
	}
}

// Open opens a session log, transparently decoding zstd when the path ends
// .zst or .zstd (Codex ≥0.137 compresses cold rollouts to .jsonl.zst; dsh
// writes generation logs as .jsonl.zstd). A torn trailing frame degrades to a
// clean EOF, like a torn trailing plain line. Caller closes the ReadCloser.
func Open(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".zst") && !strings.HasSuffix(path, ".zstd") {
		return f, nil
	}
	zr, err := zstd.NewReader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &zstRollout{r: tornTail{zr.IOReadCloser()}, zr: zr, f: f}, nil
}

// zstRollout couples a zstd decoder to the file it reads so Close releases
// both (the decoder's own Close leaves the underlying reader alone).
type zstRollout struct {
	r  io.Reader
	zr *zstd.Decoder
	f  *os.File
}

func (z *zstRollout) Read(p []byte) (int, error) { return z.r.Read(p) }

func (z *zstRollout) Close() error {
	z.zr.Close()
	return z.f.Close()
}

// tornTail turns a truncated final zstd frame into a clean EOF, mirroring how
// the plain path tolerates a torn trailing line: the decoder has already
// emitted every complete frame, and the partial tail — like a partial last
// line — is dropped by the JSON parse downstream.
type tornTail struct{ r io.Reader }

func (t tornTail) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	return n, err
}

func newScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	// session_meta (base_instructions) and large tool outputs blow past 64K.
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	return sc
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// fence wraps body in a markdown code fence widened past any backtick run inside
// body, so a payload containing ``` cannot close the block early.
func fence(body string) string {
	return fenceLang("", body)
}

func fenceLang(lang, body string) string {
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
