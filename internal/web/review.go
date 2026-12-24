package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/router"
)

// Review is an on-demand projection of one transcript. No filesystem reads
// from tool arguments, persisted indexes or read receipts.
type reviewQuery struct {
	Scope, Query string
	Offset       int
}

type reviewRow struct {
	Clipped bool   `json:"clipped,omitempty"`
	Fork    string `json:"fork,omitempty"`
	Turn    int    `json:"turn"` // one-based position in the untrimmed transcript
	Title   string `json:"title"`
	Excerpt string `json:"excerpt"`
	Text    string `json:"text"`
	Kind    string `json:"kind"`
}

type reviewPage struct {
	Items     []reviewRow `json:"items"`
	Count     int         `json:"count"`
	Completed int         `json:"completed,omitempty"`
	Live      bool        `json:"live,omitempty"`
}

const reviewSize = 30
const reviewTextLimit = 12 << 10

func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	var query reviewQuery
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&query) != nil || query.Offset < 0 || len(query.Query) > 1024 {
		writeErr(w, 400, "Invalid review request")
		return
	}
	switch query.Scope {
	case "messages", "files", "failures", "plan":
	default:
		writeErr(w, 400, "Unknown review tab")
		return
	}
	id := r.PathValue("id")
	var live []core.PlanStep
	if query.Scope == "plan" {
		live = s.router.LivePlan(id)
	}
	var turns []core.Turn
	if live == nil {
		var err error
		turns, _, err = s.router.ReadTurns(id, 0)
		if errors.Is(err, router.ErrSessionNotFound) {
			writeErr(w, 404, "Transcript unavailable")
			return
		}
		if err != nil {
			writeErr(w, 500, "Unable to read the conversation")
			return
		}
	}
	sess, _ := s.router.GetSession(id)
	w.Header().Set("Cache-Control", "private, no-store")
	page := reviewTranscript(turns, sess.Cwd, query, live)
	if query.Scope == "messages" && s.router.CanFork(sess) {
		for i, row := range page.Items {
			if row.Kind == "assistant" {
				page.Items[i].Fork = turns[row.Turn-1].UUID
			}
		}
	}
	writeJSON(w, 200, page)
}

// Keep the match visible even in a large log. The returned context is
// explicitly marked when clipped and never splits a UTF-8 code point.
func reviewWindow(text string, at, size int) string {
	if len(text) <= size {
		return text
	}
	start := min(max(0, at-size/3), len(text)-size)
	end := start + size
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	s := text[start:end]
	if start != 0 {
		s = "…" + s
	}
	if end < len(text) {
		s += "…"
	}
	return s
}

func reviewTranscript(turns []core.Turn, cwd string, q reviewQuery, plan []core.PlanStep) reviewPage {
	page := reviewPage{Items: []reviewRow{}, Live: plan != nil}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	add := func(n int, kind, title, text string) {
		at := 0
		if needle != "" {
			at = strings.Index(strings.ToLower(text), needle)
			if at < 0 && !strings.Contains(strings.ToLower(title), needle) {
				return
			}
			at = max(at, 0)
		}
		page.Count++
		if page.Count <= q.Offset || len(page.Items) >= reviewSize {
			return
		}
		if kind == "failure" && needle == "" {
			at = len(text)
		}
		excerpt := strings.Join(strings.Fields(reviewWindow(text, at, 210)), " ")
		page.Items = append(page.Items, reviewRow{Turn: n, Kind: kind, Title: reviewWindow(title, 0, 512), Excerpt: excerpt, Text: reviewWindow(text, at, reviewTextLimit), Clipped: len(text) > reviewTextLimit})
	}
	type fileHistory struct {
		turn, edits int
		clipped     bool
		patches     strings.Builder
	}
	files := map[string]*fileHistory{}
	var paths []string
	planTurn := 0
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if t.Role != "user" && t.Role != "assistant" {
			continue
		}
		if q.Scope == "messages" {
			var text []string
			if t.Content != "" {
				text = append(text, t.Content)
			}
			for _, p := range t.Parts {
				if p.Type == "text" && p.Content != "" && p.Content != t.Content {
					text = append(text, p.Content)
				}
			}
			if len(text) == 0 {
				continue
			}
			title := "Reply"
			if t.Role == "user" {
				title = "You"
			}
			add(i+1, t.Role, title, cleanAttachments(strings.Join(text, "\n\n")))
			continue
		}
		if t.Role != "assistant" {
			continue
		}
		for j := len(t.Parts) - 1; j >= 0; j-- {
			p := t.Parts[j]
			if p.Type != "tool" {
				continue
			}
			switch q.Scope {
			case "plan":
				if plan == nil && p.Plan != nil && !p.Failed {
					plan = p.Plan
					planTurn = i + 1
				}
			case "failures":
				if !p.Failed || core.IsImageTool(p.ToolName) {
					continue
				}
				command := p.ToolCommand
				if command == "" {
					command = p.ToolTarget
				}
				title := strings.TrimSpace(p.ToolName + "  " + command)
				add(i+1, "failure", title, strings.TrimSpace(command+"\n\n"+p.Content))
			case "files":
				if p.Failed {
					continue
				}
				for _, edit := range p.ToolEdits {
					path := edit.Path
					if path == "" {
						continue
					}
					if cwd != "" {
						path = strings.TrimPrefix(path, filepath.Clean(cwd)+string(filepath.Separator))
					}
					f := files[path]
					if f == nil {
						f = &fileHistory{turn: i + 1}
						files[path] = f
						paths = append(paths, path)
					}
					f.edits++
					if f.patches.Len() >= reviewTextLimit {
						f.clipped = true
						continue
					}
					patch := edit.Patch
					if patch == "" && edit.Written != nil {
						patch = *edit.Written
					}
					if patch == "" {
						patch = "No patch recorded"
					}
					f.clipped = f.clipped || edit.Truncated || len(patch) > reviewTextLimit
					fmt.Fprintf(&f.patches, "#%d · %s\n%s\n\n", i+1, p.ToolName, reviewWindow(patch, 0, reviewTextLimit))
				}
			}
		}
		if q.Scope == "plan" && plan != nil {
			break
		}
	}
	for _, path := range paths {
		f := files[path]
		before := len(page.Items)
		add(f.turn, "file", path, strings.TrimSpace(f.patches.String()))
		if len(page.Items) > before {
			row := &page.Items[len(page.Items)-1]
			row.Clipped = row.Clipped || f.clipped
			row.Excerpt = fmt.Sprintf("%d recorded edits · latest #%d", f.edits, f.turn)
			if f.edits == 1 {
				row.Excerpt = fmt.Sprintf("1 recorded edit · #%d", f.turn)
			}
		}
	}
	normalize := strings.NewReplacer("_", "", "-", "", " ", "")
	for _, step := range plan {
		kind, title := "other", step.Status
		switch normalize.Replace(strings.ToLower(step.Status)) {
		case "":
			title = "Unspecified"
		case "pending", "todo", "notstarted":
			kind, title = "pending", "Pending"
		case "completed", "complete", "done":
			kind, title = "done", "Done"
		case "inprogress", "running", "active":
			kind, title = "active", "In progress"
		}
		before := page.Count
		add(planTurn, kind, title, step.Title)
		if kind == "done" && page.Count > before {
			page.Completed++
		}
	}
	return page
}
