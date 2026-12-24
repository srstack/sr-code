// Package web serves the usher HTTP API and embedded static UI.
//
// Two listeners run side by side:
//
//   - the **web** listener (TCP at s.addr) serves the SPA, JSON API, SSE
//     stream, and /login. Every non-exempt request is gated by auth
//     middleware when a password is configured.
//   - the **hook** listener (Unix socket at s.hookSockPath, mode 0600)
//     serves only /hook/{event}. Hook traffic from the local `usher hook`
//     subprocess never touches the public TCP port, so it doesn't need
//     auth and a leaky-netns container can't reach it (fs-isolated).
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nexustar/usher/internal/agent/usheragent"
	"github.com/nexustar/usher/internal/attachment"
	"github.com/nexustar/usher/internal/auth"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	embedpkg "github.com/nexustar/usher/internal/embed"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/jsonl"
	"github.com/nexustar/usher/internal/mainchat"
	"github.com/nexustar/usher/internal/pathutil"
	"github.com/nexustar/usher/internal/pluginapi"
	"github.com/nexustar/usher/internal/push"
	"github.com/nexustar/usher/internal/quota"
	"github.com/nexustar/usher/internal/router"
	"github.com/nexustar/usher/internal/terminal"
)

//go:embed static
var staticFS embed.FS

//go:embed login.tmpl.html
var loginTemplateRaw string

//go:embed totp.tmpl.html
var totpTemplateRaw string

var loginTmpl = template.Must(template.New("login").Parse(loginTemplateRaw))
var totpTmpl = template.Must(template.New("totp").Parse(totpTemplateRaw))

func init() {
	// Go's default MIME table has no .webmanifest entry; without this the
	// FileServer would serve the PWA manifest as application/octet-stream and
	// browsers would reject it.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// Verify Router satisfies AgentAPI at compile time.
var _ usheragent.AgentAPI = (*router.Router)(nil)

type Server struct {
	receipts        receipts
	terminalMu      sync.Mutex
	terminalViewers map[string]map[chan struct{}]struct{}

	addr           string
	hookSockPath   string
	attachmentsDir string
	auth           *auth.Store
	router         *router.Router
	main           *mainchat.Store
	agent          usheragent.Agent
	push           *push.Manager
	logger         *slog.Logger
	// editorURL is the --editor-url template for the "Open in editor" entry
	// in the session actions menu; "" hides the entry.
	editorURL string
	uiDir     string
	themePath string

	// Embeds are the embedded agent UIs, each served on its own
	// auth-guarded listener (set by main before Run).
	Embeds []EmbedMount

	// Quotas are optional account/subscription quota sources keyed by
	// provider name (codex, kiro, kimi). Set by main before Run; providers
	// cache their own short-lived snapshots.
	Quotas map[string]quota.Provider

	// Main-chat delivery. The user message is persisted in the POST handler
	// (202 means durable); the agent turn then runs on the chat's single
	// worker goroutine, fed by a bounded FIFO queue. Everything the chat
	// displays reaches clients through the per-chat SSE stream; chatSubs
	// maps each subscriber channel to its cancel so a slow subscriber is
	// force-closed rather than silently dropped (reconnect + refetch is the
	// only gap-healing path).
	chatMu      sync.Mutex
	chatSubs    map[string]map[chan chatFrame]func()
	chatQueues  map[string]chan mainchat.Message
	chatPending map[string]int // reserved turn-queue slots (see tryReserveTurn)
}

func NewServer(
	addr string,
	hookSockPath string,
	attachmentsDir string,
	authStore *auth.Store,
	r *router.Router,
	main *mainchat.Store,
	agent usheragent.Agent,
	pushMgr *push.Manager,
	editorURL string,
	uiDir string,
	themePath string,
	logger *slog.Logger,
) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		addr:           addr,
		hookSockPath:   hookSockPath,
		attachmentsDir: attachmentsDir,
		auth:           authStore,
		router:         r,
		main:           main,
		agent:          agent,
		push:           pushMgr,
		logger:         logger,
		editorURL:      editorURL,
		uiDir:          uiDir,
		themePath:      themePath,
		chatSubs:       map[string]map[chan chatFrame]func(){},
		chatQueues:     map[string]chan mainchat.Message{},
		chatPending:    map[string]int{},
	}
}

// handleModels feeds the new-session picker from each backend's model catalog.
// Catalogs are fetched in parallel with a bounded wait: a cold agent CLI (or
// a starting opencode2 service) must not freeze the whole picker.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	backends := s.router.Backends()
	// A picker refresh should not re-probe unrelated agents.
	refresh := r.URL.Query().Get("refresh")
	if refresh != "" {
		b, ok := s.router.Backend(refresh)
		provider, supported := b.Models.(interface {
			RefreshModels(context.Context) ([]backend.Model, error)
		})
		if !ok || !supported || b.Runtime == nil || b.NoCreate {
			writeErr(w, http.StatusBadRequest, "model refresh unavailable")
			return
		}
		catalog, err := provider.RefreshModels(r.Context())
		if err != nil || len(catalog) == 0 {
			writeErr(w, http.StatusBadGateway, "model refresh failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"backends": []string{refresh},
			"models":   map[string][]backend.Model{refresh: catalog},
			"defaults": map[string]string{refresh: catalog[0].ID},
		})
		return
	}
	models := make(map[string][]backend.Model, len(backends))
	defaults := make(map[string]string, len(backends))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, name := range backends {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			if catalog, err := s.router.Models(ctx, name); err == nil {
				mu.Lock()
				models[name] = catalog
				mu.Unlock()
			} else if name == "agy" {
				// DefaultModel would retry the same failed CLI probe.
				return
			}
			if b, ok := s.router.Backend(name); ok && b.Models != nil {
				if dm, ok := b.Models.(interface {
					DefaultModel(context.Context) (string, error)
				}); ok {
					if def, err := dm.DefaultModel(ctx); err == nil && def != "" {
						mu.Lock()
						defaults[name] = def
						mu.Unlock()
					}
				}
			}
		}(name)
	}
	wg.Wait()
	// Legacy Kiro can switch models in existing sessions via session/set_model,
	// but does not accept the v3 effort option or support new sessions.
	if b, ok := s.router.Backend("kiro-legacy"); ok && b.Runtime != nil {
		for _, m := range models["kiro"] {
			models["kiro-legacy"] = append(models["kiro-legacy"], backend.Model{ID: m.ID, DisplayName: m.DisplayName})
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Backends []string                   `json:"backends"`
		Models   map[string][]backend.Model `json:"models"`
		Defaults map[string]string          `json:"defaults"`
	}{
		Backends: backends,
		Models:   models,
		Defaults: defaults,
	})
}

// EmbedMount wires one embedded agent UI process to its usher-side public
// listener. ListenPort is bound on the same host exposure as the main
// listener; the auth middleware guards it like the main UI.
type EmbedMount struct {
	Process    *embedpkg.Process
	ListenPort int
}

// handleQuotas reports account quota windows for providers authenticated via
// subscription/login rather than a metered API key. Providers are queried in
// parallel; failures/unavailable accounts are simply omitted from the map.
func (s *Server) handleQuotas(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	snapshots := make(map[string]quota.Snapshot, len(s.Quotas))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, p := range s.Quotas {
		if p == nil {
			continue
		}
		wg.Add(1)
		go func(name string, p quota.Provider) {
			defer wg.Done()
			snap, err := p.Quota(ctx)
			if err != nil {
				s.logger.Debug("quota unavailable", "provider", name, "err", err)
				return
			}
			if len(snap.Windows) == 0 && snap.Extra == nil && snap.Note == "" {
				return
			}
			mu.Lock()
			snapshots[name] = snap
			mu.Unlock()
		}(name, p)
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"quotas": snapshots})
}

// handleBackends is the cheap half of handleModels: just the enabled backend
// names, so the new-session form can render its backend picker immediately
// instead of waiting on every model catalog.
func (s *Server) handleBackends(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string][]string{"backends": s.router.Backends()})
}

