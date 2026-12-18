package main

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
)

func TestAgentFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	commands := agentFlags(fs)
	want := agentCommands{claude: "claude", codex: "codex", pi: "pi", openCode2: "opencode2", dsh: "dsh", kiro: "kiro-cli", agy: "agy", kimi: "kimi"}
	if *commands != want {
		t.Fatalf("defaults: %+v", *commands)
	}
	if err := fs.Parse([]string{"--kimi", "/opt/bin/kimi", "--codex="}); err != nil {
		t.Fatal(err)
	}
	if commands.kimi != "/opt/bin/kimi" || commands.codex != "" {
		t.Fatalf("overrides: %+v", *commands)
	}
	if err := fs.Parse([]string{"--kimi="}); err != nil || commands.kimi != "" {
		t.Fatalf("disable Kimi: %q, %v", commands.kimi, err)
	}
}

func TestAgentPath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	for _, name := range []string{"claude", "codex", "pi", "kiro-cli", "opencode2", "agy", "kimi", "dsh"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, cmd := range []string{name, path, "./" + name} {
			if got := agentPath(cmd); got != path {
				t.Errorf("agentPath(%q) = %q, want %q", cmd, got, path)
			}
		}
	}
	if err := os.WriteFile("unavailable", nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"", "missing", dir, "./unavailable"} {
		if got := agentPath(cmd); got != "" {
			t.Errorf("agentPath(%q) = %q, want disabled", cmd, got)
		}
	}
}

func TestProbeKimi(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "custom-kimi")
	const script = `#!/bin/sh
case "$1" in
    --version) printf '%s\n' "$VERSION" ;;
    --help) printf '%s\n' "$HELP" ;;
    *) exit 1 ;;
esac
`
	if err := os.WriteFile(cmd, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, version, help string
		wantWeb, wantErr    bool
	}{
		{"native", "2.10.1", "Commands:\n  acp [options]   Serve\n  web [options]   Open", true, false},
		{"acp only", "Kimi Code v2.10.1", "  acp [options]   Serve", false, false},
		{"different program", "2.5.0", "Try acp or web\n  web [options]", false, true},
		{"legacy", "1.2.3", "acp\nweb", false, true},
		{"not v2", "12.0.3", "acp\nweb", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("VERSION", tt.version)
			t.Setenv("HELP", tt.help)
			web, err := probeKimi(t.Context(), cmd)
			if (err != nil) != tt.wantErr || web != tt.wantWeb {
				t.Fatalf("web=%t, err=%v", web, err)
			}
		})
	}
}

func TestKimiProbeCancellation(t *testing.T) {
	cmd := filepath.Join(t.TempDir(), "kimi")
	if err := os.WriteFile(cmd, []byte("#!/bin/sh\nexec sleep 20\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := probeKimi(ctx, cmd); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("probe: %v", err)
	}
}

type stubRuntime struct{ backend.Runtime }

func TestPreferredBackendSkipsReadOnly(t *testing.T) {
	backends := map[string]backend.Backend{"claude": {}, "kimi": {Runtime: stubRuntime{}}}
	if got := preferredBackend(backends); got != "kimi" {
		t.Fatal(got)
	}
	backends["codex"] = backend.Backend{Runtime: stubRuntime{}}
	if got := preferredBackend(backends); got != "codex" {
		t.Fatal(got)
	}
	delete(backends, "codex")
	delete(backends, "kimi")
	if got := preferredBackend(backends); got != "claude" {
		t.Fatal(got)
	}
}
