package core

import (
	"encoding/json"
	"fmt"
	"strings"
)

const maxToolPreview = 32 << 10

var toolNameCleaner = strings.NewReplacer("_", "", "-", "")

// IsImageTool recognizes native and MCP names, including archived sessions
// from before the rename. OpenCode and Antigravity flatten MCP namespaces.
func IsImageTool(name string) bool {
	switch name {
	case "show_image", "srcode_show_image", "usher_show_image",
		"mcp_srcode_show_image", "mcp_usher_show_image",
		"@srcode/show_image", "srcode/show_image":
		return true
	}
	return strings.HasSuffix(name, "__show_image")
}

// RecordToolInput projects only displayable fields from a recorded call.
// The working file may have changed since the call, or be outside the project.
func (p *TurnPart) RecordToolInput(raw json.RawMessage) {
	var args map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &args) != nil {
		return
	}
	path, _ := argText(args, "file_path", "path", "filePath", "TargetFile", "AbsolutePath", "Path")
	if IsImageTool(p.ToolName) {
		if path != "" {
			p.ToolTarget = path
		}
		return
	}
	name := strings.ToLower(toolNameCleaner.Replace(p.ToolName))
	switch name {
	case "agent", "task", "subagent", "spawnagent", "invokesubagent", "dispatchagent", "delegatetask":
		role, _ := argText(args, "subagent_type", "agent_type", "agent", "role", "TypeName", "Role")
		task, _ := argText(args, "description", "subject", "task", "message", "prompt", "Prompt", "task_id", "taskId")
		if task != "" {
			p.ToolTarget, _ = bounded(task, 512)
		}
		if role != "" {
			p.ToolDetail, _ = bounded(role, 128)
		}
	case "subagentresponse":
		if response, _ := argText(args, "response"); response != "" {
			p.ToolDetail, _ = bounded(response, 8192)
		}
	case "bash", "shell", "localshell", "exec", "execcommand", "execute", "runcommand", "executebash":
		if cmd, _ := argText(args, "command", "cmd", "CommandLine", "command_line"); cmd != "" {
			cmd, _ = bounded(cmd, 8192)
			p.ToolTarget, _, _ = strings.Cut(cmd, "\n")
			if cmd != p.ToolTarget {
				p.ToolCommand = cmd
			}
		}
		if dir, _ := argText(args, "cwd", "workdir", "Cwd", "WorkingDirectory"); dir != "" {
			p.ToolDetail = "In " + dir
		}
	case "read", "readfile", "viewfile", "fsread":
		if path != "" {
			p.ToolTarget = path
		}
		var fields []string
		for _, k := range []string{"offset", "limit", "start_line", "end_line", "startLine", "endLine"} {
			var n int
			if v := args[k]; len(v) > 0 && string(v) != "null" && json.Unmarshal(v, &n) == nil {
				fields = append(fields, k+" "+string(v))
			}
		}
		p.ToolDetail = strings.Join(fields, " · ")
	case "glob", "grep", "search", "searchfiles", "grepsearch", "find", "findbyname":
		if q, _ := argText(args, "pattern", "query", "Pattern", "Query"); q != "" {
			p.ToolTarget = q
			var fields []string
			if path != "" {
				fields = append(fields, "In "+path)
			}
			if filter, _ := argText(args, "glob", "include", "file_pattern"); filter != "" {
				fields = append(fields, filter)
			}
			if mode, _ := argText(args, "output_mode"); mode != "" {
				fields = append(fields, strings.ReplaceAll(mode, "_", " "))
			}
			var limit int
			if json.Unmarshal(args["head_limit"], &limit) == nil && limit > 0 {
				fields = append(fields, fmt.Sprintf("limit %d", limit))
			}
			p.ToolDetail = strings.Join(fields, " · ")
		}
	case "websearch", "searchweb", "webfetch", "fetchurl", "readurlcontent", "fetch", "skill", "taskoutput", "taskget", "taskstop", "taskupdate", "taskcreate":
		if target, _ := argText(args, "url", "Url", "query", "Query", "skill", "description", "subject", "task_id", "taskId"); target != "" {
			p.ToolTarget, _ = bounded(target, 2048)
		}
	case "tasklist":
		if string(args["active_only"]) == "true" {
			p.ToolTarget = "Active only"
		}
	case "todolist", "todowrite", "settodo", "settodos", "updateplan":
		data := args["todos"]
		if len(data) == 0 {
			data = args["plan"]
		}
		if len(data) == 0 {
			data = args["items"]
		}
		items := ParsePlan(data)
		if items == nil {
			return
		}
		p.Plan = items
		var lines []string
		for _, item := range items {
			if len(lines) == 32 {
				lines = append(lines, "… (truncated)")
				break
			}
			line := item.Title
			if item.Status != "" {
				line = "[" + strings.ReplaceAll(item.Status, "_", " ") + "] " + line
			}
			lines = append(lines, line)
		}
		if len(lines) > 0 {
			p.ToolTarget = fmt.Sprintf("%d tasks", len(items))
			if len(items) == 1 {
				p.ToolTarget = "1 task"
			}
			p.ToolDetail = strings.Join(lines, "\n")
		}
	case "edit", "write", "writefile", "editfile", "multiedit", "strreplace", "strreplacefile", "replaceinfile", "replacefilecontent", "multireplacefilecontent", "writetofile", "fswrite", "strreplaceeditor":
		if path != "" {
			p.ToolTarget = path
		}
		if patch, _ := argText(args, "unified_diff", "diff"); strings.HasPrefix(patch, "@@ ") {
			p.ToolEdits = []ToolEdit{RecordedPatch(path, patch)}
			return
		}
		for _, key := range []string{"edits", "ReplacementChunks", "replacements"} {
			if len(args[key]) == 0 {
				continue
			}
			var edits []map[string]json.RawMessage
			if json.Unmarshal(args[key], &edits) == nil && len(edits) > 0 {
				var patches []ToolEdit
				left := maxToolPreview
				for _, e := range edits {
					file := path
					if file == "" {
						file, _ = argText(e, "file_path", "path", "filePath")
					}
					edit, ok := replacement(file, e)
					if !ok {
						continue
					}
					if left < len(edit.Patch) || len(patches) >= 64 {
						if len(patches) > 0 {
							patches[len(patches)-1].Truncated = true
						}
						break
					}
					patches = append(patches, edit)
					left -= len(edit.Patch)
				}
				p.ToolEdits = patches
				return
			}
		}
		if edit, ok := replacement(path, args); ok {
			p.ToolEdits = []ToolEdit{edit}
		} else if text, ok := argText(args, "content", "file_text", "CodeContent", "text"); ok && path != "" {
			p.ToolEdits = []ToolEdit{WrittenText(path, text)}
		}
	}
}

