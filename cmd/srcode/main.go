// srcode is the entrypoint binary. It dispatches subcommands.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nexustar/usher/internal/acp"
	"github.com/nexustar/usher/internal/agent/usheragent"
	"github.com/nexustar/usher/internal/agy"
	"github.com/nexustar/usher/internal/auth"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/cli"
	"github.com/nexustar/usher/internal/discovery"
	"github.com/nexustar/usher/internal/dsh"
	"github.com/nexustar/usher/internal/embed"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/kimi"
	"github.com/nexustar/usher/internal/kiro"
	"github.com/nexustar/usher/internal/mainchat"
	"github.com/nexustar/usher/internal/modelcatalog"
	"github.com/nexustar/usher/internal/opencode"
	piagent "github.com/nexustar/usher/internal/pi"
	"github.com/nexustar/usher/internal/pluginapi"
	"github.com/nexustar/usher/internal/push"
	"github.com/nexustar/usher/internal/quota"
	"github.com/nexustar/usher/internal/router"
	"github.com/nexustar/usher/internal/sender"
	"github.com/nexustar/usher/internal/sessionmeta"
	"github.com/nexustar/usher/internal/telegram"
	"github.com/nexustar/usher/internal/terminal"
	"github.com/nexustar/usher/internal/transcript"
	"github.com/nexustar/usher/internal/web"
)

