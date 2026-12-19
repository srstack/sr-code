package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/pluginapi"
)

func setLarkEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LARK_APP_ID", "cli_test")
	t.Setenv("LARK_APP_SECRET", "test-only-secret")
	t.Setenv("LARK_OC_ID", "oc_test")
	t.Setenv("LARK_OU_ID", "ou_one,ou_two")
}

func TestLarkRequiresExplicitAllowlist(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	for _, key := range []string{"LARK_APP_ID", "LARK_APP_SECRET", "LARK_OC_ID", "LARK_OU_ID"} {
		setLarkEnv(t)
		t.Setenv(key, "")
		if configuredLark("/bin/sh", logger) != nil {
			t.Fatalf("enabled with missing %s", key)
		}
	}
	for _, invalid := range []string{", ,", "oc_chat", "ou_first,invalid"} {
		setLarkEnv(t)
		t.Setenv("LARK_OU_ID", invalid)
		if configuredLark("/bin/sh", logger) != nil {
			t.Fatal("enabled with invalid allowlist")
		}
	}
	setLarkEnv(t)
	if configuredLark("", logger) != nil || os.Getenv("LARK_APP_SECRET") != "" || strings.Contains(logs.String(), "test-only-secret") {
		t.Fatal("disabled plugin started or leaked credentials")
	}
}

func TestManagedLarkLifecycle(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "srcode-lark")
	// Exit once to exercise supervision. The second process must receive
	// TERM and exit before the server returns.
	const script = `#!/bin/sh
set -eu
cd "$(dirname "$0")"
test -S plugin.sock
test "$LARK_APP_SECRET" = test-only-secret
if ! test -f args; then
  printf '%s\n' "$@" > args
  exit 1
fi
trap 'echo stopped > stopped; exit 0' TERM
echo ready > ready
while :; do sleep 0.05; done
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	setLarkEnv(t)
	logger := slog.Default()
	p := configuredLark(bin, logger)
	if p == nil || os.Getenv("LARK_APP_SECRET") != "" {
		t.Fatal("plugin not configured or secret left in agent environment")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	stop := startPlugins(ctx, pluginapi.NewServer(nil, dir, logger), dir, p, logger)
	defer stop()
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("plugin never restarted")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := pluginapi.NewClient(pluginapi.SocketPath(dir), logger).Ping(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "args"))
	want := strings.Join([]string{"--app-id", "cli_test", "--chat-id", "oc_test", "--allowed-user-ids", "ou_one,ou_two",
		"--srcode-socket", pluginapi.SocketPath(dir), "--state", filepath.Join(dir, "lark-threads.json"),
		"--config", filepath.Join(dir, "lark-config.json"), ""}, "\n")
	if err != nil || string(got) != want {
		t.Fatal("unexpected plugin arguments")
	}
	stop()
	if _, err := os.Stat(filepath.Join(dir, "stopped")); err != nil {
		t.Fatal("plugin not stopped cleanly")
	}
	if _, err := os.Stat(pluginapi.SocketPath(dir)); !os.IsNotExist(err) {
		t.Fatal("plugin socket remained after shutdown")
	}
}