func argText(args map[string]json.RawMessage, keys ...string) (string, bool) {
	for _, k := range keys {
		var v string
		if b := args[k]; len(b) > 0 && b[0] == '"' && json.Unmarshal(b, &v) == nil {
			return v, true
		}
	}
	return "", false
}

func bounded(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return strings.ToValidUTF8(s[:n-len("…")], "") + "…", true
}

func RecordedPatch(path, patch string) ToolEdit {
	patch, truncated := bounded(patch, maxToolPreview)
	// A patch of tiny lines can otherwise produce thousands of DOM rows.
	lines := 0
	for i, ch := range patch {
		if ch == '\n' {
			lines++
			if lines >= 400 {
				patch = patch[:i]
				truncated = true
				break
			}
		}
	}
	return ToolEdit{Path: path, Patch: patch, Truncated: truncated}
}

func replacement(path string, args map[string]json.RawMessage) (ToolEdit, bool) {
	old, hasOld := argText(args, "old_string", "oldString", "old_str", "oldText", "TargetContent", "old_text")
	next, hasNew := argText(args, "new_string", "newString", "new_str", "newText", "ReplacementContent", "new_text")
	if !hasOld || !hasNew || old == next {
		return ToolEdit{}, false
	}
	return TextEdit(path, old, next), true
}

