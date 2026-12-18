package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/agy"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/dsh"
	"github.com/nexustar/usher/internal/kimi"
	"github.com/nexustar/usher/internal/kiro"
)

// Exercise the adapters' actual worker paths, including a cold resume. A
// successful initialize alone doesn't imply the session received the server.
func TestManagedACPTools(t *testing.T) {
	const agent = `#!/bin/sh
i=0
while IFS= read -r line; do
  i=$((i+1))
  case "$i" in
    1) result='{}' ;;
    2) printf '%s\n' "$line" >> requests
       result='{"sessionId":"sess_test","configOptions":[{"id":"model","currentValue":"demo"},{"id":"thought_level","currentValue":"high"}]}' ;;
    *) result='{"stopReason":"end_turn"}' ;;
  esac
  printf '{"jsonrpc":"2.0","id":%d,"result":%s}\n' "$i" "$result"
done
`
	for _, name := range []string{"kimi", "dsh", "kiro", "kiro-legacy", "agy"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dir := t.TempDir()
			t.Setenv("KIMI_CODE_HOME", dir)
			cmd := filepath.Join(dir, "agent")
			if err := os.WriteFile(cmd, []byte(agent), 0700); err != nil {
				t.Fatal(err)
			}
			servers := acp.SRCodeTools("/bin/srcode", "/tmp/hook.sock")
			var rt backend.Runtime
			resume := "session/load"
			switch name {
			case "kimi":
				r := kimi.NewRuntime(cmd, nil, 1, nil)
				r.MCPServers = servers
				rt, resume = r, "session/resume"
			case "dsh":
				r := dsh.NewRuntime(cmd, nil, nil)
				r.MCPServers = servers
				rt, resume = r, "session/resume"
			case "kiro", "kiro-legacy":
				r := kiro.NewRuntime(cmd, dir, 1, nil, nil)
				r.MCPServers = servers
				rt = r
			case "agy":
				r := agy.NewRuntime(cmd, dir, 1, nil, nil)
				r.MCPServers = servers
				rt = r
			}
			defer rt.Shutdown()
			id := "legacy"
			methods := []string{resume}
			if name != "kiro-legacy" {
				var events <-chan backend.Event
				var err error
				id, events, err = rt.Start(ctx, backend.StartRequest{Cwd: dir, Prompt: "hello"})
				if err != nil {
					t.Fatal(err)
				}
				for range events {
				}
				if err := rt.Kill(id); err != nil {
					t.Fatal(err)
				}
				methods = []string{"session/new", resume}
			}
			events, err := rt.Send(ctx, id, "hello", dir)
			if err != nil {
				t.Fatal(err)
			}
			for range events {
			}
			data, err := os.ReadFile(filepath.Join(dir, "requests"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != len(methods) {
				t.Fatalf("unexpected opens: %s", data)
			}
			for i, line := range lines {
				var req struct {
					Method string
					Params struct {
						MCPServers []acp.MCPServer
						SessionID  string
					}
				}
				if err := json.Unmarshal([]byte(line), &req); err != nil || req.Method != methods[i] || len(req.Params.MCPServers) != 1 || req.Params.MCPServers[0].Name != "srcode" || (req.Method == resume && req.Params.SessionID != id) {
					t.Fatalf("unexpected %s request: %s", methods[i], line)
				}
			}
		})
	}
}