// embedDTO is the /api/embeds wire shape. The spec's Cmd/Args are
// deliberately not exposed; Query (dsh's one-time ?token=) is omitted when
// empty.
type embedDTO struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Port  int    `json:"port"`
	Ready bool   `json:"ready"`
	Query string `json:"query,omitempty"`
}

func (s *Server) handleEmbeds(w http.ResponseWriter, _ *http.Request) {
	out := make([]embedDTO, 0, len(s.Embeds))
	for _, m := range s.Embeds {
		spec := m.Process.Spec()
		out = append(out, embedDTO{
			Name:  spec.Name,
			Title: spec.Title,
			Port:  m.ListenPort,
			Ready: m.Process.Ready(),
			Query: m.Process.StartQuery(),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// AddrIsLoopback reports whether the host part of addr binds only on
// loopback interfaces. Empty host (e.g. ":7777") means all interfaces ⇒
// not loopback.
func AddrIsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// embedBindHost mirrors the main listener's exposure for embed listeners:
// a loopback main address keeps them loopback-only; anything else binds all
// interfaces (the auth middleware is still the gate).
func embedBindHost(addr string) string {
	if AddrIsLoopback(addr) {
		return "127.0.0.1"
	}
	return "0.0.0.0"
}

func (s *Server) Run(ctx context.Context) error {
	webMux := http.NewServeMux()

	webMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	webMux.HandleFunc("GET /login", s.handleLogin)
	webMux.HandleFunc("POST /login", s.handleLogin)
	webMux.HandleFunc("GET /logout", s.handleLogout)
	webMux.HandleFunc("POST /logout", s.handleLogout)
	webMux.HandleFunc("GET /totp", s.handleTotp)
	webMux.HandleFunc("POST /totp/enable", s.handleTotp)
	webMux.HandleFunc("POST /totp/confirm", s.handleTotpConfirm)
	webMux.HandleFunc("POST /totp/remove", s.handleTotpRemove)

	webMux.HandleFunc("GET /api/sessions", s.handleListSessions)
	webMux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	webMux.HandleFunc("GET /api/models", s.handleModels)
	webMux.HandleFunc("GET /api/quotas", s.handleQuotas)
	webMux.HandleFunc("GET /api/backends", s.handleBackends)
	webMux.HandleFunc("GET /api/embeds", s.handleEmbeds)

	// Embedded agent UIs are also served same-origin under /embed/<name>/ so
	// they work behind a TLS reverse proxy (the dedicated-port listeners only
	// work when those ports are directly reachable). The bootstrap script is
	// usher-generated, not proxied, so a strict child CSP still allows it.
	for _, m := range s.Embeds {
		prefix := "/embed/" + m.Process.Spec().Name
		webMux.Handle(prefix+"/", m.Process.PathHandler(prefix))
		webMux.HandleFunc("GET "+embedpkg.BootstrapPath(prefix), func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			_, _ = w.Write(embedpkg.BootstrapJS(prefix))
		})
		webMux.HandleFunc("GET "+prefix, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusTemporaryRedirect)
		})
		if m.Process.Spec().RootAPI {
			// A UI whose Workers call /api/... on the page origin (dsh's RPC
			// stream) escapes the path proxy; serve unknown /api paths from
			// that child. usher's own /api routes are more specific patterns
			// and keep winning.
			webMux.Handle("/api/", m.Process.Handler())
		}
	}
	webMux.HandleFunc("GET /api/sessions/{id}", s.handleGetSession)
	webMux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	webMux.HandleFunc("GET /api/sessions/{id}/transcript", s.handleTranscript)
	webMux.HandleFunc("POST /api/sessions/{id}/fork", s.handleFork)
	webMux.HandleFunc("POST /api/sessions/{id}/send", s.handleSend)
	webMux.HandleFunc("POST /api/sessions/{id}/steer", s.handleSteer)
	webMux.HandleFunc("GET /api/sessions/{id}/receipts/{request}", s.handleReceipt)
	webMux.HandleFunc("GET /api/sessions/{id}/export.md", s.handleMarkdown)
	webMux.HandleFunc("POST /api/sessions/{id}/review", s.handleReview)
	webMux.HandleFunc("DELETE /api/sessions/{id}/send", s.handleCancelSend)
	webMux.HandleFunc("POST /api/sessions/{id}/queue/{item}", s.handleChangeQueued)
	webMux.HandleFunc("DELETE /api/sessions/{id}/queue/{item}", s.handleRemoveQueued)
	webMux.HandleFunc("POST /api/sessions/{id}/queue/{item}/resume", s.handleResumeQueue)
	webMux.HandleFunc("POST /api/sessions/{id}/pause", s.handlePauseSession)
	webMux.HandleFunc("GET /api/sessions/{id}/events", s.handleEvents)
	webMux.HandleFunc("POST /api/sessions/{id}/terminal", s.handleOpenTerminal)
	webMux.HandleFunc("DELETE /api/sessions/{id}/terminal", s.handleCloseTerminal)
	webMux.HandleFunc("POST /api/sessions/{id}/terminal/input", s.handleTerminalInput)
	webMux.HandleFunc("POST /api/sessions/{id}/terminal/type", s.handleTerminalType)
	webMux.HandleFunc("GET /api/sessions/{id}/terminal/screen", s.handleTerminalScreen)
	webMux.HandleFunc("GET /api/sessions/{id}/image", s.handleSessionImage)
	webMux.HandleFunc("GET /api/sessions/{id}/files", s.handleSessionFiles)
	webMux.HandleFunc("GET /api/sessions/{id}/file", s.handleSessionFile)
	webMux.HandleFunc("POST /api/sessions/{id}/upload", s.handleUpload)
	webMux.HandleFunc("POST /api/sessions/{id}/terminal/control", s.handleTerminalControl)
	webMux.HandleFunc("POST /api/sessions/{id}/auto-approve", s.handleAutoApprove)
	webMux.HandleFunc("POST /api/sessions/{id}/rename", s.handleRename)
	webMux.HandleFunc("POST /api/sessions/{id}/archive", s.handleArchive)
	webMux.HandleFunc("DELETE /api/sessions/{id}/archive", s.handleUnarchive)
	webMux.HandleFunc("POST /api/sessions/{id}/read", s.handleRead)
	webMux.HandleFunc("POST /api/sessions/{id}/pin", s.handlePin)
	webMux.HandleFunc("DELETE /api/sessions/{id}/pin", s.handleUnpin)

	webMux.HandleFunc("GET /api/mainchats", s.handleListMainChats)
	webMux.HandleFunc("GET /api/mainchats/{id}", s.handleGetMainChat)
	webMux.HandleFunc("GET /api/mainchats/{id}/messages", s.handleListMainChatMessages)
	webMux.HandleFunc("GET /api/mainchats/{id}/events", s.handleMainChatEvents)
	webMux.HandleFunc("POST /api/mainchats/{id}/send", s.handleMainChatSend)
	webMux.HandleFunc("GET /api/mainchats/{id}/image", s.handleChatImage)
	webMux.HandleFunc("POST /api/mainchats/{id}/upload", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := mainchat.ValidateID(id); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.saveUpload(w, r, "chat-"+id)
	})

	webMux.HandleFunc("GET /api/interactions", s.handleListInteractions)
	webMux.HandleFunc("POST /api/interactions/{id}/respond", s.handleRespondInteraction)

	webMux.HandleFunc("GET /api/config", s.handleConfig)
	webMux.HandleFunc("GET /theme.css", s.handleTheme)

	webMux.HandleFunc("GET /api/push/vapid-key", s.handlePushVAPIDKey)
	webMux.HandleFunc("POST /api/push/subscribe", s.handlePushSubscribe)
	webMux.HandleFunc("POST /api/push/unsubscribe", s.handlePushUnsubscribe)

	var staticRoot fs.FS
	if s.uiDir != "" {
		staticRoot = os.DirFS(s.uiDir)
		s.logger.Info("serving UI from disk", "dir", s.uiDir)
	} else {
		var err error
		staticRoot, err = fs.Sub(staticFS, "static")
		if err != nil {
			return err
		}
	}
	webMux.Handle("/", staticHandler(staticRoot))

	hookMux := http.NewServeMux()
	hookMux.HandleFunc("POST /hook/{event}", s.handleHook)

	webSrv := &http.Server{
		Addr:              s.addr,
		Handler:           gzipMiddleware(s.authMiddleware(webMux)),
		ReadHeaderTimeout: 5 * time.Second,
	}
	hookSrv := &http.Server{
		Handler:           hookMux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	webListener, err := net.Listen("tcp", s.addr)
	if err != nil {
		return fmt.Errorf("web listen %s: %w", s.addr, err)
	}

	sockListener, err := pluginapi.ListenUnixSocket(s.hookSockPath)
	if err != nil {
		_ = webListener.Close()
		return fmt.Errorf("hook socket: %w", err)
	}

	// Each embedded agent UI gets its own auth-guarded listener, bound with
	// the same exposure as the main listener.
	embedHost := embedBindHost(s.addr)
	embedSrvs := make([]*http.Server, 0, len(s.Embeds))
	embedListeners := make([]net.Listener, 0, len(s.Embeds))
	for _, m := range s.Embeds {
		mux := http.NewServeMux()
		mux.Handle("/", m.Process.Handler())
		addr := net.JoinHostPort(embedHost, strconv.Itoa(m.ListenPort))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			_ = webListener.Close()
			_ = sockListener.Close()
			_ = os.Remove(s.hookSockPath)
			for _, l := range embedListeners {
				_ = l.Close()
			}
			return fmt.Errorf("embed %s listen %s: %w", m.Process.Spec().Name, addr, err)
		}
		embedSrvs = append(embedSrvs, &http.Server{
			Handler:           gzipMiddleware(s.embedAuthMiddleware(mux)),
			ReadHeaderTimeout: 5 * time.Second,
		})
		embedListeners = append(embedListeners, ln)
	}

	errCh := make(chan error, 2+len(embedSrvs))
	go func() {
		s.logger.Info("SR Code web listening", "addr", s.addr)
		errCh <- webSrv.Serve(webListener)
	}()
	go func() {
		s.logger.Info("SR Code hook listening", "socket", s.hookSockPath)
		errCh <- hookSrv.Serve(sockListener)
	}()
	for i, m := range s.Embeds {
		go func(srv *http.Server, ln net.Listener, name string, port int) {
			s.logger.Info("SR Code embed listening", "name", name, "port", port)
			errCh <- srv.Serve(ln)
		}(embedSrvs[i], embedListeners[i], m.Process.Spec().Name, m.ListenPort)
	}

	shutdown := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = webSrv.Shutdown(shutdownCtx)
		_ = hookSrv.Shutdown(shutdownCtx)
		for _, srv := range embedSrvs {
			_ = srv.Shutdown(shutdownCtx)
		}
		_ = os.Remove(s.hookSockPath)
	}

	select {
	case <-ctx.Done():
		shutdown()
		return nil
	case err := <-errCh:
		shutdown()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Revalidate the bytes being served, including with --ui-dir where an edit
// can happen within the same second. A weak tag also covers gzip responses.
func staticHandler(root fs.FS) http.Handler {
	files := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		} else if strings.HasSuffix(r.URL.Path, "/index.html") {
			files.ServeHTTP(w, r) // preserve the canonical directory redirect
			return
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			files.ServeHTTP(w, r)
			return
		}
		hash := sha256.Sum256(data)
		w.Header().Set("ETag", fmt.Sprintf(`W/"%x"`, hash[:16]))
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}