var Version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "serve":
		if err := serve(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode serve:", err)
			os.Exit(1)
		}
	case "hook":
		if err := runHook(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode hook:", err)
			os.Exit(1)
		}
	case "setup":
		if err := runSetup(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode setup:", err)
			os.Exit(1)
		}
	case "set-password":
		if err := runSetPassword(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode set-password:", err)
			os.Exit(1)
		}
	case "totp":
		if err := runTotp(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode totp:", err)
			os.Exit(1)
		}
	case "mcp-stdio":
		if err := runMCPStdio(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode mcp-stdio:", err)
			os.Exit(1)
		}
	case "send":
		if err := runSendCommand(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode send:", err)
			os.Exit(1)
		}
	case "interrupt":
		if err := runInterruptCommand(args); err != nil {
			fmt.Fprintln(os.Stderr, "srcode interrupt:", err)
			os.Exit(1)
		}
	case "version", "-v", "--version":
		fmt.Println(Version)
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintln(os.Stderr, "unknown command:", cmd)
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: srcode <command> [flags]")
	fmt.Fprintln(os.Stderr, "")
	fmt.Fprintln(os.Stderr, "commands:")
	fmt.Fprintln(os.Stderr, "  serve              start the web server")
	fmt.Fprintln(os.Stderr, "  setup --remove     remove hooks installed by older usher releases")
	fmt.Fprintln(os.Stderr, "  set-password       set/change the web UI password (required for non-loopback bind)")
	fmt.Fprintln(os.Stderr, "  totp [--remove]    show the TOTP enrollment URI (or disable two-factor auth)")
	fmt.Fprintln(os.Stderr, "  hook <event-name>  invoked by Claude Code; not for direct use")
	fmt.Fprintln(os.Stderr, "  send <id> <text>   send a message to a session")
	fmt.Fprintln(os.Stderr, "  interrupt <id>     stop the in-flight turn for a session")
	fmt.Fprintln(os.Stderr, "  version            print version")
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:7777", "listen address")
	projectsDir := fs.String("projects-dir", defaultProjectsDir(), "Claude Code projects directory")
	dataDir := fs.String("data-dir", defaultDataDir(), "SR Code data directory (XDG_DATA_HOME/usher)")
	commands := agentFlags(fs)
	codexSessionsDir := fs.String("codex-sessions-dir", defaultCodexSessionsDir(),
		"Codex rollout sessions directory")
	codexArgs := fs.String("codex-args", "",
		"extra flags for spawned codex (space-separated). Empty uses codex's own approval "+
			"policy (SR Code gates whatever codex natively escalates); e.g. \"-c approval_policy=untrusted\" "+
			"to route most commands through SR Code like Claude.")
	piSessionsDir := fs.String("pi-sessions-dir", defaultPiSessionsDir(),
		"pi coding-agent sessions directory")
	piArgs := fs.String("pi-args", "", "extra flags for spawned pi RPC workers (space-separated)")
	openCode2SessionsDir := fs.String("opencode2-sessions-dir", "",
		"SR Code OpenCode 2 shadow transcript directory; empty uses <data-dir>/opencode2-sessions")
	dshPort := fs.Int("dsh-port", 7781, "SR Code port for the embedded dsh UI; 0 disables")
	dshDir := fs.String("dsh-dir", "",
		"working directory for the embedded dsh child (defaults to the working directory of srcode)")
	dshSessionsDir := fs.String("dsh-sessions-dir", defaultDshSessionsDir(),
		"dsh sessions directory ($DSH_HOME/sessions); dsh sessions are listed in the sidebar when it exists")
	// Accept older service files without starting an OpenCode web child.
	fs.Int("opencode-web-port", 0, "deprecated, ignored")
	fs.String("opencode-dir", "", "deprecated, ignored")
	kiroSessionsDir := fs.String("kiro-sessions-dir", defaultKiroSessionsDir(),
		"Kiro v3 sessions directory (~/.kiro/sessions)")
	agySessionsDir := fs.String("agy-sessions-dir", "",
		"SR Code Antigravity shadow transcript directory; empty uses <data-dir>/agy-sessions")
	kimiPort := fs.Int("kimi-port", 7783, "SR Code port for the embedded Kimi Code UI; 0 disables")
	permissionMode := fs.String("permission-mode", "default",
		"--permission-mode passed to claude (default|manual|acceptEdits|bypassPermissions|plan); "+
			"claude 2.1.200 renamed default→manual, both names still accepted")
	tmuxSocket := fs.String("tmux-socket", "usher",
		"tmux socket prefix for session terminals")
	terminalShell := fs.String("terminal-shell", defaultTerminalShell(),
		"shell executable for session terminals")
	maxLiveSessions := fs.Int("max-live-sessions", 8,
		"max concurrent live Claude stream-json processes; least-recently-used sessions are evicted beyond this")
	agentMode := fs.String("agent-mode", "rule",
		"main-chat agent backend: rule | llm")
	llmBaseURL := fs.String("llm-base-url", "https://api.openai.com/v1",
		"OpenAI-compatible chat completions base URL (e.g. https://api.openai.com/v1, http://localhost:11434/v1)")
	llmModel := fs.String("llm-model", "",
		"model identifier when --agent-mode=llm (e.g. gpt-4o-mini, claude-haiku-4-5, qwen2.5:14b)")
	llmAPIKeyEnv := fs.String("llm-api-key-env", "OPENAI_API_KEY",
		"env var holding the API key (use empty value for backends without auth, e.g. local Ollama)")
	llmStrict := fs.Bool("llm-strict", false,
		"append a small-model enforcement block to the system prompt (recommended for haiku / mini / flash / 7B-class models)")
	autoArchiveDays := fs.Int("auto-archive-days", 7,
		"sessions whose jsonl mtime is older than this fall out of the sidebar's default view; 0 disables auto-archive (manual archive still works)")
	uiDir := fs.String("ui-dir", "",
		"serve the web UI from this directory instead of the embedded copy")
	editorURL := fs.String("editor-url", "",
		"URL template for an \"Open in editor\" entry in the session actions menu; {cwd} is replaced "+
			"verbatim with the session's working directory (e.g. \"https://code.example.com/?folder={cwd}\" "+
			"for code-server, \"vscode://file{cwd}\" for local VS Code). Empty hides the entry.")
	disablePush := fs.Bool("disable-push", false,
		"turn off Web Push browser notifications (turn-done + permission prompts). On by default, but "+
			"inert until a browser opts in (which needs the user's notification-permission grant) — nothing "+
			"is sent, and no push service is contacted, until then.")
	disableSRCodeTools := fs.Bool("disable-srcode-tools", false,
		"disable the built-in show_image tool across all agents (including OpenCode workspace registration)")
	tgGroupID := fs.Int64("telegram-group-id", 0,
		"forum supergroup chat id to mirror sessions into; set the bot token in $TELEGRAM_BOT_TOKEN to enable")
	tgAllowedUsers := fs.String("telegram-allowed-user-ids", "",
		"comma-separated Telegram user ids allowed to drive sessions; empty = any member of the group")
	larkCmd := fs.String("lark", "srcode-lark",
		"Lark plugin executable (requires LARK_APP_ID, LARK_APP_SECRET, LARK_OC_ID and LARK_OU_ID); empty disables")
	cli.LegacyAlias(fs, "disable-usher-tools", "disable-srcode-tools")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *autoArchiveDays < 0 {
		return fmt.Errorf("--auto-archive-days must be ≥ 0 (got %d)", *autoArchiveDays)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	lark := configuredLark(*larkCmd, logger)

	if *dataDir == "" {
		return fmt.Errorf("could not resolve data dir; pass --data-dir")
	}
	attachmentsDir, err := filepath.Abs(filepath.Join(*dataDir, "attachments"))
	if err != nil {
		return fmt.Errorf("resolve attachments dir: %w", err)
	}

	authStore, err := auth.Load(*dataDir)
	if err != nil {
		return fmt.Errorf("load auth: %w", err)
	}
	if !authStore.IsConfigured() && !web.AddrIsLoopback(*addr) {
		return fmt.Errorf(
			"refusing to bind non-loopback %q without a password.\n"+
				"  run `srcode set-password` first, or bind to 127.0.0.1 / localhost for local-only access.",
			*addr,
		)
	}

	// For existing native histories, a missing CLI leaves the transcript
	// readable. An explicitly empty command disables the entire integration.
	sources := []discovery.Source{}
	backends := map[string]backend.Backend{}
	quotas := map[string]quota.Provider{}
	h := hook.New(filepath.Join(*dataDir, "auto-approve.json"))
	var oc2Sync *opencode.Runtime
	var agySync *agy.Runtime
	var kimiRuntime *kimi.Runtime

	// Only managed turns receive the tool. Native UIs, history sync and
	// model catalog probes must not start extra MCP processes.
	var servers []acp.MCPServer
	var toolExe string
	if !*disableSRCodeTools {
		if exe, err := os.Executable(); err == nil {
			toolExe = exe
			servers = acp.SRCodeTools(exe, hookSockPath(*dataDir))
		} else {
			logger.Warn("cannot resolve srcode executable; image MCP disabled", "err", err)
		}
	}

	if dir := *projectsDir; commands.claude != "" && isDir(dir) {
		sources = append(sources, discovery.NewClaudeSource(dir))
		b := backend.Backend{Transcript: transcript.Claude{}}
		if cmd := agentPath(commands.claude); cmd != "" {
			b.Runtime = sender.New(cmd, *permissionMode, dir, *tmuxSocket+"-claude", hookSockPath(*dataDir), *maxLiveSessions, !*disableSRCodeTools, h, logger)
			b.Forker = transcript.ClaudeForker{}
			b.Models = &modelcatalog.Claude{Cmd: cmd}
		}
		backends["claude"] = b
		logger.Info("claude backend enabled", "projects_dir", dir, "interactive", b.Runtime != nil)
	}
	if dir := *codexSessionsDir; commands.codex != "" && isDir(dir) {
		sources = append(sources, discovery.NewCodexSource(dir))
		// Codex moves cold rollouts to a sibling archived_sessions tree (same
		// YYYY/MM/DD layout); scan it as a second root of the same source so
		// archived sessions stay listed. Only when it exists — it appears the
		// first time Codex archives something.
		if archived := filepath.Join(filepath.Dir(dir), "archived_sessions"); isDir(archived) {
			sources = append(sources, discovery.NewCodexSource(archived))
			logger.Info("codex archived sessions enabled", "sessions_dir", archived)
		}
		b := backend.Backend{Transcript: transcript.Codex{}}
		if cmd := agentPath(commands.codex); cmd != "" {
			modelsPath := filepath.Join(filepath.Dir(dir), "models_cache.json")
			codexCfgPath := filepath.Join(filepath.Dir(dir), "config.toml")
			b.Runtime = sender.NewCodex(cmd, dir, *tmuxSocket+"-codex", hookSockPath(*dataDir), strings.Fields(*codexArgs), *maxLiveSessions, !*disableSRCodeTools, h, logger)
			b.Forker = transcript.CodexForker{}
			b.Models = &modelcatalog.Codex{Path: modelsPath, ConfigPath: codexCfgPath, Cmd: cmd}
			quotas["codex"] = quota.NewCodex(cmd, codexCfgPath)
		}
		backends["codex"] = b
		logger.Info("codex backend enabled", "sessions_dir", dir, "interactive", b.Runtime != nil)
	}
	if dir := *piSessionsDir; commands.pi != "" && isDir(dir) {
		sources = append(sources, discovery.NewPiSource(dir))
		b := backend.Backend{Transcript: piagent.Transcript{}}
		if cmd := agentPath(commands.pi); cmd != "" {
			extra := strings.Fields(*piArgs)
			if !*disableSRCodeTools {
				if extensionPath, extensionErr := piagent.PrepareUsherExtension(*dataDir); extensionErr != nil {
					logger.Warn("pi extension: write failed; show_image disabled", "err", extensionErr)
				} else {
					extra = append(extra, "--extension", extensionPath)
				}
			}
			piModels := piagent.Models{Path: filepath.Join(*dataDir, "pi-models.json"), Bin: cmd, SessionsDir: dir, Extra: extra}
			piRuntime := piagent.NewRuntime(cmd, dir, extra, *maxLiveSessions, piModels, h, logger)
			b.Runtime, b.Forker, b.Models = piRuntime, piRuntime, piModels
		}
		backends["pi"] = b
		logger.Info("pi backend enabled", "sessions_dir", dir, "interactive", b.Runtime != nil)
	}
	if *openCode2SessionsDir == "" {
		*openCode2SessionsDir = filepath.Join(*dataDir, "opencode2-sessions")
	}
	if cmd := agentPath(commands.openCode2); cmd != "" {
		if err := os.MkdirAll(*openCode2SessionsDir, 0o755); err != nil {
			return fmt.Errorf("create opencode2 sessions dir: %w", err)
		}
		sources = append(sources, discovery.NewOpenCode2Source(*openCode2SessionsDir))
		oc2Runtime := opencode.NewRuntimeV2(cmd, *openCode2SessionsDir, logger)
		// v2 sessions are driven through the background service's HTTP API
		// rather than `opencode2 run`: the headless run CLI auto-dismisses
		// question forms and permission requests, while the API keeps them
		// pending for usher's interaction UI to answer. The run-based runtime
		// stays for the background sync loop's store helpers.
		api := opencode.NewAPIRuntime(cmd, *openCode2SessionsDir, oc2Runtime, h, logger)
		defer api.Shutdown()
		if toolExe != "" {
			api.SetSRCodeTools(toolExe, hookSockPath(*dataDir))
		}
		backends["opencode2"] = backend.Backend{
			Runtime:    api,
			Transcript: transcript.Claude{},
			Models:     &modelcatalog.OpenCode{Cmd: cmd},
		}
		oc2Sync = oc2Runtime
		logger.Info("opencode2 backend enabled", "sessions_dir", *openCode2SessionsDir)
	}

	if cmd, dir := agentPath(commands.kiro), *kiroSessionsDir; cmd != "" && isDir(dir) {
		sources = append(sources, discovery.NewKiroSource(dir))
		kiroRuntime := kiro.NewRuntime(cmd, dir, *maxLiveSessions, h, logger)
		kiroRuntime.MCPServers = servers
		backends["kiro"] = backend.Backend{
			Runtime:    kiroRuntime,
			Transcript: kiro.Transcript{},
			Models:     kiroRuntime.Models(),
		}
		quotas["kiro"] = quota.NewKiro(cmd, dir)
		logger.Info("kiro backend enabled", "sessions_dir", dir)
		// Legacy (v1/v2 engine) sessions live in the flat cli/ store. The CLI
		// resumes them headlessly without an engine flag (it negotiates v2
		// from the session), so they share the kiro runtime; only the
		// transcript parser differs.
		if legacyDir := filepath.Join(dir, "cli"); isDir(legacyDir) {
			sources = append(sources, discovery.NewKiroLegacySource(dir))
			backends["kiro-legacy"] = backend.Backend{
				Runtime:    kiroRuntime,
				Transcript: kiro.LegacyTranscript{},
				Models:     kiroRuntime.Models(),
				NoCreate:   true,
			}
			logger.Info("kiro legacy sessions enabled", "sessions_dir", legacyDir)
		}
	}

	if *agySessionsDir == "" {
		*agySessionsDir = filepath.Join(*dataDir, "agy-sessions")
	}
	if cmd := agentPath(commands.agy); cmd != "" {
		if err := os.MkdirAll(*agySessionsDir, 0o755); err != nil {
			return fmt.Errorf("create agy sessions dir: %w", err)
		}
		sources = append(sources, discovery.NewAgySource(*agySessionsDir))
		agyRuntime := agy.NewRuntime(cmd, *agySessionsDir, *maxLiveSessions, h, logger)
		agyRuntime.MCPServers = servers
		agySync = agyRuntime
		backends["agy"] = backend.Backend{
			Runtime:    agyRuntime,
			Transcript: transcript.Claude{},
			Models:     agyRuntime.Models(),
		}
		quotas["agy"] = quota.NewAgy(cmd)
		logger.Info("agy backend enabled", "sessions_dir", *agySessionsDir)
	}

	kimiPath := agentPath(commands.kimi)
	if kimiPath != "" {
		hasWeb, err := probeKimi(context.Background(), kimiPath)
		if err != nil {
			logger.Warn("Kimi Code disabled", "path", kimiPath, "err", err)
			kimiPath = ""
		} else if !hasWeb {
			*kimiPort = 0
		}
	}
	if kimiPath != "" {
		home, err := kimi.Home()
		if err != nil {
			return err
		}
		dir := filepath.Join(home, "sessions")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create Kimi Code sessions dir: %w", err)
		}
		sources = append(sources, discovery.NewKimiSource(dir))
		kimiRuntime = kimi.NewRuntime(kimiPath, h, *maxLiveSessions, logger)
		kimiRuntime.MCPServers = servers
		backends["kimi"] = backend.Backend{
			Runtime:    kimiRuntime,
			Transcript: kimi.Transcript{},
			Models:     &modelcatalog.Kimi{Cmd: kimiPath, ConfigPath: filepath.Join(home, "config.toml")},
		}
		quotas["kimi"] = quota.NewKimi(kimiPath)
		logger.Info("Kimi Code backend enabled", "sessions_dir", dir)
	}

	dshPath := agentPath(commands.dsh)
	if dir := *dshSessionsDir; commands.dsh != "" && isDir(dir) {
		sources = append(sources, discovery.NewDshSource(dir))
		b := backend.Backend{Transcript: dsh.Transcript{}}
		if dshPath != "" {
			runtime := dsh.NewRuntimeWithMaxLive(dshPath, h, *maxLiveSessions, logger)
			runtime.MCPServers = servers
			b.Runtime = runtime
			b.Models = &dsh.ModelCatalog{Cmd: dshPath}
		}
		backends["dsh"] = b
		quotas["dsh"] = quota.NewDeepSeek(*dshDir)
		logger.Info("dsh sessions enabled", "sessions_dir", dir, "interactive", b.Runtime != nil)
	}

	if len(backends) == 0 {
		return fmt.Errorf("no backend found: run a supported agent first or configure its executable and session directory")
	}

	// Pre-warm every backend's model catalog in the background so the first
	// picker request can reuse the backend's cached snapshot.
	go func() {
		for name, b := range backends {
			if b.Models == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			if _, err := b.Models.Models(ctx); err != nil {
				logger.Warn("model catalog pre-warm failed", "backend", name, "err", err)
			}
			cancel()
		}
	}()

	d, err := discovery.NewMulti(logger, sources...)
	if err != nil {
		return err
	}
	b := broker.New()
	meta := sessionmeta.New(
		filepath.Join(*dataDir, "sessions.json"),
		time.Duration(*autoArchiveDays)*24*time.Hour,
	)
	term := terminal.New("tmux", *tmuxSocket+"-terminal", *terminalShell, logger)
	r := router.New(d, backends, preferredBackend(backends), b, h, meta, term)

	mainStore, err := mainchat.NewStore(filepath.Join(*dataDir, "mainchats"))
	if err != nil {
		return fmt.Errorf("init main chat store: %w", err)
	}

	agent, err := buildAgent(r, *agentMode, *llmBaseURL, *llmModel, *llmAPIKeyEnv, *llmStrict, logger)
	if err != nil {
		return err
	}

	// Web push: a second consumer of the broker/hook event seams, delivering
	// turn-done and permission notifications to subscribed browsers. On by
	// default but inert until a browser subscribes — which needs the user's
	// explicit notification-permission grant, and until then nothing is sent and
	// no push service is contacted. --disable-push skips it entirely (no VAPID
	// key, routes 404). A keypair failure disables push but doesn't stop serving.
	var pushMgr *push.Manager
	if !*disablePush {
		pushMgr, err = push.New(push.Config{
			KeyPath:   filepath.Join(*dataDir, "vapid.json"),
			StorePath: filepath.Join(*dataDir, "push-subscriptions.json"),
			Lookup: func(id string) (push.SessionInfo, bool) {
				sess, ok := r.GetSession(id)
				return push.SessionInfo{Title: sess.Title, Cwd: sess.Cwd}, ok
			},
			Events:  b,
			Pending: h,
			Logger:  logger,
		})
		if err != nil {
			logger.Warn("web push disabled", "err", err)
			pushMgr = nil
		}
	}
	logger.Info("web push", "enabled", pushMgr != nil)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Start discovery (and its initial scan) before the embedded children so
	// dsh sessions with a corrupt header are quarantined before dsh itself
	// boots — dsh aborts startup when one exists.
	if err := d.Start(ctx); err != nil {
		return err
	}

	// Embedded agent UIs (dsh/kimi): optional children spawned on
	// free loopback ports, each surfaced on its own auth-guarded listener.
	// Their lifetimes are bound to ctx (CommandContext kills them on
	// shutdown); a missing binary or failed start just skips that embed.
	var embedMounts []web.EmbedMount
	specs, mounts := embedSpecs(dshPath, *dshPort, *dshDir, kimiPath, *kimiPort)
	for i, spec := range specs {
		proc, err := embed.Start(ctx, spec, logger)
		if err != nil {
			logger.Warn("embed disabled", "name", spec.Name, "err", err)
			continue
		}
		mounts[i].Process = proc
		if spec.Name == "kimi" && kimiRuntime != nil {
			kimiRuntime.Web = proc
		}
		embedMounts = append(embedMounts, mounts[i])
		logger.Info("embed started", "name", spec.Name, "listen_port", mounts[i].ListenPort)
	}

	if oc2Sync != nil {
		oc2Sync.LoadTombstones()
		go opencode.SyncLoop(ctx, oc2Sync, logger)
	}
	if agySync != nil {
		agySync.LoadTombstones()
		go agy.SyncLoop(ctx, agySync, logger)
	}

	if pushMgr != nil {
		go pushMgr.Run(ctx)
	}

	logger.Info("agent backend",
		"mode", *agentMode,
		"model", *llmModel,
		"base_url", *llmBaseURL,
		"strict", *llmStrict,
	)
	logger.Info("auth",
		"configured", authStore.IsConfigured(),
		"loopback_bind", web.AddrIsLoopback(*addr),
	)

	if err := startTelegramHub(ctx, r, *tgGroupID, *tgAllowedUsers, *dataDir, logger); err != nil {
		return err
	}

	// Plugin API: out-of-process IM frontends (e.g. srcode-lark) consume the
	// same Router seam the Telegram hub uses, over a 0600 Unix socket. Always
	// on — it is inert until a plugin connects.
	stopPlugins := startPlugins(ctx, pluginapi.NewServer(r, attachmentsDir, logger), *dataDir, lark, logger)
	defer stopPlugins()

	themePath := filepath.Join(*dataDir, "theme.css")
	srv := web.NewServer(*addr, hookSockPath(*dataDir), attachmentsDir, authStore, r, mainStore, agent, pushMgr, *editorURL, *uiDir, themePath, logger)
	srv.Embeds = embedMounts
	srv.Quotas = quotas

	// Foreign-turn watcher: turns usher didn't start (background workflow
	// continuations, pane-typed prompts) get relayed to the chats that
	// routed to their session.
	r.SetForeignTurnHandler(srv.RelayForeignTurn)
	go r.RunForeignWatch(ctx, 0)

	return srv.Run(ctx)
}

