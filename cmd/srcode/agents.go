package main

import (
	"context"
	"flag"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/backend"
)

type agentCommands struct {
	claude, codex, pi, openCode2, dsh, kiro, agy, kimi string
}

func agentFlags(fs *flag.FlagSet) *agentCommands {
	var c agentCommands
	register := func(dst *string, name, binary, agent string) {
		fs.StringVar(dst, name, binary, agent+" executable name or path; empty disables the agent")
	}
	register(&c.claude, "claude", "claude", "Claude Code")
	register(&c.codex, "codex", "codex", "Codex")
	register(&c.pi, "pi", defaultPiCmd(), "Pi")
	register(&c.openCode2, "opencode2", "opencode2", "OpenCode 2")
	register(&c.dsh, "dsh", "dsh", "DeepSeek Harness")
	register(&c.kiro, "kiro", "kiro-cli", "Kiro")
	register(&c.agy, "agy", "agy", "Antigravity")
	register(&c.kimi, "kimi", "kimi", "Kimi Code 2.x")
	return &c
}

// Resolve once before any worker switches to the session's working directory.
// An explicit empty flag must never fall back to a binary on PATH.
func agentPath(command string) string {
	if command == "" {
		return ""
	}
	path, err := exec.LookPath(command)
	if err != nil {
		return ""
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return ""
	}
	return path
}

// A different CLI also installs a "kimi" executable. Check the protocol we
// need before creating a session directory or starting any background work.
var kimi2Version = regexp.MustCompile(`(?i)(^|\s)v?2\.\d+\.\d+([-+][\w.-]+)?($|\s)`)

func probeKimi(ctx context.Context, path string) (web bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output := func(arg string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, arg)
		cmd.WaitDelay = 250 * time.Millisecond
		data, err := cmd.Output()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", arg, err)
		}
		return data, nil
	}
	version, err := output("--version")
	if err != nil {
		return false, err
	}
	if !kimi2Version.Match(version) {
		return false, fmt.Errorf("expected Kimi Code 2.x")
	}
	help, err := output("--help")
	if err != nil {
		return false, err
	}
	var acp bool
	for line := range strings.SplitSeq(string(help), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "acp":
			acp = true
		case "web":
			web = true
		}
	}
	if !acp {
		return false, fmt.Errorf("missing acp command")
	}
	return web, nil
}

// Preserve the usual preference order, skipping history-only agents when
// there is a runtime available to start a session.
func preferredBackend(backends map[string]backend.Backend) string {
	fallback := ""
	for _, name := range []string{"claude", "codex", "pi", "opencode2", "kiro", "agy", "kimi", "dsh"} {
		b, ok := backends[name]
		if !ok {
			continue
		}
		if b.Runtime != nil {
			return name
		}
		if fallback == "" {
			fallback = name
		}
	}
	return fallback
}
