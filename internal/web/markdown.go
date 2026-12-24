package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/router"
)

var fileMarker = regexp.MustCompile(`\[file: ([^\]\r\n]+)\]`)

func cleanAttachments(text string) string {
	return fileMarker.ReplaceAllStringFunc(text, func(marker string) string {
		return "Attachment · " + filepath.Base(marker[len("[file: "):len(marker)-1])
	})
}

// Export the recorded transcript only. No file access, pending prompts or
// private reasoning. Strip local paths from SR Code's attachment markers.
func writeMarkdown(w io.Writer, turns []core.Turn) {
	fmt.Fprint(w, "# SR Code conversation\n\n")
	block := func(text string) {
		if text == "" {
			return
		}
		n, run := 3, 0
		for _, c := range text {
			if c == '`' {
				run++
				n = max(n, run+1)
			} else {
				run = 0
			}
		}
		fence := strings.Repeat("`", n)
		fmt.Fprintf(w, "%s\n%s\n%s\n\n", fence, text, fence)
	}
	for _, t := range turns {
		title := map[string]string{"assistant": "Assistant", "user": "You", "system": "System"}[t.Role]
		if title == "" {
			continue
		}
		heading := func() {
			if title != "" {
				fmt.Fprintf(w, "## %s\n\n", title)
				title = ""
			}
		}
		if t.Content != "" {
			heading()
			fmt.Fprintf(w, "%s\n\n", cleanAttachments(t.Content))
		}
		for _, p := range t.Parts {
			switch p.Type {
			case "text":
				if p.Content != "" && p.Content != t.Content {
					heading()
					fmt.Fprintf(w, "%s\n\n", cleanAttachments(p.Content))
				}
			case "tool":
				heading()
				fmt.Fprintf(w, "### Tool · %s\n\n", strings.Join(strings.Fields(p.ToolName), " "))
				block(p.ToolCommand)
				for _, edit := range p.ToolEdits {
					block(edit.Patch)
				}
				block(p.Content)
			}
		}
	}
}

func (s *Server) handleMarkdown(w http.ResponseWriter, r *http.Request) {
	turns, _, err := s.router.ReadTurns(r.PathValue("id"), 0)
	if errors.Is(err, router.ErrSessionNotFound) {
		writeErr(w, 404, "session not found")
		return
	}
	if err != nil {
		writeErr(w, 500, "Could not read the transcript")
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sr-code-conversation.md"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	writeMarkdown(w, turns)
}
