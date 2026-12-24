package web

import (
	"strings"
	"testing"

	"github.com/nexustar/usher/internal/core"
)

func TestMarkdownExport(t *testing.T) {
	var b strings.Builder
	writeMarkdown(&b, []core.Turn{
		{Role: "user", Content: "Look [file: /private/a.png]"},
		{Role: "assistant", Parts: []core.TurnPart{
			{Type: "thinking", Content: "private reasoning"},
			{Type: "tool", ToolName: "Shell", ToolCommand: "test", Content: "```"},
			{Type: "text", Content: "**answer**"},
		}},
		{Role: "user", Parts: []core.TurnPart{{Type: "text", Content: "[file: /private/b.png]"}}},
	})
	out := b.String()
	for _, want := range []string{"## You", "Attachment · a.png", "Attachment · b.png", "## Assistant", "### Tool · Shell", "````\n```\n````", "**answer**"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if strings.Contains(out, "private") {
		t.Fatal(out)
	}
}
