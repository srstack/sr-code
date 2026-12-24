package agy

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

// Antigravity reports cumulative billing counters for the current prompt.
// "used" is context occupancy and must not be added to these counters.
func turnUsage(meta json.RawMessage) *core.TokenUsage {
	var doc struct {
		Antigravity struct {
			TurnUsage *struct {
				InputTokens, OutputTokens, CachedReadTokens, CachedWriteTokens, ThoughtTokens int64
			}
		}
	}
	if json.Unmarshal(meta, &doc) != nil {
		return nil
	}
	u := doc.Antigravity.TurnUsage
	if u == nil {
		return nil
	}
	return &core.TokenUsage{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CachedReadTokens, CacheWrite: u.CachedWriteTokens, Thought: u.ThoughtTokens}
}

func usageLine(id string, u *core.TokenUsage, ts time.Time) json.RawMessage {
	return mustJSON(map[string]any{"type": "system", "subtype": "agy-usage", "sessionId": id, "timestamp": ts, "turn_usage": u})
}

type job struct {
	name       string
	until      int64
	background bool
}
type jobs map[string]job

// Use the original start for a timer, even if the provider repeats its
// input in subsequent updates. Only an actual terminal event removes it.
func (j jobs) observe(u acp.Update, now time.Time) {
	id := u.ToolCallID
	if id == "" {
		return
	}
	switch u.Status {
	case "completed", "failed", "cancelled", "canceled":
		delete(j, id)
		return
	}
	var args struct {
		DurationSeconds   int64
		IsDaemon          bool
		CommandLine       string
		WaitMsBeforeAsync int64
	}
	_ = json.Unmarshal(u.RawInput, &args)
	if args.IsDaemon {
		delete(j, id)
		return
	}
	t := j[id]
	t.name = toolName(u)
	switch t.name {
	case "schedule":
		t.background = true
		if t.until == 0 && args.DurationSeconds > 0 && args.DurationSeconds < 1<<40 {
			t.until = now.UnixMilli() + args.DurationSeconds*1000
		}
	case "run_command":
		if f := strings.Fields(args.CommandLine); len(f) > 0 {
			t.name = f[0]
		}
		t.background = args.WaitMsBeforeAsync > 0
	}
	j[id] = t
}

func (j jobs) status(stepEnded bool) backend.TurnStatusPayload {
	s := backend.TurnStatusPayload{Status: "waiting"}
	for _, t := range j {
		if t.background && (stepEnded || t.name == "schedule") {
			s.Background++
			if t.until > 0 && (s.Until == 0 || t.until < s.Until) {
				s.Until = t.until
			}
		} else {
			s.Message = t.name
			s.Status = "running"
		}
	}
	if s.Status == "running" {
		s.Until = 0
		s.Background = 0
	} else if s.Until > 0 {
		s.Status = "scheduled"
	} else if s.Background > 0 {
		s.Status = "background"
	}
	return s
}
