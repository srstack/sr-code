package agy

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/acp"
)

// Shadow transcripts are Claude-shaped so the existing transcript reader,
// live assembler, and web rendering work unchanged.

func projectKey(cwd string) string {
	clean := filepath.Clean(cwd)
	clean = strings.Trim(clean, string(os.PathSeparator))
	if clean == "" || clean == "." {
		return "root"
	}
	replacer := strings.NewReplacer(
		string(os.PathSeparator), "-",
		":", "-",
		" ", "-",
	)
	return replacer.Replace(clean)
}

func logPath(root, cwd, id string) string {
	return filepath.Join(root, projectKey(cwd), id+".jsonl")
}

func appendShadow(path string, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(append([]byte(nil), raw...), '\n')); err != nil {
		return err
	}
	return nil
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func randomHexID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func stableUUID(parts ...string) string {
	for _, p := range parts {
		if p == "" {
			return randomHexID()
		}
	}
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func userLine(sessionID, cwd, content string, ts time.Time, uuid string) json.RawMessage {
	if content == "" {
		return nil
	}
	if uuid == "" {
		uuid = randomHexID()
	}
	return mustJSON(map[string]any{
		"type":      "user",
		"sessionId": sessionID,
		"cwd":       cwd,
		"timestamp": ts,
		"uuid":      uuid,
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	})
}

func textBlocks(text string) []map[string]any {
	if text == "" {
		return nil
	}
	return []map[string]any{{"type": "text", "text": text}}
}

func thinkingBlocks(text string) []map[string]any {
	if text == "" {
		return nil
	}
	return []map[string]any{{"type": "thinking", "thinking": text}}
}

func assistantLine(sessionID string, blocks []map[string]any, model string, ts time.Time, uuid string) json.RawMessage {
	if len(blocks) == 0 {
		return nil
	}
	if uuid == "" {
		uuid = randomHexID()
	}
	msg := map[string]any{
		"role":    "assistant",
		"content": blocks,
	}
	if model != "" {
		msg["model"] = model
	}
	return mustJSON(map[string]any{
		"type":      "assistant",
		"sessionId": sessionID,
		"timestamp": ts,
		"uuid":      uuid,
		"message":   msg,
	})
}

func normalizeToolInput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || json.Unmarshal(raw, new(any)) != nil {
		return json.RawMessage(`{}`)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	str := func(key string) string {
		var s string
		if v, ok := m[key]; ok && json.Unmarshal(v, &s) == nil {
			return s
		}
		return ""
	}
	if _, ok := m["command"]; !ok {
		for _, key := range []string{"CommandLine", "command_line", "Command"} {
			if v := str(key); v != "" {
				m["command"] = mustJSON(v)
				break
			}
		}
	}
	if _, ok := m["file_path"]; !ok {
		for _, key := range []string{"Path", "AbsolutePath", "TargetFile", "FilePath", "file_path"} {
			if v := str(key); v != "" {
				m["file_path"] = mustJSON(v)
				break
			}
		}
	}
	if _, ok := m["pattern"]; !ok {
		for _, key := range []string{"Query", "Pattern", "query"} {
			if v := str(key); v != "" {
				m["pattern"] = mustJSON(v)
				break
			}
		}
	}
	return mustJSON(m)
}

func toolName(u acp.Update) string {
	if u.Name != "" {
		return u.Name
	}
	if u.Title != "" {
		return u.Title
	}
	return "tool"
}

func toolBlocks(u acp.Update) []map[string]any {
	if u.ToolCallID == "" {
		return nil
	}
	input := normalizeToolInput(u.RawInput)
	return []map[string]any{{
		"type":  "tool_use",
		"id":    u.ToolCallID,
		"name":  toolName(u),
		"input": input,
	}}
}

func toolOutput(u acp.Update) string {
	if out := u.ToolOutputText(); out != "" {
		return out
	}
	if len(u.RawOutput) > 0 {
		var ro struct {
			Output string `json:"output"`
		}
		if json.Unmarshal(u.RawOutput, &ro) == nil && ro.Output != "" {
			return ro.Output
		}
	}
	if u.Status == "failed" {
		return "failed"
	}
	return "(no output)"
}

func toolResultLine(sessionID, cwd string, u acp.Update, ts time.Time, uuid string) json.RawMessage {
	if u.ToolCallID == "" {
		return nil
	}
	if uuid == "" {
		uuid = stableOrRandom("tool-result", sessionID, u.ToolCallID)
	}
	return mustJSON(map[string]any{
		"type":      "user",
		"sessionId": sessionID,
		"cwd":       cwd,
		"timestamp": ts,
		"uuid":      uuid,
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{{
				"type":        "tool_result",
				"tool_use_id": u.ToolCallID,
				"content":     toolOutput(u),
			}},
		},
	})
}

