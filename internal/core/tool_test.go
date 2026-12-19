package core

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRecordedReplacement(t *testing.T) {
	for _, tc := range []struct{ tool, args, path string }{
		{"Edit", `{"path":"a.go","old_string":"old","new_string":"new"}`, "a.go"},
		{"edit", `{"filePath":"a.go","oldString":"old","newString":"new"}`, "a.go"},
		{"fs_write", `{"path":"a.go","old_str":"old","new_str":"new"}`, "a.go"},
		{"edit", `{"path":"a.go","edits":[{"oldText":"old","newText":"new"}]}`, "a.go"},
		{"multi_replace_file_content", `{"TargetFile":"a.go","ReplacementChunks":[{"TargetContent":"old","ReplacementContent":"new"}]}`, "a.go"},
	} {
		p := TurnPart{ToolName: tc.tool}
		p.RecordToolInput(json.RawMessage(tc.args))
		if p.ToolTarget != tc.path || len(p.ToolEdits) != 1 || p.ToolEdits[0].Path != tc.path || p.ToolEdits[0].Patch != "@@ Replacement @@\n-old\n+new" {
			t.Errorf("%s %+v", tc.tool, p)
		}
	}
}

func TestRecordedInputBoundaries(t *testing.T) {
	p := TurnPart{ToolName: "Write"}
	p.RecordToolInput(json.RawMessage(`{"path":"a","content":"new"}`))
	if len(p.ToolEdits) != 1 || p.ToolEdits[0].Patch != "" || p.ToolEdits[0].Written == nil || *p.ToolEdits[0].Written != "new" {
		t.Fatal("unknown previous file treated as addition")
	}
	p = TurnPart{ToolName: "Edit"}
	p.RecordToolInput(json.RawMessage(`{"path":"b","old_string":"x","new_string":""}`))
	if len(p.ToolEdits) != 1 || p.ToolEdits[0].Patch != "@@ Replacement @@\n-x" {
		t.Fatal("empty replacement dropped")
	}
	p = TurnPart{ToolName: "Edit"}
	p.RecordToolInput(json.RawMessage(`{"path":"b","old_string":"x"}`))
	if len(p.ToolEdits) != 0 {
		t.Fatal("missing new text treated as deletion")
	}
	diff := TextEdit("a", "header\nfirst\ncommon\nlast\nfooter", "header\nsecond\ncommon\nnext\nfooter")
	if diff.Patch != "@@ Replacement @@\n-first\n+second\n common\n-last\n+next" {
		t.Fatalf("bad alignment %q", diff.Patch)
	}
	diff = TextEdit("b", "old", strings.Repeat("新", maxToolPreview))
	if !diff.Truncated || len(diff.Patch) > maxToolPreview+3 || strings.ContainsRune(diff.Patch, '\ufffd') {
		t.Fatal("invalid long preview")
	}
	p = TurnPart{ToolName: "Grep"}
	p.RecordToolInput(json.RawMessage(`{"path":"src","pattern":"foo","unrelated":"secret"}`))
	if p.ToolDetail != "In src" || p.ToolTarget != "foo" {
		t.Fatalf("search scope %+v", p)
	}
}

func TestBoundedOutputPreservesDiagnostics(t *testing.T) {
	for _, input := range []string{strings.Repeat("报错", 18000), strings.Repeat("log\n", 480), strings.Repeat("x", 34000) + strings.Repeat("log\n", 700)} {
		got := ToolOutput("start\n" + input + "\nend")
		if len(got) > maxToolPreview || !strings.HasPrefix(got, "start") || !strings.HasSuffix(got, "end") || strings.Count(got, "… (truncated) …") != 1 || strings.Count(got, "\n") >= 400 || !utf8.ValidString(got) {
			t.Fatal("lost output or broken encoding")
		}
	}
	if ToolOutput("") == "" || ToolOutput(" \t\n") != " \t\n" {
		t.Fatal("empty results should complete, whitespace should survive")
	}
}

func TestTaskDetails(t *testing.T) {
	p := TurnPart{ToolName: "TodoList"}
	p.RecordToolInput([]byte(`{"todos":[{"title":"run","status":"in_progress"},{"content":"ship","status":"pending"}],"hidden":"secret"}`))
	if p.ToolTarget != "2 tasks" || p.ToolDetail != "[in progress] run\n[pending] ship" {
		t.Fatal(p)
	}
}

func TestDelegationToolDetails(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"invoke_subagent", `{"TypeName":"review","Prompt":"verify"}`},
		{"subagent", `{"agent":"review","description":"verify","prompt":"longer"}`},
		{"Agent", `{"subagent_type":"review","description":"verify"}`},
		{"spawn_agent", `{"agent_type":"review","message":"verify"}`},
	} {
		p := TurnPart{ToolName: tc.name}
		p.RecordToolInput([]byte(tc.args))
		if p.ToolTarget != "verify" || p.ToolDetail != "review" {
			t.Errorf("%s %+v", tc.name, p)
		}
	}
}
