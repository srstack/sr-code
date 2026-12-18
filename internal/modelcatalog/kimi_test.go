package modelcatalog

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestKimiCatalog(t *testing.T) {
	dir := t.TempDir()
	c := &Kimi{Cmd: filepath.Join(dir, "kimi"), ConfigPath: filepath.Join(dir, "config.toml")}
	if err := os.WriteFile(c.ConfigPath, []byte("default_model = \"z/fast\" # preferred\n[thinking]\nenabled=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const cli = `#!/bin/sh
test "$*" = 'provider list --json' || exit 1
echo '{"models":{"a/plain":{"capabilities":[]},"a/select":{"capabilities":["thinking"]},"z/fast":{"displayName":"Fast","capabilities":["thinking","always_thinking"],"supportEfforts":["low","high","max"],"defaultEffort":"high"}}}'
`
	if err := os.WriteFile(c.Cmd, []byte(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	models, err := c.Models(ctx)
	if err != nil || len(models) != 3 || models[0].ID != "z/fast" || models[0].DisplayName != "Fast" || !slices.Equal(models[0].ThinkingLevels, []string{"low", "high", "max"}) || len(models[1].ThinkingLevels) != 0 || !slices.Equal(models[2].ThinkingLevels, []string{"off", "on"}) {
		t.Fatalf("models=%+v err=%v", models, err)
	}
	if effort, err := c.DefaultEffort(ctx, ""); err != nil || effort != "high" {
		t.Fatalf("effort=%q err=%v", effort, err)
	}
	for _, selection := range []string{"default", "z/fast#max", "a/select#off", "a/plain"} {
		if err := c.ValidateModel(ctx, selection); err != nil {
			t.Errorf("%q: %v", selection, err)
		}
	}
	for _, selection := range []string{"z/fast#off", "z/fast#", "a/plain#low", "unknown"} {
		if err := c.ValidateModel(ctx, selection); err == nil {
			t.Errorf("invalid selection accepted: %s", selection)
		}
	}
}
