package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type larkFileConfig struct {
	TrustedWorkspaces []string `json:"trusted_workspaces"`
}

func loadLarkConfig(path string) ([]string, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Lark config: %w", err)
	}
	var cfg larkFileConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse Lark config %s: %w", path, err)
	}
	if len(cfg.TrustedWorkspaces) == 0 {
		return nil, fmt.Errorf("Lark config %s: trusted_workspaces must contain at least one directory", path)
	}
	trusted := make([]string, 0, len(cfg.TrustedWorkspaces))
	seen := map[string]bool{}
	for _, path := range cfg.TrustedWorkspaces {
		resolved, err := resolveWorkspace(path)
		if err != nil {
			return nil, fmt.Errorf("Lark trusted workspace %q: %w", path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, fmt.Errorf("Lark trusted workspace %q: %w", path, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("Lark trusted workspace %q is not a directory", path)
		}
		if !seen[resolved] {
			seen[resolved] = true
			trusted = append(trusted, resolved)
		}
	}
	return trusted, nil
}

func resolveWorkspace(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("path is empty")
	}
	path, err := expandGuestCwd(path)
	if err != nil {
		return "", err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", err
	}
	current := filepath.Clean(path)
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path), nil
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}

func workspaceWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func (h *Hub) workspaceTrusted(path string) bool {
	if h.trustedWorkspaces == nil {
		return true
	}
	resolved, err := resolveWorkspace(path)
	if err != nil {
		return false
	}
	for _, root := range h.trustedWorkspaces {
		if workspaceWithin(root, resolved) {
			return true
		}
	}
	return false
}

func (h *Hub) sessionTrusted(sessionID string) bool {
	if h.trustedWorkspaces == nil {
		return true
	}
	h.workspaceTrustMu.Lock()
	trusted, ok := h.workspaceTrust[sessionID]
	h.workspaceTrustMu.Unlock()
	if ok {
		return trusted
	}
	sess, ok := h.router.GetSession(sessionID)
	if !ok {
		return false
	}
	trusted = h.workspaceTrusted(sess.Cwd)
	h.workspaceTrustMu.Lock()
	h.workspaceTrust[sessionID] = trusted
	h.workspaceTrustMu.Unlock()
	return trusted
}
