package pluginapi

import (
	"context"
	"net/http"
	neturl "net/url"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

func (s *Server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.router.ListSessions()})
}

func (s *Server) handleBackends(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"backends": s.router.Backends()})
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("backend")
	if name == "" {
		writeError(w, http.StatusBadRequest, "backend is required")
		return
	}
	models, err := s.router.Models(r.Context(), name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (c *Client) ListSessions() []core.Session {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out struct {
		Sessions []core.Session `json:"sessions"`
	}
	if err := c.getJSON(ctx, "/v1/sessions", &out); err != nil {
		return nil
	}
	return out.Sessions
}

func (c *Client) Backends() []string {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out struct {
		Backends []string `json:"backends"`
	}
	if err := c.getJSON(ctx, "/v1/backends", &out); err != nil {
		return nil
	}
	return out.Backends
}

func (c *Client) Models(ctx context.Context, backendName string) ([]backend.Model, error) {
	var out struct {
		Models []backend.Model `json:"models"`
	}
	err := c.getJSON(ctx, "/v1/models?backend="+neturl.QueryEscape(backendName), &out)
	return out.Models, err
}
