package pi

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nexustar/usher/internal/backend"
)

func TestModelsMissingCache(t *testing.T) {
	m := Models{Path: filepath.Join(t.TempDir(), "missing.json")}
	models, err := m.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if models != nil {
		t.Fatalf("Models() = %#v, want nil", models)
	}
}

func TestModelsPersistsCatalog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "pi-models.json")
	want := []backend.Model{{
		ID:             "openai-codex/gpt-5.4",
		DisplayName:    "GPT-5.4",
		ThinkingLevels: []string{"off", "high"},
	}}
	if err := (Models{Path: path}).write(want); err != nil {
		t.Fatal(err)
	}

	// A fresh value must recover the catalog from disk; there is no memory cache.
	got, err := (Models{Path: path}).Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != want[0].ID || got[0].DisplayName != want[0].DisplayName {
		t.Fatalf("Models() = %#v, want %#v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("cache permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestThinkingLevelOnStart(t *testing.T) {
	dir := t.TempDir()
	m := Models{Path: filepath.Join(dir, "models.json")}
	if err := m.write([]backend.Model{{ID: "provider/model", ThinkingLevels: []string{"off", "high"}}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"provider/model#low", "unknown#high", "provider/model#"} {
		if m.ValidateModel(t.Context(), id) == nil {
			t.Fatalf("accepted unsupported model or effort %q", id)
		}
	}
	bin := filepath.Join(dir, "fake-pi")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"", "off", "high"} {
		id := "provider/model"
		want := []string{"--model", id}
		if effort != "" {
			id += "#" + effort
			want = append(want, "--thinking", effort)
		}
		if err := m.ValidateModel(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		c, err := startClient(bin, dir, "", dir, id, nil)
		if err != nil {
			t.Fatal(err)
		}
		<-c.done
		if !slices.Equal(c.cmd.Args[5:], want) {
			t.Fatalf("args for %s = %q, want model flags %q", id, c.cmd.Args, want)
		}
	}
}

func TestModelsFromRPC(t *testing.T) {
	raw := []byte(`{"models":[
		{"provider":"openai-codex","id":"gpt-5.4","name":"GPT-5.4","reasoning":true},
		{"provider":"google","id":"gemini-flash","name":"","reasoning":false},
		{"provider":"","id":"invalid"}
	]}`)
	got, err := modelsFromRPC(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("models = %#v, want 2 entries", got)
	}
	if got[0].ID != "openai-codex/gpt-5.4" || len(got[0].ThinkingLevels) == 0 {
		t.Fatalf("reasoning model = %#v", got[0])
	}
	if got[1].ID != "google/gemini-flash" || got[1].DisplayName != "gemini-flash" {
		t.Fatalf("fallback name model = %#v", got[1])
	}
}

func TestColdCatalogUsesPiCapabilities(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "pi")
	const script = `#!/bin/sh
case "$*" in *--no-session*) ;; *) exit 1 ;; esac
IFS= read -r line
printf '%s\n' '{"type":"response","id":"1","success":true,"data":{"models":[{"provider":"p","id":"m","reasoning":true,"thinkingLevelMap":{"minimal":null,"max":"max"}}]}}'
IFS= read -r line
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c := Models{Path: filepath.Join(dir, "models.json"), Bin: bin, SessionsDir: dir}
	models, err := c.Models(t.Context())
	if err != nil || len(models) != 1 || !slices.Equal(models[0].ThinkingLevels, []string{"off", "low", "medium", "high", "max"}) {
		t.Fatalf("models=%+v, err=%v", models, err)
	}
}