// telegramTokenEnv is the env var holding the bot token; setting it enables the
// Telegram integration (the token is a secret, so it's never a flag).
const telegramTokenEnv = "TELEGRAM_BOT_TOKEN"

// startTelegramHub launches the Telegram forum mirror in a background goroutine
// when $TELEGRAM_BOT_TOKEN is set. No token disables it silently; a token
// without --telegram-group-id is a misconfiguration and errors out.
func startTelegramHub(ctx context.Context, r *router.Router, groupID int64, allowedUsers, dataDir string, logger *slog.Logger) error {
	token := os.Getenv(telegramTokenEnv)
	if token == "" {
		return nil // integration disabled
	}
	if groupID == 0 {
		return fmt.Errorf("--telegram-group-id is required when %s is set", telegramTokenEnv)
	}
	allowed, err := parseUserIDs(allowedUsers)
	if err != nil {
		return fmt.Errorf("--telegram-allowed-user-ids: %w", err)
	}
	hub, err := telegram.NewHub(
		telegram.NewClient(token, ""),
		r,
		telegram.Config{
			GroupID:        groupID,
			StatePath:      filepath.Join(dataDir, "telegram-topics.json"),
			AllowedUserIDs: allowed,
		},
		logger,
	)
	if err != nil {
		return fmt.Errorf("init telegram hub: %w", err)
	}
	go func() {
		if err := hub.Run(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("telegram hub stopped", "err", err)
		}
	}()
	return nil
}

