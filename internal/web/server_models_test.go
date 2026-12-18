package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/nexustar/usher/internal/agy"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/router"
)

func TestRefreshAntigravityModels(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "agy")
	if err := os.WriteFile(cmd, []byte("#!/bin/sh\ntest \"$1\" = models || exit 1\ncat \"$0.list\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(list string) {
		t.Helper()
		if err := os.WriteFile(cmd+".list", []byte(list), 0600); err != nil {
			t.Fatal(err)
		}
	}
	catalog := &agy.ModelCatalog{Cmd: cmd}
	backends := map[string]backend.Backend{"agy": {Runtime: stubRuntime{}, Models: catalog}, "other": {}}
	s := &Server{router: router.New(nil, backends, "agy", nil, nil, nil, nil)}
	get := func(query string, want int) []backend.Model {
		t.Helper()
		res := httptest.NewRecorder()
		s.handleModels(res, httptest.NewRequest(http.MethodGet, "/api/models"+query, nil))
		if res.Code != want {
			t.Fatalf("GET %s returned %d: %s", query, res.Code, res.Body)
		}
		if want != http.StatusOK {
			return nil
		}
		var body struct {
			Models   map[string][]backend.Model
			Defaults map[string]string
		}
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		models := body.Models["agy"]
		if len(models) == 0 || body.Defaults["agy"] != models[0].ID {
			t.Fatalf("invalid model snapshot: %+v", body)
		}
		return models
	}
	write("gemini-helium-high\tGemini Helium (High)\n")
	if got := get("", 200); len(got) != 1 {
		t.Fatal(got)
	}
	write("gemini-4-neon-high\tGemini 4 Neon (High)\n" +
		"gemini-pro-orchestrator\tOrchestrator (Carbon)\n" +
		"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
		"claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)\n")
	got := get("?refresh=agy", 200)
	if len(got) != 4 || got[0].ID != "gemini-4-neon" || got[1].DisplayName != "Orchestrator (Carbon)" ||
		got[2].ID != "claude-opus-5-5" || len(got[2].ThinkingLevels) != 2 || got[3].DisplayName != "Claude Sonnet 5.5" {
		t.Fatalf("refreshed models: %+v", got)
	}
	write("")
	get("?refresh=agy", 502)
	if got := get("", 200); len(got) != 4 {
		t.Fatalf("lost last good roster: %+v", got)
	}
	get("?refresh=other", 400)
}
