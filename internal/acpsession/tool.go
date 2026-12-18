package acpsession

import (
	"encoding/json"
	"strings"

	"github.com/nexustar/usher/internal/core"
)

// ToolTarget picks the most informative argument to show beside a tool name.
// Keys are tried per tool; unknown tools fall back to the first string value in
// document order. Only display previews are capped at 120 runes.
func ToolTarget(name, argsRaw string) string {
	if strings.TrimSpace(argsRaw) == "" {
		return ""
	}
	if core.IsImageTool(name) {
		// Used verbatim by the image endpoint, not just as a label.
		return pickArg(argsRaw, []string{"file_path", "path"})
	}
	return truncateRunes(pickArg(argsRaw, toolTargetKeys(name)), 120)
}

// toolTargetKeys lists the candidate argument keys for a tool, in preference
// order. A nil slice means "any string, in document order".
func toolTargetKeys(name string) []string {
	switch strings.ToLower(name) {
	case "bash", "shell":
		return []string{"command"}
	case "read", "readfile":
		return []string{"file_path", "path", "url"}
	case "write", "edit", "writefile", "strreplacefile":
		return []string{"file_path", "path"}
	case "grep", "glob":
		return []string{"pattern"}
	case "webfetch", "web_fetch", "websearch", "web_search":
		return []string{"url", "query"}
	default:
		return nil
	}
}

// pickArg returns the first non-empty string argument among keys, or — when
// keys is empty — the first non-empty string value in the object's document
// order (Go maps do not preserve order, so this decodes the token stream).
func pickArg(argsRaw string, keys []string) string {
	if len(keys) > 0 {
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(argsRaw), &m) != nil {
			return ""
		}
		for _, k := range keys {
			var s string
			if raw, ok := m[k]; ok && json.Unmarshal(raw, &s) == nil && s != "" {
				return s
			}
		}
		return ""
	}
	return firstStringValue(argsRaw)
}

// firstStringValue walks a JSON object's tokens in document order and returns
// the first string-valued member. "" when the payload is not an object or
// carries no string value.
func firstStringValue(argsRaw string) string {
	dec := json.NewDecoder(strings.NewReader(argsRaw))
	tok, err := dec.Token()
	if err != nil {
		return ""
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return ""
	}
	for dec.More() {
		if _, err := dec.Token(); err != nil { // key
			return ""
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return ""
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

// truncateRunes caps s at n runes (no ellipsis: the caller's value is a display
// target, not prose).
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
