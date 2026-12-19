package kimi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/acpsession"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

// Transcript reads Kimi Code 2.x agents/<id>/wire.jsonl. The prompt and
// committed loop events are authoritative. context.append_message also
// contains prompt copies, system injections and replayed model context.
type Transcript struct{}

type block struct {
	Type, Text, Think string
}

type taskInfo struct {
	ParentToolCallID, Status string
	ExitCode                 *int
}

type record struct {
	Info                       taskInfo
	Type, AgentID              string
	ModelAlias, ThinkingEffort string
	Reason, UsageScope         string
	Time                       int64
	Input                      json.RawMessage
	Origin                     struct{ Kind string }
	Usage                      struct{ InputOther, InputCacheRead, InputCacheCreation, Output int64 }
	Error                      struct{ Message string }
	Event                      struct {
		Type, Name, ToolCallID string
		Part                   block
		Args                   json.RawMessage
		StartedAt, DurationMs  int64
		Result                 struct {
			Output     json.RawMessage
			IsError    bool
			Note       string
			DurationMs *int64
		}
	}
}

func timestamp(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func content(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image_url", "image":
			parts = append(parts, "[Image]")
		case "video_url", "video":
			parts = append(parts, "[Video]")
		}
	}
	return strings.Join(parts, "\n")
}

func wireAgent(path string) string {
	dir := filepath.Dir(path)
	if filepath.Base(filepath.Dir(dir)) == "agents" {
		return filepath.Base(dir)
	}
	return "main"
}

// A wire may contain relayed events from another agent. Keep those out
// of both the main conversation and each individual child transcript.
func (e *record) matches(id string) bool {
	return e.AgentID == "" || e.AgentID == id || id == "" && e.AgentID == "main"
}

func (e *record) userText() string {
	if e.Type != "turn.prompt" || (e.Origin.Kind != "" && e.Origin.Kind != "user") {
		return ""
	}
	return content(e.Input)
}

func (e *record) updateRuntime(rt *core.SessionRuntime) {
	switch e.Type {
	case "profile.bind", "config.update":
		if e.ModelAlias != "" {
			rt.Model = e.ModelAlias
		}
		if e.ThinkingEffort != "" {
			rt.Effort = e.ThinkingEffort
		}
	case "usage.record":
		if e.UsageScope == "" || e.UsageScope == "turn" {
			rt.ContextTokens = e.Usage.InputOther + e.Usage.InputCacheRead + e.Usage.InputCacheCreation + e.Usage.Output
		}
	}
}