// TextEdit compares the supplied excerpts. They have no absolute line numbers.
// Trim the shared edges first, then align unchanged lines inside small edits.
func TextEdit(path, old, next string) ToolEdit {
	a, b := strings.SplitAfter(old, "\n"), strings.SplitAfter(next, "\n")
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if len(a)+len(b) == 0 {
		return ToolEdit{Path: path}
	}
	var out strings.Builder
	out.WriteString("@@ Replacement @@")
	line := func(sign, s string) {
		if s == "" || out.Len() > maxToolPreview {
			return
		}
		out.WriteString("\n" + sign)
		out.WriteString(strings.TrimSuffix(s, "\n"))
		if !strings.HasSuffix(s, "\n") && (strings.HasSuffix(old, "\n") != strings.HasSuffix(next, "\n")) {
			out.WriteString("\n\\ No trailing newline")
		}
	}
	// Bound the LCS matrix for large file replacements.
	if len(a) > 0 && len(b) > 0 && len(a) <= 65536/len(b) {
		width := len(b) + 1
		lcs := make([]int, (len(a)+1)*width)
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				k := i*width + j
				if a[i] == b[j] {
					lcs[k] = 1 + lcs[k+width+1]
				} else {
					lcs[k] = max(lcs[k+1], lcs[k+width])
				}
			}
		}
		for k := 0; len(a) > 0 && len(b) > 0; {
			switch {
			case a[0] == b[0]:
				line(" ", a[0])
				a, b, k = a[1:], b[1:], k+width+1
			case lcs[k+width] >= lcs[k+1]:
				line("-", a[0])
				a, k = a[1:], k+width
			default:
				line("+", b[0])
				b, k = b[1:], k+1
			}
		}
	}
	for _, s := range a {
		line("-", s)
	}
	for _, s := range b {
		line("+", s)
	}
	return RecordedPatch(path, out.String())
}

func WrittenText(path, text string) ToolEdit {
	text, truncated := bounded(text, maxToolPreview)
	return ToolEdit{Path: path, Written: &text, Truncated: truncated}
}

// ToolOutput bounds a completed tool result while retaining trailing diagnostics.
// Keep the marker distinct from an empty placeholder for an outstanding call.
func ToolOutput(s string) string {
	if s == "" {
		return "(no output)"
	}
	if len(s) <= maxToolPreview && strings.Count(s, "\n") < 400 {
		return s
	}

	// Apply both budgets to each side so even a single huge line followed by
	// hundreds of short ones produces just one omission marker.
	const marker = "\n… (truncated) …\n"
	const head = maxToolPreview * 3 / 4
	const tail = maxToolPreview - head - len(marker)
	left := s[:min(head, len(s))]
	right := s[max(0, len(s)-tail):]
	if lines := strings.SplitN(left, "\n", 301); len(lines) > 300 {
		left = strings.Join(lines[:300], "\n")
	}
	if lines := strings.Split(right, "\n"); len(lines) > 99 {
		right = strings.Join(lines[len(lines)-99:], "\n")
	}
	return strings.ToValidUTF8(left, "") + marker + strings.ToValidUTF8(right, "")
}

// RecordExit uses an explicit process exit code, never text in a command's output.
func (p *TurnPart) RecordExit(code int) {
	p.Failed = p.Failed || code != 0
	detail := fmt.Sprintf("Exit %d", code)
	if p.ToolDetail != "" {
		detail += " · " + p.ToolDetail
	}
	p.ToolDetail = detail
}

// PlanStep is one public checklist entry. Preserve native status rather
// than guessing completion from the end of the enclosing agent turn.
type PlanStep struct{ Title, Status string }

func ParsePlan(data json.RawMessage) []PlanStep {
	var entries []struct{ Title, Step, Content, Status string }
	if json.Unmarshal(data, &entries) != nil || entries == nil {
		return nil
	}
	steps := make([]PlanStep, 0, len(entries))
	for _, entry := range entries {
		text := entry.Title
		if text == "" {
			text = entry.Content
		}
		if text == "" {
			text = entry.Step
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		title, _ := bounded(text, 512)
		state, _ := bounded(entry.Status, 48)
		steps = append(steps, PlanStep{Title: title, Status: state})
	}
	if len(entries) > 0 && len(steps) == 0 {
		return nil
	}
	return steps
}
