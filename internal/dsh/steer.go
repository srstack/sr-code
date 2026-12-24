package dsh

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/acpsession"
	"github.com/nexustar/usher/internal/hook"
)

//go:embed steer.mjs
var steerPlugin []byte

// Load a process-local Cordis overlay. No profile edits, extra session
// writers or listening sockets. Older launchers can fall back to plain ACP.
func openWithSteering(ctx context.Context, cmd string, args []string, cwd string, hooks *hook.Manager) (*acp.Conn, acpsession.InjectFunc, error) {
	dir, err := os.MkdirTemp("", "srcode-dsh-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	plugin, err := filepath.Abs(filepath.Join(dir, "steer.mjs"))
	if err != nil {
		return nil, nil, err
	}
	if err = os.WriteFile(plugin, steerPlugin, 0600); err != nil {
		return nil, nil, err
	}
	patch := filepath.Join(filepath.Dir(plugin), "cordis.yml")
	overlay, _ := json.Marshal([]any{map[string]any{"insert": []any{map[string]string{"id": "srcode-steer", "name": plugin}}}})
	if err = os.WriteFile(patch, overlay, 0600); err != nil {
		return nil, nil, err
	}
	input, requests, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer input.Close()
	replies, output, err := os.Pipe()
	if err != nil {
		requests.Close()
		return nil, nil, err
	}
	defer output.Close()
	closePipes := func() { requests.Close(); replies.Close() }
	conn, err := acp.StartWorker(cmd, append(args, "--patch", patch), cwd, hooks, input, output)
	if err != nil {
		closePipes()
		return nil, nil, err
	}
	go func() { <-conn.Done(); closePipes() }()
	if err = conn.Initialize(ctx); err != nil {
		conn.Close()
		return nil, nil, err
	}
	reader := bufio.NewReader(replies)
	replies.SetReadDeadline(time.Now().Add(time.Second))
	if line, _ := reader.ReadString('\n'); line != "ready\n" {
		closePipes()
		return conn, nil, nil
	}
	// The router serializes insertions per turn. A missing ACK poisons
	// this channel so a late reply can never acknowledge the next request.
	return conn, func(ctx context.Context, id, text string) error {
		end, ok := ctx.Deadline()
		if !ok {
			end = time.Now().Add(15 * time.Second)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		requests.SetWriteDeadline(end)
		replies.SetReadDeadline(end)
		if err := json.NewEncoder(requests).Encode(map[string]string{"id": id, "text": text}); err != nil {
			closePipes()
			return err
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			closePipes()
			return err
		}
		if line == "injected\n" {
			return nil
		}
		if line == "inactive\n" {
			return errors.New("DeepSeek no longer accepts input for this turn")
		}
		return errors.New("DeepSeek could not confirm insertion")
	}, nil
}
