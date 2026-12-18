package modelcatalog

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCodexModels(t *testing.T) {
	ctx := context.Background()
	got, err := (&Codex{Path: "/no/such/models_cache.json"}).Models(ctx)
	if err != nil || len(got) != 2 || got[0].ID != "gpt-5.5" {
		t.Fatalf("missing-cache fallback = %v, %v; want gpt-5.5 then mini", got, err)
	}

	p := filepath.Join(t.TempDir(), "models_cache.json")
	if err := os.WriteFile(p, []byte(`{"models":[
		{"slug":"gpt-5.5","display_name":"GPT-5.5","visibility":"list","priority":2,"default_reasoning_level":"low","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}]},
		{"slug":"auto-review","display_name":"x","visibility":"hide","priority":1,"default_reasoning_level":"high"},
		{"slug":"gpt-5.4-mini","display_name":"GPT-5.4 Mini","visibility":"list","priority":1}
	]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog := &Codex{Path: p}
	got, err = catalog.Models(ctx)
	if err != nil || len(got) != 2 || got[0].ID != "gpt-5.4-mini" || got[1].ID != "gpt-5.5" {
		t.Fatalf("catalog parse/sort = %v, %v; want mini then 5.5", got, err)
	}
	if levels := got[1].ThinkingLevels; len(levels) != 2 || levels[0] != "low" || levels[1] != "high" {
		t.Errorf("gpt-5.5 thinking levels = %v, want [low high]", levels)
	}
	// A refreshed models_cache.json invalidates the process cache immediately.
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(p, []byte(`{"models":[
		{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","visibility":"list","priority":1,"supported_reasoning_levels":[{"effort":"low"},{"effort":"ultra"}]}
	]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = catalog.Models(ctx)
	if err != nil || len(got) != 1 || got[0].ID != "gpt-6.3-astra" || len(got[0].ThinkingLevels) != 2 {
		t.Fatalf("after cache refresh = %v, %v; want gpt-6.3-astra with levels", got, err)
	}
	if err := os.WriteFile(p, []byte(`{"models":[
		{"slug":"gpt-5.5","display_name":"GPT-5.5","visibility":"list","priority":2,"default_reasoning_level":"low"},
		{"slug":"auto-review","display_name":"x","visibility":"hide","priority":1,"default_reasoning_level":"high"},
		{"slug":"gpt-5.4-mini","display_name":"GPT-5.4 Mini","visibility":"list","priority":1}
	]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Models(ctx); err != nil {
		t.Fatal(err)
	}
	if effort, _ := catalog.DefaultEffort(ctx, "gpt-5.5"); effort != "low" {
		t.Errorf("default effort = %q, want low", effort)
	}
	if effort, _ := catalog.DefaultEffort(ctx, "auto-review"); effort != "high" {
		t.Errorf("hidden model default effort = %q, want high", effort)
	}
	if def, _ := catalog.DefaultModel(ctx); def != "gpt-5.4-mini" {
		t.Errorf("default model = %q, want catalog-leading gpt-5.4-mini", def)
	}
	// ValidateModel is intentionally permissive (custom providers make any
	// hardcoded list wrong).
	if err := catalog.ValidateModel(ctx, "anything-at-all"); err != nil {
		t.Errorf("permissive validation rejected: %v", err)
	}
}

func TestCodexConfigProfileAndAppServerCatalog(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(`
profile = "fast" # active profile
model = "gpt-6.2-sol"
model_reasoning_effort = "medium"
model_catalog_json = "catalog.json"

[profiles.fast]
model = "gpt-6.3-astra"
model_reasoning_effort = "high"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := codexModelConfig(cfgPath)
	if cfg.Model != "gpt-6.3-astra" || cfg.ReasoningEffort != "high" || cfg.ModelCatalogJSON != "catalog.json" {
		t.Fatalf("config = %+v", cfg)
	}
	if got := codexCatalogJSONPath(cfgPath, cfg.ModelCatalogJSON); got != filepath.Join(dir, "catalog.json") {
		t.Fatalf("catalog_json path = %q", got)
	}

	script := filepath.Join(dir, "fake-codex")
	body := `#!/bin/sh
IFS= read -r init
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"userAgent":"fake/1"}}'
IFS= read -r initialized
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"model/list"'*)
      printf '%s\n' "{\"jsonrpc\":\"2.0\",\"id\":$id,\"result\":{\"data\":[{\"id\":\"gpt-6.3-astra\",\"model\":\"gpt-6.3-astra\",\"displayName\":\"GPT-6.3-Astra\",\"hidden\":false,\"isDefault\":false,\"defaultReasoningEffort\":\"low\",\"supportedReasoningEfforts\":[{\"reasoningEffort\":\"low\"},{\"reasoningEffort\":\"high\"}]},{\"id\":\"gpt-6.2-sol\",\"model\":\"gpt-6.2-sol\",\"displayName\":\"GPT-6.2-Sol\",\"hidden\":false,\"isDefault\":true,\"defaultReasoningEffort\":\"medium\",\"supportedReasoningEfforts\":[{\"reasoningEffort\":\"low\"},{\"reasoningEffort\":\"medium\"}]},{\"id\":\"hidden-one\",\"model\":\"hidden-one\",\"displayName\":\"Hidden\",\"hidden\":true}],\"nextCursor\":null}}" ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &Codex{Cmd: script, ConfigPath: cfgPath, Path: filepath.Join(dir, "models_cache.json")}
	got, err := c.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Order, display names, hidden filtering, and effort levels follow the
	// official app-server response rather than a local priority re-sort.
	if len(got) != 2 || got[0].ID != "gpt-6.3-astra" || got[1].ID != "gpt-6.2-sol" {
		t.Fatalf("models = %+v", got)
	}
	if got[0].DisplayName != "GPT-6.3-Astra" || len(got[0].ThinkingLevels) != 2 {
		t.Fatalf("gpt-6.3 metadata = %+v", got[0])
	}
	// Configured profile model wins as DefaultModel, and profile effort wins
	// as DefaultEffort; the isDefault model still supplies its own default.
	if def, _ := c.DefaultModel(context.Background()); def != "gpt-6.3-astra" {
		t.Errorf("default model = %q, want profile model", def)
	}
	if effort, _ := c.DefaultEffort(context.Background(), "gpt-6.2-sol"); effort != "high" {
		t.Errorf("configured effort = %q, want high", effort)
	}
	// Without the profile/config overrides, app-server isDefault/defaultEffort
	// drive the answers.
	plainCfg := filepath.Join(dir, "plain.toml")
	if err := os.WriteFile(plainCfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c2 := &Codex{Cmd: script, ConfigPath: plainCfg, Path: filepath.Join(dir, "models_cache.json")}
	if def, _ := c2.DefaultModel(context.Background()); def != "gpt-6.2-sol" {
		t.Errorf("default model = %q, want app-server isDefault", def)
	}
	if effort, _ := c2.DefaultEffort(context.Background(), "gpt-6.2-sol"); effort != "medium" {
		t.Errorf("default effort = %q, want medium", effort)
	}
	if effort, _ := c2.DefaultEffort(context.Background(), "gpt-6.3-astra"); effort != "low" {
		t.Errorf("gpt-6.3 default effort = %q, want low", effort)
	}
}

func TestClaudeValidateModel(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	catalog := Claude{}
	for _, model := range []string{"sonnet", "claude-sonnet-4-5-20250929"} {
		if err := catalog.ValidateModel(context.Background(), model); err != nil {
			t.Errorf("valid Claude model %q rejected: %v", model, err)
		}
	}
	if err := catalog.ValidateModel(context.Background(), "arbitrary"); err == nil {
		t.Error("unknown Claude model accepted")
	}
}

func TestClaudeModelEffort(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	c := &Claude{}
	for _, m := range []string{"opus#xhigh", "claude-sonnet-4-6#high", "claude-opus-4-7[1m]#max", "claude-fable-5-2#xhigh"} {
		if err := c.ValidateModel(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []string{"haiku#high", "claude-sonnet-4-6#xhigh", "claude-sonnet-4-5#high", "opus#bad"} {
		if c.ValidateModel(t.Context(), m) == nil {
			t.Errorf("accepted %q", m)
		}
	}
}

func TestClaudeUsesCLICapabilitiesIncludingDefault(t *testing.T) {
	t.Setenv("ANTHROPIC_MODEL", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	bin := filepath.Join(t.TempDir(), "claude")
	const script = `#!/bin/sh
case "$*" in *--no-session-persistence*) ;; *) exit 1 ;; esac
IFS= read -r line
printf '%s\n' '{"type":"control_response","response":{"request_id":"models","response":{"models":[{"value":"default","displayName":"Default","supportedEffortLevels":["low","high"]},{"value":"haiku","supportedEffortLevels":["low","medium"]}]}}}'
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c := &Claude{Cmd: bin}
	ctx := t.Context()
	if def, err := c.DefaultModel(ctx); err != nil || def != "default" {
		t.Fatalf("default=%q err=%v", def, err)
	}
	for _, ref := range []string{"default#high", "haiku#medium"} {
		if err := c.ValidateModel(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}
	if c.ValidateModel(ctx, "haiku#high") == nil {
		t.Fatal("accepted unavailable level")
	}
}
