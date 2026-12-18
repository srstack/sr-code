package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// OpenCode's runtime MCP API is scoped to a working directory. Concurrent
// turns share a connection. Never edit the user's configuration on disk.
type workspaceTools struct {
	exe, socket string
	mu          sync.Mutex
	active      map[string]*workspaceServer
}

type workspaceServer struct {
	once    sync.Once
	users   int
	service *v2Service // only set for registrations we created
	query   string
}

func (r *APIRuntime) SetSRCodeTools(exe, hookSock string) {
	r.tools = &workspaceTools{exe: exe, socket: hookSock, active: make(map[string]*workspaceServer)}
}

const mcpPath = "/api/experimental/mcp/srcode"

// Pin all requests to one service. In particular cleanup must never start
// a new background service or remove a server on a replacement instance.
func (svc *v2Service) mcpRequest(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(svc.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("opencode", svc.Password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return v2Do(req)
}

func (s *workspaceServer) connect(ctx context.Context, tools *workspaceTools, cwd string) error {
	svc, err := v2ReadService()
	if err != nil {
		return err
	}
	s.query = "?" + url.Values{"location[directory]": {cwd}}.Encode()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		raw, err := svc.mcpRequest(ctx, http.MethodGet, "/api/mcp"+s.query, nil)
		if err != nil {
			return err
		}
		var list struct {
			Data []struct {
				Name   string
				Status struct{ Status string }
			}
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		if list.Data == nil {
			return fmt.Errorf("missing MCP server list")
		}
		for _, server := range list.Data {
			if server.Name != "srcode" {
				continue
			}
			// Leave an existing server and its enabled/disabled state alone.
			if s.service == nil {
				return nil
			}
			switch server.Status.Status {
			case "connected":
				return nil
			case "pending":
			default:
				return fmt.Errorf("MCP server status %q", server.Status.Status)
			}
		}
		if s.service == nil {
			body, _ := json.Marshal(map[string]any{"config": map[string]any{
				"type": "local", "command": []string{tools.exe, "mcp-stdio"}, "cwd": cwd,
				// Direct calls appear in the tool stream with file_path. Code
				// mode hides the invocation inside a generic execute call.
				"codemode":    false,
				"environment": map[string]string{"USHER_HOOK_SOCK": tools.socket},
			}})
			if _, err := svc.mcpRequest(ctx, http.MethodPut, mcpPath+s.query, body); err != nil {
				return err
			}
			s.service = svc
		}
		// The PUT acknowledges registration before tools/list has completed.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (r *APIRuntime) acquireTools(ctx context.Context, cwd string) func() {
	t := r.tools
	if t == nil || !filepath.IsAbs(cwd) {
		return func() {}
	}
	cwd = filepath.Clean(cwd)
	t.mu.Lock()
	if t.active == nil {
		t.mu.Unlock()
		return func() {}
	}
	s := t.active[cwd]
	if s == nil {
		s = &workspaceServer{}
		t.active[cwd] = s
	}
	s.users++
	t.mu.Unlock()
	s.once.Do(func() {
		if err := s.connect(ctx, t, cwd); err != nil {
			r.logger.Warn("OpenCode image tool unavailable", "err", err)
		}
	})
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		s.users--
		if s.users == 0 && t.active[cwd] == s {
			delete(t.active, cwd)
			r.removeTools(s)
		}
	}
}

func (r *APIRuntime) removeTools(s *workspaceServer) {
	s.once.Do(func() {}) // synchronize shutdown with an in-flight registration
	if s.service == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := s.service.mcpRequest(ctx, http.MethodDelete, mcpPath+s.query, nil); err != nil {
		r.logger.Warn("OpenCode image tool cleanup failed", "err", err)
	}
}