// handleTheme serves the operator-supplied CSS outside the embedded static
// filesystem. Opening it per request lets edits take effect on page refresh.
func (s *Server) handleTheme(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	f, err := os.Open(s.themePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || s.themePath == "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		s.logger.Error("open theme", "path", s.themePath, "err", err)
		http.Error(w, "theme unavailable", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.logger.Error("stat theme", "path", s.themePath, "err", err)
		http.Error(w, "theme unavailable", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, "theme.css", info.ModTime(), f)
}

// --- auth middleware + handlers -----------------------------------------

// authMiddleware gates every web route on a valid cookie when a password
// is configured. When auth is not configured (loopback-only test mode) it
// is a no-op pass-through. /healthz, /login, and /logout are always
// exempt.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil || !s.auth.IsConfigured() {
			next.ServeHTTP(w, r)
			return
		}
		if isAuthExempt(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if c, err := r.Cookie(auth.CookieName); err == nil && s.auth.VerifyCookie(c.Value) {
			next.ServeHTTP(w, r)
			return
		}
		// API/XHR clients get 401; full-page navigations get a redirect to
		// /login so the user lands on the form instead of seeing JSON.
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		target := "/login"
		if r.URL.Path != "/" && r.URL.Path != "" {
			target = "/login?next=" + safeNextEscape(r.URL.RequestURI())
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	})
}

func isAuthExempt(p string) bool {
	switch p {
	case "/healthz", "/login", "/logout",
		// PWA install assets must be reachable without auth. Browsers fetch
		// the manifest, service worker, and icons to evaluate installability
		// (sometimes before or independent of the page's auth state); a 303
		// to /login here gets followed and cached by the SW as if it were
		// the manifest, permanently breaking install. None of these files
		// contain user data.
		"/manifest.webmanifest", "/sw.js":
		return true
	}
	return strings.HasPrefix(p, "/icons/")
}

// embedAuthMiddleware gates embed listeners on the session cookie ONLY.
// The main listener's path exemptions must not apply here: on an embed port
// every path proxies to the child, so an exempt /login, /sw.js, or /healthz
// would leak child bytes to unauthenticated clients — and the login redirect
// itself would resolve to the child, so a logged-out user would never reach
// usher's login form. Unauthenticated requests redirect to the MAIN UI's
// /login instead: a relative /login redirect is wrong on an embed listener
// (its root IS the child), so the target is absolute — the host the client
// used with the main listener's port.
func (s *Server) embedAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil || !s.auth.IsConfigured() {
			next.ServeHTTP(w, r)
			return
		}
		if c, err := r.Cookie(auth.CookieName); err == nil && s.auth.VerifyCookie(c.Value) {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, s.mainLoginURL(r), http.StatusSeeOther)
	})
}

// mainLoginURL builds the absolute URL of the main listener's login form:
// the request's host with the port replaced by the main listener's (the
// server knows its own addr). Falls back to a relative /login if either
// side has no usable port — wrong on an embed listener, but unreachable in
// practice (both listeners are TCP host:port).
func (s *Server) mainLoginURL(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host // no port present
	}
	_, port, err := net.SplitHostPort(s.addr)
	if err != nil || port == "" || host == "" {
		return "/login"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + net.JoinHostPort(host, port) + "/login"
}

// safeNextEscape URL-encodes a path for use in ?next=. We don't accept
// scheme/authority; callers should already have a relative path.
func safeNextEscape(p string) string {
	// http.Redirect and the browser will handle the rest; just keep the
	// payload safe to embed in a query string.
	r := strings.NewReplacer("&", "%26", "?", "%3F", "#", "%23", " ", "%20")
	return r.Replace(p)
}

// validateNext rejects open redirects: anything other than a same-origin
// absolute path collapses to "/".
func validateNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") {
		return "/"
	}
	if strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || !s.auth.IsConfigured() {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		s.renderLogin(w, r, "", http.StatusOK, r.URL.Query().Get("next"))
		return
	}
	// POST
	ip := auth.ClientIP(r)
	if delay, ok := s.auth.Limiter.Acquire(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(delay.Seconds())+1))
		s.renderLogin(w, r,
			fmt.Sprintf("too many attempts; try again in %ds", int(delay.Seconds())+1),
			http.StatusTooManyRequests,
			r.FormValue("next"))
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, r, "invalid form submission", http.StatusBadRequest, "")
		return
	}
	pw := r.PostForm.Get("password")
	next := r.PostForm.Get("next")
	// TOTP enrolled: the 6-digit code alone is the credential (password stays
	// as a recovery path only when TOTP is off).
	if s.auth.TotpEnabled() {
		if !s.auth.VerifyTotp(r.PostForm.Get("code")) {
			s.auth.Limiter.OnFailure(ip)
			s.logger.Info("login failed (totp)", "ip", ip)
			s.renderLogin(w, r, "invalid 6-digit code", http.StatusUnauthorized, next)
			return
		}
	} else if !s.auth.Verify(pw) {
		s.auth.Limiter.OnFailure(ip)
		s.logger.Info("login failed", "ip", ip)
		s.renderLogin(w, r, "invalid password", http.StatusUnauthorized, next)
		return
	}
	s.auth.Limiter.OnSuccess(ip)
	cookieVal, err := s.auth.IssueCookie()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, s.auth.NewSessionCookie(cookieVal))
	http.Redirect(w, r, validateNext(next), http.StatusSeeOther)
}

