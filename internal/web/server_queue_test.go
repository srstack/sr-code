package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/discovery"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/router"
	"github.com/nexustar/usher/internal/sessionmeta"
	"github.com/nexustar/usher/internal/transcript"
)

// The web contract is independent of agent-specific log formats. Give each
// backend a discovered session and hold its stream open while changing views.
type queueSource struct {
	discovery.ClaudeSource
	name string
}

func (s queueSource) Backend() string { return s.name }

type queueRuntime struct {
	stubRuntime
	release chan backend.Event
}

func (rt queueRuntime) Send(context.Context, string, string, string) (<-chan backend.Event, error) {
	return rt.release, nil
}

func TestSessionQueueSnapshotWithoutEventStream(t *testing.T) {
	names := []string{"claude", "codex", "pi", "opencode2", "kiro", "kiro-legacy", "agy", "dsh", "kimi"}
	rt := queueRuntime{release: make(chan backend.Event)}
	defer close(rt.release)
	backends := make(map[string]backend.Backend)
	var sources []discovery.Source
	for _, name := range names {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "slug"), 0700); err != nil {
			t.Fatal(err)
		}
		line := `{"type":"user","cwd":"/tmp","message":{"role":"user","content":"seed"},"timestamp":"2026-09-01T10:00:00Z"}`
		if err := os.WriteFile(filepath.Join(dir, "slug", name+".jsonl"), []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, queueSource{discovery.NewClaudeSource(dir), name})
		backends[name] = backend.Backend{Runtime: rt, Transcript: transcript.Claude{}}
	}
	d, err := discovery.NewMulti(nil, sources...)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := router.New(d, backends, "claude", broker.New(), hook.New(filepath.Join(dir, "auto.json")),
		sessionmeta.New(filepath.Join(dir, "meta.json"), 0), nil)
	s := &Server{router: r}
	for _, id := range names {
		for _, prefix := range []string{"active-", "pending-"} {
			req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+id+"/send", strings.NewReader(`{"text":"`+prefix+id+`"}`))
			req.SetPathValue("id", id)
			rec := httptest.NewRecorder()
			s.handleSend(rec, req)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("%s: %d %s", id, rec.Code, rec.Body)
			}
		}
	}
	list := httptest.NewRecorder()
	s.handleListSessions(list, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), "send_state") {
		t.Fatalf("unexpected sidebar response: %d %s", list.Code, list.Body)
	}
	for _, id := range names {
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+id, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		s.handleGetSession(rec, req)
		var sess sessionDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
			t.Fatal(err)
		}
		state := sess.SendState
		if rec.Header().Get("Cache-Control") != "no-store" || sess.Backend != id || state == nil || state.ActivePrompt != "active-"+id || len(state.Queue) != 1 || state.Queue[0].Text != "pending-"+id {
			t.Fatalf("%s: incorrect session snapshot: %s", id, rec.Body)
		}
	}
}