// parseUserIDs parses a comma-separated list of Telegram user ids. Empty
// entries are skipped; an empty string yields a nil slice (no whitelist).
func parseUserIDs(s string) ([]int64, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var ids []int64
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid user id %q", part)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

var _ telegram.RouterAPI = (*router.Router)(nil)
var _ pluginapi.RouterAPI = (*router.Router)(nil)

// embedSpecs maps the serve flags to embedded agent UI specs and their
// usher-side listen ports. A UI is included only when its binary name is
// non-empty AND its port is non-zero. Mounts are returned aligned with
// specs; Process is filled in by serve() once each child starts.
func embedSpecs(dshCmd string, dshPort int, dshDir string, kimiCmd string, kimiPort int) ([]embed.Spec, []web.EmbedMount) {
	var specs []embed.Spec
	var mounts []web.EmbedMount
	add := func(cmd string, port int, spec embed.Spec) {
		if cmd == "" || port == 0 {
			return
		}
		spec.Cmd = cmd
		specs = append(specs, spec)
		mounts = append(mounts, web.EmbedMount{ListenPort: port})
	}
	// dsh web takes --host/--port (verified: dsh 0.1.5-rc.1 `dsh --profile
	// web --help`). Pin both so it never collides with a user-run dsh on its
	// config-file port (3080). It prints "dsh web: http://…/?token=…" — the
	// URLPattern captures the token query for the iframe src.
	add(dshCmd, dshPort, embed.Spec{
		Name: "dsh", Title: "DeepSeek Harness",
		Args:       []string{"--profile", "web", "--no-open", "--host", "127.0.0.1", "--port", "{port}"},
		HealthPath: "/", URLPattern: `(http://\S+)`,
		Dir:     dshDir,
		RootAPI: true,
	})
	// Flags per Moonshot kimi-code 2.x (`kimi web --json --port N`, loopback
	// by default). --json implies --no-open and emits one ready JSON line with
	// origin/token, which embed.Start turns into the iframe's #token= suffix
	// (older 2.x human banners are still covered by the fragment capture).
	add(kimiCmd, kimiPort, embed.Spec{
		Name: "kimi", Title: "Kimi Code",
		Args:       []string{"web", "--json", "--port", "{port}"},
		HealthPath: "/", JSONReady: true,
	})
	return specs, mounts
}

// hookSockPath returns the Unix socket path for the hook listener.
func hookSockPath(dataDir string) string {
	return filepath.Join(dataDir, "hook.sock")
}

func buildAgent(r *router.Router, mode, baseURL, model, apiKeyEnv string, strict bool, logger *slog.Logger) (usheragent.Agent, error) {
	switch mode {
	case "", "rule":
		return usheragent.NewRule(r), nil
	case "llm":
		if model == "" {
			return nil, fmt.Errorf("--agent-mode=llm requires --llm-model (e.g. --llm-model gpt-4o-mini)")
		}
		var apiKey string
		if apiKeyEnv != "" {
			apiKey = os.Getenv(apiKeyEnv)
		}
		client := usheragent.NewChatClient(baseURL, apiKey)
		return usheragent.NewLLM(r, usheragent.LLMConfig{Client: client, Model: model, Strict: strict, Logger: logger})
	default:
		return nil, fmt.Errorf("unknown --agent-mode: %q (want rule | llm)", mode)
	}
}

func defaultProjectsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

func defaultCodexSessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex", "sessions")
}

func defaultPiSessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); dir != "" {
		return dir
	}
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return filepath.Join(dir, "sessions")
	}
	return filepath.Join(home, ".pi", "agent", "sessions")
}

// defaultKiroSessionsDir resolves kiro-cli v3's on-disk session tree
// (~/.kiro/sessions).
func defaultKiroSessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".kiro", "sessions")
}

// defaultDshSessionsDir resolves dsh's on-disk session tree:
// ${DSH_HOME:-~/.dsh}/sessions.
func defaultDshSessionsDir() string {
	if dir := os.Getenv("DSH_HOME"); dir != "" {
		return filepath.Join(dir, "sessions")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".dsh", "sessions")
}

func defaultPiCmd() string {
	if agentPath("pi") != "" {
		return "pi"
	}
	home, err := os.UserHomeDir()
	if err == nil {
		// pi's official installer keeps a matching Node runtime beside the CLI.
		// Fall back to it so services that do not source ~/.bashrc still
		// work, and runtime.go can prepend that bin directory to PATH.
		installed := filepath.Join(home, ".local", "share", "pi-node", "current", "bin", "pi")
		if agentPath(installed) != "" {
			return installed
		}
	}
	return "pi"
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func defaultDataDir() string { return pluginapi.DefaultDataDir() }

func defaultTerminalShell() string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	return "bash"
}
