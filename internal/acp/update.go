package acp

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/nexustar/usher/internal/core"
)

// Update is one session/update notification. Fields are the union of the
// update kinds usher consumes; SessionUpdate discriminates.
type Update struct {
	Entries       json.RawMessage `json:"entries"`
	SessionID     string          `json:"-"` // stamped from the notification envelope
	SessionUpdate string          `json:"sessionUpdate"`

	// RawContent is the update's content payload: an object {type,text} for
	// message/thought chunks, an array of blocks for tool_call_update.
	RawContent json.RawMessage `json:"content"`

	// config_option_update publishes a new set of session choices.
	ConfigOptions json.RawMessage `json:"configOptions"`

	// tool_call / tool_call_update
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"` // pending | in_progress | completed | failed
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`

	// Retained by adapters that combine several notifications before rendering.
	RecordedEdits []core.ToolEdit `json:"-"`

	// message chunks: assistant message id (agy uses "step-N").
	MessageID string `json:"messageId"`

	// usage_update carries context occupancy (used / size tokens).
	Used int64 `json:"used"`
	Size int64 `json:"size"`

	// kiro session_info_update carries context usage under _meta.
	Meta json.RawMessage `json:"_meta"`
}

// Text returns the chunk text for message/thought updates.
func (u *Update) Text() string {
	var c struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(u.RawContent, &c) != nil {
		return ""
	}
	return c.Text
}

// ToolOutputText flattens a tool_call_update's content blocks to text.
// Blocks are {type:"content", content:{type:"text",text}} (ACP standard);
// a bare {text} block is also accepted.
func (u *Update) ToolOutputText() string {
	type content struct{ Type, Text string }
	var blocks []struct {
		Type, Text string
		Content    *content
	}
	_ = json.Unmarshal(u.RawContent, &blocks)
	var parts []string
	for _, b := range blocks {
		kind, text := b.Type, b.Text
		if b.Content != nil {
			kind, text = b.Content.Type, b.Content.Text
		}
		switch {
		case text != "":
			parts = append(parts, text)
		case kind == "image":
			parts = append(parts, "[Image]")
		case kind == "audio":
			parts = append(parts, "[Audio]")
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	// Some agents only send rawOutput. Never stringify the whole payload,
	// which may also contain binary data and private transport metadata.
	var raw string
	if json.Unmarshal(u.RawOutput, &raw) == nil {
		return raw
	}
	var out struct{ Output, Text, Stdout, Stderr, Error string }
	_ = json.Unmarshal(u.RawOutput, &out)
	for _, v := range []string{out.Output, out.Text, out.Stdout} {
		if v != "" {
			parts = append(parts, v)
			break
		}
	}
	if out.Stderr != "" {
		parts = append(parts, "[stderr]\n"+out.Stderr)
	}
	if out.Error != "" && u.Status == "failed" {
		parts = append(parts, out.Error)
	}
	return strings.Join(parts, "\n")
}

// ContextUsagePct extracts kiro's _meta.kiro.contextUsage.usagePercentage
// (v2 layout) or _meta.kiro.usagePercentage (v3 session_info_update).
func (u Update) ContextUsagePct() float64 {
	var m struct {
		Kiro struct {
			UsagePercentage float64 `json:"usagePercentage"`
			ContextUsage    struct {
				UsagePercentage float64 `json:"usagePercentage"`
			} `json:"contextUsage"`
		} `json:"kiro"`
	}
	if json.Unmarshal(u.Meta, &m) != nil {
		return 0
	}
	if m.Kiro.ContextUsage.UsagePercentage > 0 {
		return m.Kiro.ContextUsage.UsagePercentage
	}
	return m.Kiro.UsagePercentage
}

// ToolEdits reads ACP diff blocks without flattening them into tool output.
func (u Update) ToolEdits() []core.ToolEdit {
	if len(u.RecordedEdits) > 0 {
		return u.RecordedEdits
	}
	if !bytes.Contains(u.RawContent, []byte(`"newText"`)) {
		return nil
	}
	var blocks []struct {
		Type, Path       string
		OldText, NewText *string
	}
	if json.Unmarshal(u.RawContent, &blocks) != nil {
		return nil
	}
	var edits []core.ToolEdit
	for _, b := range blocks {
		if b.Type != "diff" || b.NewText == nil {
			continue
		}
		if b.OldText != nil {
			edits = append(edits, core.TextEdit(b.Path, *b.OldText, *b.NewText))
		} else {
			edits = append(edits, core.WrittenText(b.Path, *b.NewText))
		}
	}
	return edits
}

// MergeTool retains the latest ACP snapshot across input, content and
// status notifications for a single call. A final status can arrive alone.
func (cur *Update) MergeTool(u Update) {
	if edits := u.ToolEdits(); len(edits) > 0 {
		cur.RecordedEdits = edits
	}
	if u.ToolCallID != "" {
		cur.ToolCallID = u.ToolCallID
	}
	if u.Name != "" {
		cur.Name = u.Name
	}
	if u.Title != "" {
		cur.Title = u.Title
	}
	if u.Kind != "" {
		cur.Kind = u.Kind
	}
	if u.Status != "" {
		cur.Status = u.Status
	}
	if len(u.RawInput) > 0 {
		cur.RawInput = append([]byte(nil), u.RawInput...)
	}
	if len(u.RawContent) > 0 && !bytes.Equal(u.RawContent, []byte("[]")) && !bytes.Equal(u.RawContent, []byte("null")) {
		cur.RawContent = append([]byte(nil), u.RawContent...)
	}
	if len(u.RawOutput) > 0 && !bytes.Equal(u.RawOutput, []byte("null")) {
		cur.RawOutput = append([]byte(nil), u.RawOutput...)
	}
}