func (s *Server) renderLogin(w http.ResponseWriter, r *http.Request, errMsg string, status int, next string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = loginTmpl.Execute(w, struct {
		Error string
		Next  string
		TOTP  bool
	}{
		Error: errMsg,
		Next:  validateNext(next),
		TOTP:  s.auth != nil && s.auth.TotpEnabled(),
	})
}

// handleTotp renders the two-factor page: current status (GET never
// changes state), or the enrollment QR after POST /totp/enable.
func (s *Server) handleTotp(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.NotFound(w, r)
		return
	}
	host := r.Host
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	view := struct {
		Enabled   bool
		Enrolling bool
		Secret    string
		URI       string
		Error     string
	}{Enabled: s.auth.TotpEnabled()}

	if r.Method == http.MethodPost && r.URL.Path == "/totp/enable" {
		secret, uri, err := s.auth.TotpBegin("SR Code", "admin@"+host)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		view.Enrolling = true
		view.Secret = secret
		view.URI = strconv.Quote(uri)
	} else if view.Enabled {
		secret, uri, err := s.auth.TotpEnrollURI("SR Code", "admin@"+host)
		if err == nil {
			view.Secret = secret
			view.URI = strconv.Quote(uri)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = totpTmpl.Execute(w, view)
}

// handleTotpConfirm activates enrollment: the user proves their app works by
// entering its current code before TOTP can ever lock anyone out.
func (s *Server) handleTotpConfirm(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid form")
		return
	}
	if err := s.auth.TotpConfirm(r.PostForm.Get("code")); err != nil {
		host := r.Host
		if i := strings.IndexByte(host, ':'); i >= 0 {
			host = host[:i]
		}
		secret, uri, _ := s.auth.TotpBegin("SR Code", "admin@"+host) // restart enrollment display
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = totpTmpl.Execute(w, struct {
			Enabled   bool
			Enrolling bool
			Secret    string
			URI       string
			Error     string
		}{Enabled: false, Enrolling: true, Secret: secret, URI: strconv.Quote(uri), Error: err.Error()})
		return
	}
	http.Redirect(w, r, "/totp", http.StatusSeeOther)
}

// handleTotpRemove disables TOTP. Removing the second factor rotates the
// cookie key, signing every device out (including this one → login page).
func (s *Server) handleTotpRemove(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		http.NotFound(w, r)
		return
	}
	if err := s.auth.TotpRemove(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		http.SetCookie(w, s.auth.ClearCookie())
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// --- sessions ------------------------------------------------------------

// sessionDTO wraps core.Session with web-only fields (auto-approve flag
// and archive visibility). We don't put these on core.Session because
// the state is process-local and shouldn't leak into the discovery model.
type sessionDTO struct {
	core.Session
	// Only populated on the individual session route, never on the sidebar.
	SendState         *router.SendState `json:"send_state,omitempty"`
	AutoReview        bool              `json:"auto_review,omitempty"`
	AutoApprove       bool              `json:"auto_approve"`
	UnreadAt          string            `json:"unread_at,omitempty"`
	Archived          bool              `json:"archived"`
	Pinned            bool              `json:"pinned"`
	ReadOnly          bool              `json:"read_only"`
	TerminalOpen      bool              `json:"terminal_open,omitempty"`
	TerminalAvailable bool              `json:"terminal_available,omitempty"`
}

// handleListSessions returns root sessions by default. The sidebar opts into
// archived roots and read-only subagents for its disclosure controls.
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	includeArchived := r.URL.Query().Get("include_archived") == "1"
	includeSubagents := r.URL.Query().Get("include_subagents") == "1"
	var sessions []core.Session
	if includeSubagents {
		sessions = s.router.ListSessionsWithSubagents()
	} else {
		sessions = s.router.ListSessions()
	}
	out := make([]sessionDTO, 0, len(sessions))
	for _, sess := range sessions {
		if sess.IsSubagent {
			out = append(out, sessionDTO{Session: sess, ReadOnly: s.router.ReadOnly(sess.ID)})
			continue
		}
		archived := s.router.IsArchived(sess.ID)
		if archived && !includeArchived {
			continue
		}
		out = append(out, sessionDTO{
			Session:     sess,
			AutoReview:  s.router.IsAutoReview(sess.ID),
			AutoApprove: s.router.IsAutoApprove(sess.ID),
			Archived:    archived,
			UnreadAt:    s.router.UnreadAt(sess.ID),
			Pinned:      s.router.IsPinned(sess.ID),
			ReadOnly:    s.router.ReadOnly(sess.ID),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type createSessionRequest struct {
	AutoReview     bool   `json:"auto_review"`
	AutoApprove    bool   `json:"auto_approve"`
	Cwd            string `json:"cwd"`
	InitialMessage string `json:"initial_message"`
	Backend        string `json:"backend"`
	Model          string `json:"model"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	// The first prompt has no session ID yet. Keep its files local to the
	// browser until submit and save them as a single private batch.
	var batch string
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
		if err := r.ParseMultipartForm(maxUploadMemory); err != nil {
			writeErr(w, http.StatusBadRequest, "file too large or invalid multipart")
			return
		}
		defer r.MultipartForm.RemoveAll()
		if err := json.Unmarshal([]byte(r.PostForm.Get("session")), &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid session")
			return
		}
		var err error
		batch, err = s.saveInitialFiles(&req, r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "failed to save attachments")
			return
		}
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	model := req.Model
	if model == "default" {
		model = ""
	}
	id, err := s.router.StartSessionWithPolicy(req.Backend, req.Cwd, req.InitialMessage, model, req.AutoApprove, req.AutoReview)
	if err != nil {
		if batch != "" {
			_ = os.RemoveAll(batch)
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if batch != "" {
		// The prompt already references this directory. Keep those paths stable
		// and bind the batch to its owner now that the runtime has assigned an ID.
		if err := os.WriteFile(filepath.Join(batch, ".session"), []byte(id), 0600); err != nil {
			slog.Warn("record initial attachment owner", "err", err)
		}
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
}

func (s *Server) saveInitialFiles(req *createSessionRequest, r *http.Request) (string, error) {
	if err := os.MkdirAll(s.attachmentsDir, 0700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(s.attachmentsDir, "initial-")
	if err != nil {
		return "", err
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		_ = os.Remove(dir)
		return "", errors.New("missing file")
	}
	for _, header := range files {
		file, err := header.Open()
		if err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		name := header.Filename
		if filepath.Base(name) == ".session" {
			name = "upload.session"
		}
		path, err := attachment.Save(s.attachmentsDir, filepath.Base(dir), name, file, maxUploadSize)
		file.Close()
		if err != nil {
			_ = os.RemoveAll(dir)
			return "", err
		}
		if req.InitialMessage != "" {
			req.InitialMessage += "\n"
		}
		req.InitialMessage += "[file: " + path + "]"
	}
	return dir, nil
}

// handleConfig exposes the few server-side settings the SPA needs to render
// optional UI.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	var assets fs.FS = staticFS
	entry := "static/components/workspace.js"
	style := "static/components/workspace.css"
	if s.uiDir != "" {
		assets = os.DirFS(s.uiDir)
		entry = "components/workspace.js"
		style = "components/workspace.css"
	}
	entryInfo, entryErr := fs.Stat(assets, entry)
	styleInfo, styleErr := fs.Stat(assets, style)
	componentUI := entryErr == nil && styleErr == nil && !entryInfo.IsDir() && !styleInfo.IsDir()
	writeJSON(w, http.StatusOK, map[string]any{
		"editor_url":   s.editorURL,
		"component_ui": componentUI,
	})
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := s.router.GetSession(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	if sess.Runtime.Effort == "" {
		sess.Runtime.Effort = s.router.DefaultEffort(r.Context(), sess.Backend, sess.Runtime.Model)
	}
	// The viewer can reconnect before EventSource opens.
	state := s.router.SendState(id)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, sessionDTO{
		Session:           sess,
		SendState:         &state,
		AutoReview:        s.router.IsAutoReview(sess.ID),
		AutoApprove:       s.router.IsAutoApprove(id),
		Archived:          s.router.IsArchived(id),
		UnreadAt:          s.router.UnreadAt(id),
		Pinned:            s.router.IsPinned(id),
		ReadOnly:          s.router.ReadOnly(id),
		TerminalOpen:      s.router.HasTerminal(id),
		TerminalAvailable: s.router.TerminalAvailable(),
	})
}

// handleDeleteSession permanently deletes a session and its jsonl. Destructive
// and irreversible — distinct from archive (DELETE .../archive), which only
// un-hides. Returns 404 for an unknown id.
func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.router.DeleteSession(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// handlePauseSession tears down the session's live worker without deleting
// anything — the conversation stays on disk and resumes on the next send.
// Non-destructive and distinct from DELETE (which removes the jsonl). Returns
// 404 for an unknown id.
func (s *Server) handlePauseSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.router.PauseSession(id); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"paused": true})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	title := strings.TrimSpace(req.Title)
	s.router.Rename(id, title)
	writeJSON(w, http.StatusOK, map[string]string{"title": title})
}

func (s *Server) handleRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stamp string `json:"unread_at"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil || req.Stamp == "" {
		writeErr(w, http.StatusBadRequest, "unread_at is required")
		return
	}
	s.router.MarkRead(r.PathValue("id"), req.Stamp)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleArchive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	s.router.Archive(id)
	writeJSON(w, http.StatusOK, map[string]bool{"archived": true})
}

func (s *Server) handleUnarchive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	s.router.Unarchive(id)
	writeJSON(w, http.StatusOK, map[string]bool{"archived": false})
}

func (s *Server) handlePin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	s.router.Pin(id)
	writeJSON(w, http.StatusOK, map[string]bool{"pinned": true})
}

func (s *Server) handleUnpin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	s.router.Unpin(id)
	writeJSON(w, http.StatusOK, map[string]bool{"pinned": false})
}

type autoApproveRequest struct {
	Review  bool `json:"auto_review"`
	Enabled bool `json:"enabled"`
}

func (s *Server) handleAutoApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	var req autoApproveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.Review {
		sess, _ := s.router.GetSession(id)
		if sess.Backend != "agy" || req.Enabled {
			writeErr(w, 400, "Native review requires Antigravity without blanket approval")
			return
		}
	}
	s.router.SetApproval(id, req.Enabled, req.Review)
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": req.Enabled, "auto_review": req.Review})
}

