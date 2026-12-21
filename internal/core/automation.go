package core

import (
	"regexp"
	"strings"
)

// Scripts can identify a scheduled run in the first genuine user message.
// Parent IDs are opaque and scoped to the same backend. Never interpret paths,
// inferred session titles, or a later message as an ownership declaration.
var automationMarker = regexp.MustCompile(`^\[automation(?: parent=([a-zA-Z0-9_.-]+))?\](?:\s|$)`)

// ApplyAutomationMarker must run before truncating the prompt for display.
// Callers exclude inherited prompts on forks. Native parent metadata wins.
func (m *SessionMeta) ApplyAutomationMarker(prompt string) bool {
	if m.IsSubagent {
		return false
	}
	prompt = strings.TrimSpace(prompt)
	marker := automationMarker.FindStringSubmatch(prompt)
	if marker == nil {
		return false
	}
	m.IsAutomation = true
	if m.ParentID == "" && marker[1] != m.ID {
		m.ParentID = marker[1]
	}
	if m.Title == "" || strings.HasPrefix(m.Title, "[automation") {
		title, _, _ := strings.Cut(strings.TrimSpace(prompt[len(marker[0]):]), "\n")
		title = strings.TrimSpace(title)
		if title == "" {
			title = "Automation"
		}
		if r := []rune(title); len(r) > 60 {
			title = string(r[:60]) + "…"
		}
		m.Title = title
	}
	return true
}
