package acp

import (
	"context"
	"encoding/json"

	"github.com/nexustar/usher/internal/hook"
)

// The read loop owns tools. Snapshot the referenced call before handing
// off a blocking prompt, since dsh sends only its ID with the approval.
type interactionTurn struct {
	id    string
	ctx   context.Context
	stop  context.CancelFunc
	tools map[string]Update
}

// SetBackgroundInteractions lets a session-bound worker ask for approval
// during a later task notification, after the foreground context is gone.
// Only explicitly session-addressed requests use this fallback.
func (c *Conn) SetBackgroundInteractions(id string, enabled bool) {
	c.updateMu.Lock()
	defer c.updateMu.Unlock()
	if c.background != nil {
		if enabled && c.background.id == id {
			return
		}
		c.background.stop()
		c.background = nil
	}
	if enabled && c.turn != nil && c.turn.id == id && c.turn.ctx.Err() == nil {
		ctx, stop := context.WithCancel(context.Background())
		c.background = &interactionTurn{id: id, ctx: ctx, stop: stop, tools: map[string]Update{}}
	}
}

func (t *interactionTurn) observe(u Update) {
	if u.ToolCallID == "" {
		return
	}
	if u.Status == "completed" || u.Status == "failed" {
		delete(t.tools, u.ToolCallID)
		return
	}
	prior := t.tools[u.ToolCallID]
	if u.Name != "" {
		prior.Name = u.Name
	}
	if len(u.RawContent) > 0 {
		prior.RawContent = u.RawContent
	}
	if u.Title != "" {
		prior.Title = u.Title
	}
	if len(u.RawInput) > 0 {
		prior.RawInput = u.RawInput
	}
	t.tools[u.ToolCallID] = prior
}

func (c *Conn) dispatchInteraction(t *interactionTurn, m ServerRequest) {
	if t == nil || t.ctx.Err() != nil || c.hooks == nil {
		if m.Method == "session/request_permission" {
			go c.Respond(m.ID, permissionResult(""))
		} else {
			go c.RespondError(m.ID, -32601, "no active interaction handler")
		}
		return
	}
	ev := hook.Event{SessionID: t.id, Cwd: c.cwd, Event: "PermissionRequest"}
	switch m.Method {
	case "elicitation/create":
		var f hook.Form
		if json.Unmarshal(m.Params, &f) != nil {
			_ = c.RespondError(m.ID, -32602, "invalid form")
			return
		}
		ev.ToolName = "Agent"
		ev.ToolInput = m.Params
		go func() { _ = c.Respond(m.ID, c.hooks.Elicit(t.ctx, ev, f)) }()
	case "session/request_permission":
		var p PermissionParams
		if json.Unmarshal(m.Params, &p) != nil {
			_ = c.RespondError(m.ID, -32602, "invalid permission params")
			return
		}
		previous := t.tools[p.ToolCall.ToolCallID]
		go func() {
			id := p.choose(t.ctx, c.hooks, ev, previous)
			if t.ctx.Err() != nil {
				id = ""
			}
			_ = c.Respond(m.ID, permissionResult(id))
		}()
	default:
		_ = c.RespondError(m.ID, -32601, "unsupported request: "+m.Method)
	}
}

func permissionResult(id string) map[string]any {
	if id == "" {
		return map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	}
	return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": id}}
}

func (p PermissionParams) choose(ctx context.Context, h *hook.Manager, ev hook.Event, previous Update) string {
	call := p.ToolCall
	ev.ToolName = call.Name
	if ev.ToolName == "" {
		ev.ToolName = call.Title
	}
	if ev.ToolName == "" {
		ev.ToolName = previous.Name
		if ev.ToolName == "" {
			ev.ToolName = previous.Title
		}
	}
	if hook.IsQuestion(ev.ToolName) {
		ev.ToolName = "AskUserQuestion"
	}
	ev.ToolInput = call.RawInput
	if len(ev.ToolInput) == 0 {
		ev.ToolInput = previous.RawInput
	}
	text := call.ToolOutputText()
	if text == "" && ev.ToolName == "AskUserQuestion" {
		text = previous.ToolOutputText()
		if text == "" && call.Title != "" && !hook.IsQuestion(call.Title) {
			text = call.Title
		}
	}
	if text != "" {
		ev.ToolInput, _ = json.Marshal(map[string]any{"message": text, "input": ev.ToolInput})
	} else if len(ev.ToolInput) == 0 {
		ev.ToolInput, _ = json.Marshal(map[string]string{"toolCallId": call.ToolCallID})
	}
	ev.Options = p.Options
	for _, opt := range p.Options {
		if opt.Kind == "allow_always" {
			ev.AllowAlways = true
		}
	}
	// A tool may issue several distinct requests. Its ID is not a decision ID.
	resp, err := h.Submit(ctx, ev)
	if err != nil {
		return ""
	}
	kind := "reject_once"
	if resp.Behavior == "allow" {
		kind = "allow_once"
		if resp.Scope == "session" {
			kind = "allow_always"
		}
	}
	var id string
	for _, opt := range p.Options {
		if resp.OptionID != "" {
			if opt.OptionID == resp.OptionID && (opt.Kind == kind || (resp.Behavior == "deny" && opt.Kind == "reject_always")) {
				return opt.OptionID
			}
		} else if opt.Kind == kind {
			if id != "" {
				return ""
			} // ambiguous generic response from a legacy client
			id = opt.OptionID
		}
	}
	return id
}