func scan(path string, tailBytes int64, visit func([]byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if tailBytes > 0 {
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.Size() > tailBytes {
			if _, err = f.Seek(-tailBytes, io.SeekEnd); err != nil {
				return err
			}
			// A partial first record will be discarded by the JSON decoder.
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		visit(sc.Bytes())
	}
	return sc.Err()
}

// ReadMeta reads the true cwd from the session descriptor. Directory
// names are hashed and are never interpreted as filesystem paths.
func ReadMeta(path string) (core.SessionMeta, error) {
	dir := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return core.SessionMeta{}, err
	}
	var state struct {
		ID, Cwd, Title string
		Archived       bool
		CreatedAt      int64
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return core.SessionMeta{}, err
	}
	if state.Archived {
		return core.SessionMeta{}, nil
	}
	meta := core.SessionMeta{ID: state.ID, Cwd: state.Cwd, Title: state.Title, StartedAt: timestamp(state.CreatedAt)}
	if id := wireAgent(path); id != "main" {
		meta.ParentID, meta.ID, meta.IsSubagent = state.ID, state.ID+"::"+id, true
		meta.Title = ""
		meta.StartedAt = time.Time{}
	}
	err = readMetadata(path, 0, &meta)
	if meta.Title == "" {
		title := []rune(meta.Prompt)
		meta.Title = string(title[:min(72, len(title))])
	}
	return meta, err
}

// ReadMetaTail refreshes volatile runtime fields for a known session.
// Repeated tool updates only need the latest model and usage records.
func ReadMetaTail(path string) (core.SessionMeta, error) {
	var meta core.SessionMeta
	err := readMetadata(path, 256<<10, &meta)
	return meta, err
}

func readMetadata(path string, tailBytes int64, meta *core.SessionMeta) error {
	id := wireAgent(path)
	return scan(path, tailBytes, func(line []byte) {
		// Tool definitions and system snapshots can be much larger than
		// the user-visible transcript. Skip them without decoding.
		if !bytes.Contains(line, []byte(`"turn.prompt"`)) && !bytes.Contains(line, []byte(`"profile.bind"`)) &&
			!bytes.Contains(line, []byte(`"config.update"`)) && !bytes.Contains(line, []byte(`"usage.record"`)) {
			return
		}
		var e record
		if json.Unmarshal(line, &e) != nil || !e.matches(id) {
			return
		}
		e.updateRuntime(&meta.Runtime)
		if text := e.userText(); text != "" {
			if meta.Prompt == "" {
				meta.Prompt = text
				if meta.IsSubagent {
					meta.StartedAt = timestamp(e.Time)
				}
			}
			meta.LastInputAt = timestamp(e.Time)
		}
	})
}

func (Transcript) ReadTurns(path string, limit int) ([]core.Turn, int, error) {
	a := assembler{agentID: wireAgent(path), tasks: make(map[string]taskInfo)}
	w := core.TurnWindow{Limit: limit}
	err := scan(path, 0, func(line []byte) {
		done, _ := a.FeedLine(line)
		w.Add(done...)
	})
	if err != nil {
		return nil, 0, err
	}
	if t := a.Flush(); t != nil {
		w.Add(*t)
	}
	turns, n := w.Result()
	// A background command can exit several turns after a successful launch.
	// Join only explicit task results, never infer success from the launch.
	for _, t := range turns {
		for j := range t.Parts {
			p := &t.Parts[j]
			info, ok := a.tasks[p.ToolUseID]
			if !ok {
				continue
			}
			status := "Background task · " + info.Status
			if info.Status == "running" {
				status = "Background task · No final status recorded"
			}
			if info.ExitCode != nil {
				status += fmt.Sprintf(" · Exit %d", *info.ExitCode)
			}
			if p.ToolDetail != "" {
				status += " · " + p.ToolDetail
			}
			p.ToolDetail = status
			p.Failed = p.Failed || info.Status == "failed" || info.ExitCode != nil && *info.ExitCode != 0
		}
	}
	return turns, n, nil
}

func (Transcript) NewAssembler() backend.Assembler { return &assembler{} }

func (Transcript) IsTurnComplete(raw []byte) bool {
	var r record
	return json.Unmarshal(raw, &r) == nil && r.Type == "prompt.completed"
}
func (Transcript) IsTurnAborted(raw []byte) bool {
	var r record
	return json.Unmarshal(raw, &r) == nil && r.Type == "prompt.completed" && (r.Reason == "cancelled" || r.Reason == "interrupted" || r.Reason == "aborted")
}

type assembler struct {
	agentID string
	rt      core.SessionRuntime
	cur     *core.Turn
	tools   map[string]int
	tasks   map[string]taskInfo
}

func (a *assembler) Model() string { return a.rt.Model }
func (a *assembler) Flush() *core.Turn {
	t := a.cur
	a.cur = nil
	a.tools = nil
	if t == nil || len(t.Parts) == 0 {
		return nil
	}
	return t
}
func (a *assembler) done() []core.Turn {
	if t := a.Flush(); t != nil {
		return []core.Turn{*t}
	}
	return nil
}

func (a *assembler) assistant(at time.Time) *core.Turn {
	if a.cur == nil {
		a.cur = &core.Turn{Role: "assistant", Time: at, Model: a.rt.Model}
		a.tools = make(map[string]int)
	}
	a.cur.Touch(at)
	return a.cur
}

func (a *assembler) FeedLine(line []byte) ([]core.Turn, *core.TurnPart) {
	var e record
	if json.Unmarshal(line, &e) != nil || !e.matches(a.agentID) {
		return nil, nil
	}
	at := timestamp(e.Time)
	e.updateRuntime(&a.rt)
	switch e.Type {
	case "task.started", "task.terminated":
		if a.tasks != nil && e.Info.ParentToolCallID != "" {
			a.tasks[e.Info.ParentToolCallID] = e.Info
		}
	case "turn.prompt":
		if text := e.userText(); text != "" {
			return append(a.done(), core.Turn{Role: "user", Content: text, Time: at}), nil
		}
	case "context.append_loop_event":
		return nil, a.loop(&e, at)
	case "usage.record":
		if e.UsageScope == "" || e.UsageScope == "turn" {
			t := a.assistant(at)
			if t.Usage == nil {
				t.Usage = &core.TokenUsage{}
			}
			t.Usage.Input += e.Usage.InputOther
			t.Usage.CacheRead += e.Usage.InputCacheRead
			t.Usage.CacheWrite += e.Usage.InputCacheCreation
			t.Usage.Output += e.Usage.Output
		}
	case "turn.ended":
		msg := ""
		switch e.Reason {
		case "failed":
			msg = e.Error.Message
		case "interrupted", "cancelled", "aborted":
			msg = "— stopped —"
		}
		if msg != "" {
			t := a.assistant(at)
			t.Parts = append(t.Parts, core.TurnPart{Type: "text", Content: msg, Time: at, Failed: e.Reason == "failed"})
		}
		a.cur.Touch(at)
	case "prompt.completed":
		a.cur.Touch(at)
		return a.done(), nil
	}
	return nil, nil
}

func (a *assembler) loop(e *record, at time.Time) *core.TurnPart {
	ev := e.Event
	part := core.TurnPart{Time: at}
	switch ev.Type {
	case "content.part":
		if ev.StartedAt > 0 {
			part.Time = timestamp(ev.StartedAt)
		}
		part.DurationMs = ev.DurationMs
		switch ev.Part.Type {
		case "text":
			part.Type, part.Content = "text", ev.Part.Text
		case "think":
			part.Type, part.Content = "thinking", ev.Part.Think
		}
		if part.Content == "" {
			return nil
		}
	case "tool.call":
		part.Type, part.ToolName, part.ToolUseID = "tool", ev.Name, ev.ToolCallID
		part.ToolTarget = acpsession.ToolTarget(ev.Name, string(ev.Args))
		part.RecordToolInput(ev.Args)
	case "tool.result":
		index, ok := a.tools[ev.ToolCallID]
		if !ok {
			return nil
		}
		p := &a.cur.Parts[index]
		p.Failed = ev.Result.IsError
		p.Content = content(ev.Result.Output)
		if p.Content == "" {
			p.Content = ev.Result.Note
		}
		p.Content = core.ToolOutput(p.Content)
		p.DurationMs = max(0, at.Sub(p.Time).Milliseconds())
		if ev.Result.DurationMs != nil {
			p.DurationMs = max(0, *ev.Result.DurationMs)
		}
		a.cur.Touch(at)
		delete(a.tools, ev.ToolCallID)
		return p
	default:
		return nil
	}
	t := a.assistant(part.Time)
	if part.Time.Before(t.Time) {
		t.Time = part.Time
	}
	if part.ToolUseID != "" {
		a.tools[part.ToolUseID] = len(t.Parts)
	}
	t.Parts = append(t.Parts, part)
	t.Touch(at)
	return &part
}