type forkRequest struct {
	AfterUUID string `json:"after_uuid"` // fork point: the uuid a transcript turn carries
}

// handleFork branches a session at a past turn into a new session. Responds
// with the new session id.
func (s *Server) handleFork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req forkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.AfterUUID == "" {
		writeErr(w, http.StatusBadRequest, "after_uuid is required")
		return
	}
	newID, err := s.router.ForkSession(id, req.AfterUUID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": newID})
}

type sendRequest struct {
	Item      string `json:"item,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	After     string `json:"after,omitempty"`
	Text      string `json:"text"`
	Model     string `json:"model"`
}

func (s *Server) handleSteer(w http.ResponseWriter, r *http.Request) {
	var req sendRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		writeErr(w, http.StatusBadRequest, "Invalid insert request")
		return
	}
	hasText, hasItem := strings.TrimSpace(req.Text) != "", req.Item != ""
	if hasText == hasItem || req.After == "" || req.Model != "" {
		writeErr(w, 400, "provide text or a queued item and the active turn")
		return
	}
	s.submitOnce(w, r, req, "injected")
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var req sendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.Text == "" {
		writeErr(w, http.StatusBadRequest, "text is required")
		return
	}
	if req.Model == "default" {
		req.Model = ""
	}
	s.submitOnce(w, r, req, "accepted")
}

func (s *Server) handleCancelSend(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var err error
	if r.URL.Query().Has("turn") {
		err = s.router.StopTurn(id, r.URL.Query().Get("turn"))
	} else {
		err = s.router.CancelSend(id)
	}
	if err != nil {
		s.sendFailure(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "cancelled", "state": s.router.SendState(id)})
}

func (s *Server) handleChangeQueued(w http.ResponseWriter, r *http.Request) {
	var body struct{ Action, Text string }
	if json.NewDecoder(r.Body).Decode(&body) != nil || (body.Action != "next" && body.Action != "edit") {
		writeErr(w, 400, "Expected next or edit")
		return
	}
	id := r.PathValue("id")
	if err := s.router.ChangeQueued(id, r.PathValue("item"), body.Action, body.Text); err != nil {
		s.sendFailure(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": s.router.SendState(id)})
}

func (s *Server) handleRemoveQueued(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.router.RemoveQueued(id, r.PathValue("item")); err != nil {
		s.sendFailure(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": s.router.SendState(id)})
}

func (s *Server) handleResumeQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.router.ResumeQueue(id, r.PathValue("item")); err != nil {
		s.sendFailure(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": s.router.SendState(id)})
}

func (s *Server) sendFailure(w http.ResponseWriter, id string, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, router.ErrInterrupt):
		status = http.StatusBadGateway
	case errors.Is(err, router.ErrQueueFull):
		status = http.StatusTooManyRequests
	case errors.Is(err, router.ErrSessionNotFound):
		status = http.StatusNotFound
	case errors.Is(err, router.ErrStopping), errors.Is(err, router.ErrTurnChanged), errors.Is(err, router.ErrQueueChanged):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]any{"error": err.Error(), "state": s.router.SendState(id)})
}

func (s *Server) handleTranscript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	// Snapshot before reading: never acknowledge a completion that arrived
	// after the transcript was read.
	stamp := s.router.UnreadAt(id)
	turns, total, err := s.router.ReadTurns(id, limit)
	if errors.Is(err, router.ErrSessionNotFound) {
		if _, ok := s.router.GetSession(id); ok {
			w.Header().Set("X-Transcript-Total", "0")
			writeJSON(w, http.StatusOK, []jsonl.Turn{})
			return
		}
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if turns == nil {
		turns = []jsonl.Turn{}
	}
	if stamp != "" && len(turns) > 0 && turns[len(turns)-1].Role == "assistant" {
		w.Header().Set("X-Transcript-Unread", stamp)
	}
	// Total turn count before the limit trim, so the client knows whether
	// older turns exist beyond the window (to offer "load earlier").
	w.Header().Set("X-Transcript-Total", strconv.Itoa(total))
	writeJSON(w, http.StatusOK, turns)
}

// imageContentTypes is the /image allowlist (also the forced Content-Type).
// Raster only — SVG is excluded because directly navigating to a same-origin SVG
// would execute its scripts in usher's authenticated origin (an <img> load is
// inert, but the endpoint must be safe under direct navigation too).
var imageContentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// User uploads are addressed by batch and filename, never by an arbitrary
// client-supplied directory. Router chats have their own attachment namespace.
func (s *Server) handleChatImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if mainchat.ValidateID(id) != nil {
		writeErr(w, http.StatusBadRequest, "invalid chat")
		return
	}
	s.serveUploadImage(w, r, "chat-"+id, false)
}

func (s *Server) serveUploadImage(w http.ResponseWriter, r *http.Request, id string, session bool) {
	batch, name := r.URL.Query().Get("batch"), r.URL.Query().Get("name")
	if s.attachmentsDir == "" || !fs.ValidPath(batch) || batch == "." || filepath.Base(batch) != batch ||
		!fs.ValidPath(name) || name == "." || filepath.Base(name) != name {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	dir := filepath.Join(s.attachmentsDir, batch)
	full := filepath.Join(dir, name)
	// Uploads are always regular files, never links into a different batch.
	for _, path := range []string{dir, full} {
		if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink != 0 {
			writeErr(w, http.StatusNotFound, "image not found")
			return
		}
	}
	if batch != id && !(session && strings.HasPrefix(batch, "initial-") && s.ownsInitialFile(id, full)) {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	serveImageFile(w, r, full)
}

func (s *Server) ownsInitialFile(id, path string) bool {
	marker := filepath.Join(filepath.Dir(path), ".session")
	info, err := os.Lstat(marker)
	if err == nil {
		if !info.Mode().IsRegular() {
			return false
		}
		owner, err := os.ReadFile(marker)
		return err == nil && string(owner) == id
	}
	// Batches saved by older builds have no owner marker. Only honor an
	// exact reference from the first user prompt of this session.
	if !os.IsNotExist(err) {
		return false
	}
	turns, _, err := s.router.ReadTurns(id, 0)
	if err == nil {
		for _, turn := range turns {
			if turn.Role == "user" {
				return slices.Contains(strings.Split(turn.Content, "\n"), "[file: "+path+"]")
			}
		}
	}
	return false
}

func (s *Server) handleSessionImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := s.router.GetSession(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	if r.URL.Query().Has("batch") {
		s.serveUploadImage(w, r, id, true)
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		writeErr(w, http.StatusBadRequest, "missing path")
		return
	}
	if _, ok := imageContentTypes[strings.ToLower(filepath.Ext(rel))]; !ok {
		writeErr(w, http.StatusForbidden, "not a supported image type")
		return
	}
	full, ok := pathutil.ResolveImagePath(sess.Cwd, rel,
		filepath.Join(s.attachmentsDir, id), pathutil.CodexGeneratedImagesDir(id))
	if !ok {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	serveImageFile(w, r, full)
}

func serveImageFile(w http.ResponseWriter, r *http.Request, full string) {
	ctype, ok := imageContentTypes[strings.ToLower(filepath.Ext(full))]
	if !ok {
		writeErr(w, http.StatusForbidden, "not a supported image type")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=60")
	http.ServeContent(w, r, filepath.Base(full), info.ModTime(), f)
}

// maxFileEntries caps one directory listing; beyond it the response sets
// truncated and the client sees only the first entries in readdir order.
const maxFileEntries = 2000

type fileEntry struct {
	Name string `json:"name"`
	Type string `json:"type"` // file | directory | other
	Size int64  `json:"size,omitempty"`
}

// handleSessionFiles lists one directory inside a session's working
// directory — names and types only, never file contents. The dir parameter
// is fenced by pathutil.ResolveWithinDir, and symlink entries escaping the
// cwd report "other" rather than their target's type. Auth is the
// surrounding cookie middleware.
func (s *Server) handleSessionFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := s.router.GetSession(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	dir := r.URL.Query().Get("dir")
	full := sess.Cwd
	if dir != "" {
		full, ok = pathutil.ResolveWithinDir(sess.Cwd, dir)
		if !ok {
			writeErr(w, http.StatusBadRequest, "outside workspace")
			return
		}
	}
	f, err := os.Open(full)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "not a directory")
		return
	}
	dirs, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "not a directory")
		return
	}
	truncated := len(dirs) > maxFileEntries
	if truncated {
		dirs = dirs[:maxFileEntries]
	}
	entries := make([]fileEntry, 0, len(dirs))
	for _, d := range dirs {
		entry := fileEntry{Name: d.Name(), Type: "other"}
		target := filepath.Join(full, d.Name())
		if d.Type()&os.ModeSymlink != 0 {
			// The fence applies to link targets too: a symlink escaping
			// the cwd (or dangling) reports "other".
			real, ok := pathutil.ResolveWithinDir(sess.Cwd, target)
			if !ok {
				entries = append(entries, entry)
				continue
			}
			target = real
		}
		info, err := os.Stat(target)
		if err != nil {
			entries = append(entries, entry)
			continue
		}
		switch {
		case info.IsDir():
			entry.Type = "directory"
		case info.Mode().IsRegular():
			entry.Type = "file"
			entry.Size = info.Size()
		}
		entries = append(entries, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":      dir,
		"entries":   entries,
		"truncated": truncated,
	})
}

const (
	maxFilePreviewBytes = 2 << 20 // 2 MiB read cap
	maxFilePreviewLines = 5000
	filePreviewSniffLen = 8192 // binary sniff window (NUL byte check)
)

// handleSessionFile returns a capped, read-only preview of one regular file
// inside the session's working directory. Fenced by
// pathutil.ResolveWithinDir like the listing endpoint. Binary files (NUL in
// the sniff window) are rejected — images have their own endpoint. Content
// is capped at maxFilePreviewBytes and maxFilePreviewLines; either cap sets
// truncated. size always reports the full file size.
func (s *Server) handleSessionFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := s.router.GetSession(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	rel := r.URL.Query().Get("path")
	view := r.URL.Query().Get("view")
	if view != "" && view != "diff" {
		writeErr(w, http.StatusBadRequest, "unknown file view")
		return
	}
	full, ok := pathutil.ResolveWithinDir(sess.Cwd, rel)
	if !ok {
		// ResolveWithinDir fails on escape AND on a missing target
		// (EvalSymlinks). Report 404 only when the path is lexically
		// inside the cwd and no entry exists there (Lstat, so a symlink
		// escaping the fence still 400s).
		p := rel
		if !filepath.IsAbs(p) {
			p = filepath.Join(sess.Cwd, p)
		}
		rp, rerr := filepath.Rel(sess.Cwd, p)
		if rerr == nil && rp != ".." && !strings.HasPrefix(rp, ".."+string(filepath.Separator)) {
			if _, serr := os.Lstat(p); errors.Is(serr, os.ErrNotExist) {
				writeErr(w, http.StatusNotFound, "file not found")
				return
			}
		}
		writeErr(w, http.StatusBadRequest, "outside workspace")
		return
	}
	info, err := os.Stat(full)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	if !info.Mode().IsRegular() {
		writeErr(w, http.StatusBadRequest, "not a regular file")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file not found")
		return
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxFilePreviewBytes+1))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "read failed")
		return
	}
	truncated := false
	if len(buf) > maxFilePreviewBytes {
		buf = buf[:maxFilePreviewBytes]
		truncated = true
	}
	sniff := buf
	if len(sniff) > filePreviewSniffLen {
		sniff = sniff[:filePreviewSniffLen]
	}
	if bytes.IndexByte(sniff, 0) >= 0 {
		writeErr(w, http.StatusUnsupportedMediaType, "binary file")
		return
	}
	var baseline string
	if view == "diff" {
		if truncated {
			writeErr(w, http.StatusRequestEntityTooLarge, "file exceeds the preview size limit")
			return
		}
		var previewErr error
		buf, baseline, truncated, previewErr = diffFilePreview(r.Context(), sess.Cwd, full, buf)
		if previewErr != nil {
			writeErr(w, http.StatusUnprocessableEntity, previewErr.Error())
			return
		}
		if len(buf) > maxFilePreviewBytes {
			buf = buf[:maxFilePreviewBytes]
			truncated = true
		}
	}
	content := strings.ToValidUTF8(string(buf), "�")
	if i := afterLine(content, maxFilePreviewLines); i >= 0 && i < len(content) {
		content = content[:i]
		truncated = true
	}
	response := map[string]any{
		"path":      rel,
		"size":      info.Size(),
		"truncated": truncated,
		"content":   content,
	}
	if view == "diff" {
		response["baseline"] = baseline
	}
	writeJSON(w, http.StatusOK, response)
}

// afterLine returns the byte offset just past the nth newline in s, or -1
// if s holds fewer than n complete lines.
func afterLine(s string, n int) int {
	off := -1
	for range n {
		i := strings.IndexByte(s[off+1:], '\n')
		if i < 0 {
			return -1
		}
		off += i + 1
	}
	return off + 1
}

const (
	maxUploadSize   = 100 << 20 // 100 MB total request limit
	maxUploadMemory = 8 << 20   // spill larger multipart file data to disk
)

// handleUpload accepts a multipart file upload and stores it in the session's
// managed attachment directory. Returns the absolute path so the user can
// reference it in a prompt for the session agent to read.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, ok := s.router.GetSession(id)
	if !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}

	s.saveUpload(w, r, id)
}

func (s *Server) saveUpload(w http.ResponseWriter, r *http.Request, id string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(maxUploadMemory); err != nil {
		writeErr(w, http.StatusBadRequest, "file too large or invalid multipart")
		return
	}
	defer r.MultipartForm.RemoveAll()

	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "missing file field")
		return
	}
	defer file.Close()

	dst, err := attachment.Save(s.attachmentsDir, id, header.Filename, file, maxUploadSize)
	if errors.Is(err, attachment.ErrInvalidName) {
		writeErr(w, http.StatusBadRequest, "invalid filename")
		return
	}
	if errors.Is(err, attachment.ErrTooLarge) {
		writeErr(w, http.StatusBadRequest, "file too large")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed to write file")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"path": dst})
}

// sseForward is the event vocabulary the web client consumes. Raw jsonl
// lines ("user", "assistant", "system", bookkeeping types) are deliberately
// NOT forwarded: the client renders live turns from the derived "part" /
// "turn.user" events (server-side grouped, see router.publishStream), and
// the raw lines — thinking blocks, usage stats, file-history snapshots —
// would only burn mobile bandwidth.
var sseForward = map[string]bool{
	backend.EventProcessStarted: true,
	backend.EventProcessExit:    true,
	backend.EventError:          true,
	backend.EventPart:           true,
	backend.EventPartDelta:      true,
	backend.EventTurnStatus:     true,
	backend.EventTurnUser:       true,
	backend.EventRuntime:        true,
}

// sseStart asserts streaming support and writes the SSE preamble (headers +
// 200 + first flush). Returns false after answering 500 itself. The single
// home for proxy-facing details like X-Accel-Buffering — fix once, fix every
// stream.
func sseStart(w http.ResponseWriter) (http.Flusher, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	return flusher, true
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	// Register before flushing the 200 response: once EventSource observes the
	// connection as open, every later broker event must have a subscriber.
	ch, cancel, state := s.router.SubscribeWithState(id)
	defer cancel()

	flusher, ok := sseStart(w)
	if !ok {
		return
	}

	// Snapshot-on-connect: the broker has no replay, so a turn whose start (or
	// end) happened before this subscribe is invisible to the client. Emit the
	// current turn state on every connect so a refresh/reconnect can reconcile
	// either way: turn.active stands the bubble back up; turn.idle lets a client
	// that still thinks it's mid-turn (its subprocess.exit was dropped on a
	// dropped connection) finalize. The client handles both idempotently.
	turnEvent := "turn.idle"
	if state.Active != "" {
		turnEvent = "turn.active"
	}
	writeState := func(event string) error {
		b, _ := json.Marshal(state)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		flusher.Flush()
		return err
	}
	if writeState(turnEvent) != nil {
		return
	}
	refreshState := func() error {
		next := s.router.SendState(id)
		if state.CanSteer == next.CanSteer && state.ActivePrompt == next.ActivePrompt &&
			(state.Revision == next.Revision || (state.Active == next.Active && state.Stopping == next.Stopping &&
				state.Paused == next.Paused && slices.Equal(state.Queue, next.Queue))) {
			return nil
		}
		state = next
		return writeState(router.EventSendState)
	}

	// Deliver the same activity as the polling API. Coalesce timestamp-only
	// changes during token streams, and repair missed updates on heartbeat.
	var last router.Activity
	activity := func() error {
		turn, next := s.router.Activity(id)
		if turn == "" || turn != state.Active || next.Phase == "" {
			return nil
		}
		prev := last
		prev.Updated = next.Updated
		if prev == next && next.Updated-last.Updated < 5000 {
			return nil
		}
		last = next
		b, _ := json.Marshal(map[string]any{"active": turn, "activity": next})
		_, err := fmt.Fprintf(w, "event: turn.activity\ndata: %s\n\n", b)
		return err
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			// Repair a missed transition if the bounded broker overflowed.
			if refreshState() != nil || activity() != nil {
				return
			}
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Type == router.EventSendState {
				if refreshState() != nil || activity() != nil {
					return
				}
				continue
			}
			if (ev.Type == backend.EventProcessStarted || (ev.Type == backend.EventTurnStatus && !state.CanSteer)) && refreshState() != nil {
				return
			}
			if !sseForward[ev.Type] {
				continue
			}
			payload := ev.Raw
			if len(payload) == 0 {
				payload = []byte("{}")
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, payload); err != nil || activity() != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// --- session terminal ----------------------------------------------------

const (
	terminalPollInterval = 500 * time.Millisecond
	terminalHeartbeat    = 15 * time.Second
)

// terminalControls is the fixed set of keys accepted by the HTTP API.
var terminalControls = map[string]string{
	"up":        "Up",
	"down":      "Down",
	"left":      "Left",
	"right":     "Right",
	"enter":     "Enter",
	"escape":    "Escape",
	"tab":       "Tab",
	"backspace": "BSpace",
	"delete":    "DC",
	"home":      "Home",
	"end":       "End",
	"pageup":    "PPage",
	"pagedown":  "NPage",
}

// Ctrl-letter combos complete the keystroke set (ctrl-c/z/d/x/o/w/k/u were
// the original allow-list; the rest join for direct typing).
func init() {
	for c := 'a'; c <= 'z'; c++ {
		terminalControls["ctrl-"+string(c)] = "C-" + string(c)
	}
}

func terminalErrStatus(err error) int {
	switch {
	case errors.Is(err, router.ErrSessionNotFound):
		return http.StatusNotFound
	case errors.Is(err, terminal.ErrUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusConflict
	}
}

type terminalOpenRequest struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func (s *Server) handleOpenTerminal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req terminalOpenRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
			return
		}
	}
	if req.Cols == 0 {
		req.Cols = 80
	}
	if req.Rows == 0 {
		req.Rows = 24
	}
	req.Cols = clampInt(req.Cols, 24, 240)
	req.Rows = clampInt(req.Rows, 4, 200)
	if err := s.router.OpenTerminal(id, req.Cols, req.Rows); err != nil {
		writeErr(w, terminalErrStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"open": true})
}

func (s *Server) handleCloseTerminal(w http.ResponseWriter, r *http.Request) {
	if err := s.router.CloseTerminal(r.PathValue("id")); err != nil {
		writeErr(w, terminalErrStatus(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"open": false})
}

type terminalInputRequest struct {
	Text      string `json:"text"`
	RequestID string `json:"request_id"`
}

func (s *Server) handleTerminalInput(w http.ResponseWriter, r *http.Request) {
	const maxTerminalInput = 64 << 10
	r.Body = http.MaxBytesReader(w, r.Body, maxTerminalInput)
	var req terminalInputRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.Text == "" {
		writeErr(w, http.StatusBadRequest, "terminal input is empty")
		return
	}
	if req.RequestID == "" || len(req.RequestID) > 128 {
		writeErr(w, http.StatusBadRequest, "invalid terminal request_id")
		return
	}
	if strings.IndexByte(req.Text, 0) >= 0 {
		writeErr(w, http.StatusBadRequest, "terminal input contains NUL")
		return
	}
	if err := s.router.SubmitTerminal(r.PathValue("id"), req.RequestID, req.Text); err != nil {
		writeErr(w, terminalErrStatus(err), err.Error())
		return
	}
	s.wakeTerminal(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleTerminalType pastes keystroke text without a trailing Enter — the
// per-key counterpart of handleTerminalInput for direct shell typing.
func (s *Server) handleTerminalType(w http.ResponseWriter, r *http.Request) {
	const maxTerminalInput = 64 << 10
	r.Body = http.MaxBytesReader(w, r.Body, maxTerminalInput)
	var req struct {
		Text  string `json:"text"`
		Paste bool   `json:"paste"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if req.Text == "" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if strings.IndexByte(req.Text, 0) >= 0 {
		writeErr(w, http.StatusBadRequest, "terminal input contains NUL")
		return
	}
	if err := s.router.SendTerminalType(r.PathValue("id"), req.Text, req.Paste); err != nil {
		writeErr(w, terminalErrStatus(err), err.Error())
		return
	}
	s.wakeTerminal(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Wake only the viewers of this pane after input. Keep slow clients off
// the input path, coalescing bursts of keystrokes into a single capture.
func (s *Server) watchTerminal(id string) (<-chan struct{}, func()) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	if s.terminalViewers == nil {
		s.terminalViewers = make(map[string]map[chan struct{}]struct{})
	}
	if s.terminalViewers[id] == nil {
		s.terminalViewers[id] = make(map[chan struct{}]struct{})
	}
	ch := make(chan struct{}, 1)
	s.terminalViewers[id][ch] = struct{}{}
	return ch, func() {
		s.terminalMu.Lock()
		defer s.terminalMu.Unlock()
		delete(s.terminalViewers[id], ch)
		if len(s.terminalViewers[id]) == 0 {
			delete(s.terminalViewers, id)
		}
	}
}

func (s *Server) wakeTerminal(id string) {
	s.terminalMu.Lock()
	defer s.terminalMu.Unlock()
	for ch := range s.terminalViewers[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// handleTerminalScreen streams changed tmux snapshots over SSE.
func (s *Server) handleTerminalScreen(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.router.GetSession(id); !ok {
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	if !s.router.TerminalAvailable() {
		writeErr(w, http.StatusServiceUnavailable, "terminal unavailable: tmux is not installed")
		return
	}
	if !s.router.HasTerminal(id) {
		writeErr(w, http.StatusConflict, "terminal is not open")
		return
	}
	flusher, ok := sseStart(w)
	if !ok {
		return
	}

	// Size the pane to the viewer (cols + rows measured/derived client-side) so
	// the screen fills the panel without wrapping. The server clamps to wide
	// defensive bounds so a bad client cannot request an absurd canvas.
	cols := 80
	if v := r.URL.Query().Get("cols"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cols = n
		}
	}
	rows := 24
	if v := r.URL.Query().Get("rows"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			rows = n
		}
	}
	cols = clampInt(cols, 24, 240)
	rows = clampInt(rows, 4, 200)
	_ = s.router.ResizeTerminal(id, cols, rows)

	detailed := r.URL.Query().Get("frame") == "1"
	wake, unwatch := s.watchTerminal(id)
	defer unwatch()
	poll := time.NewTimer(terminalPollInterval)
	defer poll.Stop()
	heartbeat := time.NewTicker(terminalHeartbeat)
	defer heartbeat.Stop()

	var last terminal.Frame
	first := true
	send := func(event string, v any) bool {
		payload, _ := json.Marshal(v)
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
		return err == nil
	}
	emit := func() bool {
		frame, err := s.router.CaptureTerminal(id, detailed)
		if errors.Is(err, terminal.ErrNotOpen) {
			send("closed", struct{}{})
			flusher.Flush()
			return false
		}
		if err != nil || !first && frame == last {
			return true
		}
		if detailed && (first || frame.History != last.History) && !send("history", frame.History) {
			return false
		}
		if (first || frame.Screen != last.Screen) && !send("screen", frame.Screen) {
			return false
		}
		if detailed && (first || frame.Cursor != last.Cursor) && !send("cursor", frame.Cursor) {
			return false
		}
		first, last = false, frame
		flusher.Flush()
		return true
	}

	if !emit() {
		return
	}
	var inputPending bool
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-wake:
			if !inputPending {
				inputPending = true
				poll.Reset(12 * time.Millisecond)
			}
		case <-poll.C:
			if !emit() {
				return
			}
			if inputPending {
				// One follow-up catches programs that redraw after the initial echo.
				poll.Reset(80 * time.Millisecond)
				inputPending = false
			} else {
				poll.Reset(terminalPollInterval)
			}
		}
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

type terminalControlRequest struct {
	Control string `json:"control"`
}

func (s *Server) handleTerminalControl(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req terminalControlRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	tmuxKey, ok := terminalControls[req.Control]
	if !ok {
		writeErr(w, http.StatusBadRequest, "unknown terminal control")
		return
	}
	if err := s.router.SendTerminalControl(id, tmuxKey); err != nil {
		writeErr(w, terminalErrStatus(err), err.Error())
		return
	}
	s.wakeTerminal(id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- hooks ---------------------------------------------------------------

type hookPayload struct {
	SessionID      string          `json:"session_id"`
	ToolUseID      string          `json:"tool_use_id"`
	HookEventName  string          `json:"hook_event_name"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	Cwd            string          `json:"cwd"`
	TranscriptPath string          `json:"transcript_path"`
}

func (s *Server) handleHook(w http.ResponseWriter, r *http.Request) {
	eventName := r.PathValue("event")
	// Upgrade bridge: an old hook binary may POST here after the server has
	// switched to native backend approval protocols. Return no decision so
	// Claude falls through to stdio can_use_tool and Codex to app-server. Keep
	// this endpoint for one rolling-upgrade window; it never creates a pending
	// interaction.
	if eventName == "PermissionRequest" {
		writeJSON(w, http.StatusOK, map[string]any{"continue": true})
		return
	}

	body, _ := io.ReadAll(r.Body)
	var ev hookPayload
	if len(body) > 0 {
		if err := json.Unmarshal(body, &ev); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid hook payload: "+err.Error())
			return
		}
	}
	if ev.HookEventName == "" {
		ev.HookEventName = eventName
	}
	// Managed Claude permissions use the stream-json control protocol. The only
	// command hook still routed over HTTP is AskUserQuestion's PreToolUse.
	if eventName != "PreToolUse" {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}

	resp, err := s.router.HandleHook(r.Context(), hook.Event{
		SessionID:   ev.SessionID,
		ToolUseID:   ev.ToolUseID,
		Event:       eventName,
		ToolName:    ev.ToolName,
		ToolInput:   ev.ToolInput,
		Cwd:         ev.Cwd,
		AllowAlways: false,
	})
	if err != nil {
		s.logger.Warn("hook submit cancelled", "session", ev.SessionID, "err", err)
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}

	decision := resp.Behavior
	if decision == "" {
		decision = "allow"
	}

	hookOut := map[string]any{
		"hookEventName":            eventName,
		"permissionDecision":       decision,
		"permissionDecisionReason": resp.Reason,
	}
	// An AskUserQuestion answer comes back as Answers (question → chosen
	// label). Claude resolves the tool from the hook's updatedInput, so we
	// echo the original tool input with the answers merged in — the tool then
	// completes without ever rendering its pane TUI selector.
	if len(resp.Answers) > 0 {
		hookOut["updatedInput"] = resp.UpdatedInput(ev.ToolInput)
	}
	writeJSON(w, http.StatusOK, map[string]any{"hookSpecificOutput": hookOut})
}

func (s *Server) handleListInteractions(w http.ResponseWriter, r *http.Request) {
	list := s.router.ListPendingInteractions()
	if list == nil {
		list = []hook.Pending{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleRespondInteraction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req hook.Response
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Behavior != "allow" && req.Behavior != "deny" {
		writeErr(w, http.StatusBadRequest, "behavior must be allow|deny")
		return
	}
	if req.Scope != "" && req.Scope != "once" && req.Scope != "session" {
		writeErr(w, http.StatusBadRequest, "scope must be once|session")
		return
	}
	if err := s.router.RespondInteraction(id, req); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- web push ------------------------------------------------------------

// handlePushVAPIDKey returns the applicationServerKey the browser passes to
// pushManager.subscribe(). 404 when push isn't available so the client can hide
// the notifications toggle.
func (s *Server) handlePushVAPIDKey(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		writeErr(w, http.StatusNotFound, "push not available")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"key": s.push.VAPIDPublicKey()})
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		writeErr(w, http.StatusNotFound, "push not available")
		return
	}
	var sub push.Subscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	if err := s.push.Subscribe(sub); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "subscribed"})
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		writeErr(w, http.StatusNotFound, "push not available")
		return
	}
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid body: "+err.Error())
		return
	}
	s.push.Unsubscribe(req.Endpoint)
	writeJSON(w, http.StatusOK, map[string]string{"status": "unsubscribed"})
}