func stableOrRandom(parts ...string) string {
	for _, p := range parts {
		if p == "" {
			return randomHexID()
		}
	}
	return stableUUID(parts...)
}

func turnCompleteLine(sessionID string, ts time.Time, key string) json.RawMessage {
	return mustJSON(map[string]any{
		"type":      "system",
		"subtype":   "turn_duration",
		"sessionId": sessionID,
		"timestamp": ts,
		"uuid":      stableOrRandom("turn-complete", sessionID, key),
	})
}

type shadowSyncMeta struct {
	updated int64
	title   string
}

func syncMetaLine(sessionID string, updated int64, title string, ts time.Time) json.RawMessage {
	return mustJSON(map[string]any{
		"type":          "system",
		"subtype":       "agy-sync",
		"sessionId":     sessionID,
		"timestamp":     ts,
		"uuid":          stableOrRandom("agy-sync", sessionID, fmt.Sprint(updated), title),
		"sourceUpdated": updated,
		"sourceTitle":   title,
	})
}

func readShadowSyncMeta(path string) (shadowSyncMeta, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return shadowSyncMeta{}, false
	}
	const tail = 8192
	start := int64(0)
	if fi.Size() > tail {
		start = fi.Size() - tail
	}
	f, err := os.Open(path)
	if err != nil {
		return shadowSyncMeta{}, false
	}
	defer f.Close()
	_, _ = f.Seek(start, 0)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if start > 0 {
		sc.Scan()
	}
	var out shadowSyncMeta
	ok := false
	for sc.Scan() {
		var ev struct {
			Subtype       string `json:"subtype"`
			SourceUpdated int64  `json:"sourceUpdated"`
			SourceTitle   string `json:"sourceTitle"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Subtype == "agy-sync" {
			out = shadowSyncMeta{updated: ev.SourceUpdated, title: ev.SourceTitle}
			ok = true
		}
	}
	return out, ok
}

// replayTurnState assembles Claude-shaped lines from an ACP update replay
// (session/load). It handles user/agent/thought chunks and completed tools.
type replayTurnState struct {
	sessionID string
	cwd       string
	model     string
	baseTime  time.Time
	seq       int
	buf       []byte

	pendingUser    strings.Builder
	pendingThought strings.Builder
	pendingText    strings.Builder
	tools          map[string]acp.Update
	emittedTools   map[string]bool
	hasContent     bool
}

func newReplayTurnState(sessionID, cwd, model string, ts time.Time) *replayTurnState {
	return &replayTurnState{
		sessionID:    sessionID,
		cwd:          cwd,
		model:        model,
		baseTime:     ts,
		tools:        map[string]acp.Update{},
		emittedTools: map[string]bool{},
	}
}

func (s *replayTurnState) nextTime() time.Time {
	if s.baseTime.IsZero() {
		return time.Now().UTC()
	}
	return s.baseTime
}

func (s *replayTurnState) nextUUID(kind string) string {
	s.seq++
	return stableUUID("agy-replay", s.sessionID, kind, fmt.Sprint(s.seq))
}

func (s *replayTurnState) write(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	s.buf = append(s.buf, raw...)
	s.buf = append(s.buf, '\n')
	s.hasContent = true
}

func (s *replayTurnState) flushUser() {
	if s.pendingUser.Len() == 0 {
		return
	}
	text := s.pendingUser.String()
	s.pendingUser.Reset()
	s.write(userLine(s.sessionID, s.cwd, text, s.nextTime(), s.nextUUID("user")))
}

func (s *replayTurnState) flushThought() {
	if s.pendingThought.Len() == 0 {
		return
	}
	text := s.pendingThought.String()
	s.pendingThought.Reset()
	s.write(assistantLine(s.sessionID, thinkingBlocks(text), s.model, s.nextTime(), s.nextUUID("thinking")))
}

func (s *replayTurnState) flushText() {
	if s.pendingText.Len() == 0 {
		return
	}
	text := s.pendingText.String()
	s.pendingText.Reset()
	s.write(assistantLine(s.sessionID, textBlocks(text), s.model, s.nextTime(), s.nextUUID("text")))
}

func (s *replayTurnState) flushAssistant() {
	s.flushThought()
	s.flushText()
}

func (s *replayTurnState) feed(u acp.Update) {
	switch u.SessionUpdate {
	case "user_message_chunk":
		s.flushAssistant()
		s.pendingUser.WriteString(u.Text())
	case "agent_thought_chunk":
		s.flushUser()
		s.flushText()
		s.pendingThought.WriteString(u.Text())
	case "agent_message_chunk":
		s.flushUser()
		s.flushThought()
		s.pendingText.WriteString(u.Text())
	case "tool_call":
		s.flushUser()
		s.flushAssistant()
		cur := s.tools[u.ToolCallID]
		mergeToolUpdate(&cur, u)
		s.tools[u.ToolCallID] = cur
		if cur.Status == "completed" || cur.Status == "failed" {
			s.emitTool(u.ToolCallID)
		}
	case "tool_call_update":
		s.flushUser()
		s.flushAssistant()
		cur := s.tools[u.ToolCallID]
		mergeToolUpdate(&cur, u)
		s.tools[u.ToolCallID] = cur
		if cur.Status == "completed" || cur.Status == "failed" {
			s.emitTool(u.ToolCallID)
		}
	}
}

func mergeToolUpdate(cur *acp.Update, u acp.Update) {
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
	if len(u.RawContent) > 0 {
		cur.RawContent = append([]byte(nil), u.RawContent...)
	}
	if len(u.RawOutput) > 0 {
		cur.RawOutput = append([]byte(nil), u.RawOutput...)
	}
}

func (s *replayTurnState) emitTool(id string) {
	if id == "" || s.emittedTools[id] {
		return
	}
	u, ok := s.tools[id]
	if !ok {
		return
	}
	s.emittedTools[id] = true
	s.write(assistantLine(s.sessionID, toolBlocks(u), s.model, s.nextTime(), s.nextUUID("tool-use")))
	s.write(toolResultLine(s.sessionID, s.cwd, u, s.nextTime(), s.nextUUID("tool-result")))
}

func (s *replayTurnState) finish() []byte {
	s.flushUser()
	s.flushAssistant()
	// Completed tools are emitted inline; an unfinished tool is left out
	// rather than emitting a misleading completed card.
	return s.buf
}

// buildShadowFromReplay converts session/load replay updates into a complete
// Claude-shaped shadow transcript.
func buildShadowFromReplay(sessionID, cwd, title, model string, updated time.Time, updates []acp.Update) []byte {
	st := newReplayTurnState(sessionID, cwd, model, updated)
	for _, u := range updates {
		if u.SessionID != "" && u.SessionID != sessionID {
			continue
		}
		st.feed(u)
	}
	st.finish()
	if !st.hasContent {
		return nil
	}
	prefix := []byte(nil)
	if title != "" {
		prefix = mustJSON(map[string]any{
			"type":      "ai-title",
			"aiTitle":   title,
			"sessionId": sessionID,
			"timestamp": updated,
			"uuid":      stableUUID("agy-title", sessionID, title),
		})
		prefix = append(prefix, '\n')
	}
	st.write(turnCompleteLine(sessionID, st.nextTime(), fmt.Sprint(updated.Unix())))
	return append(prefix, st.buf...)
}
