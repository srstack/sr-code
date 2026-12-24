package router

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

// Activity is local to the active turn. Silence never terminates a turn.
type Activity struct {
	Phase      string `json:"phase"`
	Message    string `json:"message,omitempty"`
	Updated    int64  `json:"updated"`
	Until      int64  `json:"until,omitempty"`
	Background int    `json:"background,omitempty"`
}

func waitingActivity() Activity {
	return Activity{Phase: "waiting", Updated: time.Now().UnixMilli()}
}

func (r *Router) Activity(id string) (string, Activity) {
	r.sendMu.Lock()
	t := r.activeSend[id]
	r.sendMu.Unlock()
	if t == nil {
		return "", Activity{}
	}
	t.previewMu.Lock()
	defer t.previewMu.Unlock()
	return t.id, t.activity
}

func (t *sendToken) track(ev backend.Event, parts []*core.TurnPart) {
	a := &t.activity
	now := time.Now().UnixMilli()
	switch ev.Type {
	case backend.EventTurnStatus:
		var s backend.TurnStatusPayload
		if json.Unmarshal(ev.Raw, &s) != nil {
			return
		}
		*a = Activity{Phase: s.Status, Message: truncateRunes(strings.Join(strings.Fields(s.Message), " "), 150), Updated: now, Until: s.Until, Background: s.Background}
		return
	case backend.EventPartDelta:
		*a = Activity{Phase: "responding", Updated: now}
		return
	case backend.EventProcessStarted, backend.EventTurnUser:
		*a = Activity{Phase: "waiting", Updated: now}
		return
	case backend.EventPart:
		var d struct {
			Part core.TurnPart `json:"part"`
			ID   string        `json:"tool_id"`
		}
		if json.Unmarshal(ev.Raw, &d) != nil {
			return
		}
		d.Part.ToolUseID = d.ID
		parts = []*core.TurnPart{&d.Part}
	}
	for _, p := range parts {
		switch p.Type {
		case "tool":
			if t.tools == nil {
				t.tools = map[string]string{}
			}
			if p.Content != "" || p.Failed {
				delete(t.tools, p.ToolUseID)
			} else {
				label := p.ToolName
				command := p.ToolCommand
				if command == "" && (label == "Bash" || label == "run_command" || label == "Shell") {
					command = p.ToolTarget
				}
				if f := strings.Fields(command); len(f) > 0 {
					label = f[0]
				}
				t.tools[p.ToolUseID] = truncateRunes(label, 48)
			}
		case "thinking", "text":
		default:
			continue
		}
		*a = Activity{Phase: "waiting", Updated: now}
		if len(t.tools) > 0 {
			a.Phase = "running"
			a.Background = len(t.tools)
			if len(t.tools) == 1 {
				for _, name := range t.tools {
					a.Message = name
				}
			}
		}
	}
}

// LivePlan returns only an explicit plan from the current managed turn.
// Snapshots are replaced wholesale and are immutable after publication.
func (r *Router) LivePlan(id string) []core.PlanStep {
	r.sendMu.Lock()
	t := r.activeSend[id]
	r.sendMu.Unlock()
	if t == nil {
		return nil
	}
	t.previewMu.Lock()
	defer t.previewMu.Unlock()
	return t.plan
}
