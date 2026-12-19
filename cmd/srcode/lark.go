package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nexustar/usher/internal/pluginapi"
)

type larkPlugin struct {
	path, appID, secret, chatID, users string
}

func configuredLark(command string, logger *slog.Logger) *larkPlugin {
	// Capture the secret before launching any agent processes. Only the
	// plugin needs it, including when it restarts after a connection failure.
	secret := strings.TrimSpace(os.Getenv("LARK_APP_SECRET"))
	_ = os.Unsetenv("LARK_APP_SECRET")
	app := strings.TrimSpace(os.Getenv("LARK_APP_ID"))
	chat := strings.TrimSpace(os.Getenv("LARK_OC_ID"))
	users := strings.TrimSpace(os.Getenv("LARK_OU_ID"))
	if command == "" || (app == "" && secret == "" && chat == "" && users == "") {
		return nil
	}
	// An empty allowlist enables every group member in standalone mode.
	// Never silently select that behavior for managed starts.
	if app == "" || secret == "" || chat == "" || users == "" {
		logger.Warn("Lark disabled: set LARK_APP_ID, LARK_APP_SECRET, LARK_OC_ID and LARK_OU_ID")
		return nil
	}
	for id := range strings.SplitSeq(users, ",") {
		if !strings.HasPrefix(strings.TrimSpace(id), "ou_") {
			logger.Warn("Lark disabled: LARK_OU_ID must contain comma-separated open IDs")
			return nil
		}
	}
	var path string
	if command == "srcode-lark" {
		if exe, err := os.Executable(); err == nil {
			path = agentPath(filepath.Join(filepath.Dir(exe), command))
		}
	}
	if path == "" {
		path = agentPath(command)
	}
	if path == "" {
		logger.Warn("Lark disabled: install srcode-lark alongside srcode or specify --lark")
		return nil
	}
	return &larkPlugin{path: path, appID: app, secret: secret, chatID: chat, users: users}
}

func startPlugins(parent context.Context, server *pluginapi.Server, dir string, lark *larkPlugin, logger *slog.Logger) func() {
	ln, err := pluginapi.ListenUnixSocket(pluginapi.SocketPath(dir))
	if err != nil {
		logger.Warn("plugin API unavailable", "err", err)
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer cancel()
		if err := server.Serve(ctx, ln); err != nil && ctx.Err() == nil {
			logger.Warn("plugin API stopped", "err", err)
		}
	})
	if lark != nil {
		wg.Go(func() { lark.run(ctx, dir, logger) })
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

func (p *larkPlugin) run(ctx context.Context, dir string, logger *slog.Logger) {
	delay := time.Second
	for ctx.Err() == nil {
		cmd := exec.CommandContext(ctx, p.path,
			"--app-id", p.appID, "--chat-id", p.chatID, "--allowed-user-ids", p.users,
			"--srcode-socket", pluginapi.SocketPath(dir), "--state", filepath.Join(dir, "lark-threads.json"),
			"--config", filepath.Join(dir, "lark-config.json"))
		cmd.Env = append(os.Environ(), "LARK_APP_SECRET="+p.secret)
		cmd.Stderr = os.Stderr
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 5 * time.Second
		start := time.Now()
		err := cmd.Run()
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		logger.Warn("Lark plugin exited, restarting", "err", err, "delay", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
			delay = min(2*delay, time.Minute)
		}
	}
}
