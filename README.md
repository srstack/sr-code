# usher

*Ultra-Simple Harness for Everything Routing.*

Drive multiple Claude Code, Codex, and pi sessions from any browser — including your
phone over Tailscale.

<p align="center">
  <img src="docs/screenshot.png" alt="usher dashboard" width="830">
</p>

usher is a web dashboard over the sessions on your machine: list them, send a
message and watch the reply stream in (markdown or raw, for easy copying), and
approve or deny tool-permission prompts — without being at the keyboard.

## What you can do

- Kick off a long refactor or test run and step away — from your phone, watch it
  stream, send a follow-up, and approve a permission prompt if one comes up.
- Manage sessions across several projects — and both CLIs, Claude Code and
  Codex, side by side — from one dashboard, instead of hunting through
  `claude --resume` or `codex resume`.
- Route work from one main chat instead of switching tabs — quick slash commands
  by default, or plain language ("run the tests in the auth session and tell me
  what fails") once you enable the optional LLM agent ([Main chat](#main-chat)).
- Open a lightweight tmux shell in a session's working directory.
- Start or resume Kimi Code 2.x and dsh conversations from the workspace
  sidebar. Both use ACP for live turns and keep their native session logs.
  Kimi Code reads `KIMI_CODE_HOME` (normally `~/.kimi-code`). Model and
  thinking choices come from the installed CLI. The optional native Kimi
  and dsh interfaces run on loopback behind the same web login.
- OpenCode 2 sessions use the shared conversation view. The server no
  longer starts an embedded OpenCode web process.

## Install

Install and sign in to at least one supported CLI. For Kimi Code 2.x, run
`usher serve --kimi kimi`. Add `--kimi-port 0` to disable its native web
interface while keeping the shared conversation view and quota display.
The optional terminal requires `tmux`. On Windows, run usher inside
[WSL](https://learn.microsoft.com/en-us/windows/wsl/install).

### One-line install (recommended)

```
curl -fsSL https://raw.githubusercontent.com/nexustar/usher/main/install.sh | bash
```

Installs the binary and starts a user-level service (launchd / systemd). Hooks
for managed Claude sessions are supplied inline. No `sudo` required.

### Build from source

```
git clone https://github.com/srstack/sr-code.git
cd sr-code
make build
./usher serve       # http://127.0.0.1:7777
```

Building the UI from source requires Node.js 24 or newer and the pnpm version
in `frontend/package.json`. The Go binary embeds the built assets. A direct
`go install` uses the plain JS views.

To run as a service, see the example files in
[`docs/`](docs/) ([macOS plist](docs/io.github.nexustar.usher.plist),
[Linux systemd](docs/usher.service)).

To reach usher from another device, see [Remote access](#remote-access).

## Why usher

- **A thin wrapper over the native claude/codex CLIs.** usher drives the official
  Claude Code and Codex CLIs exactly as they ship — not another agent or a layer
  on top, no reimplemented agent loop. The CLIs do the work; usher adds a GUI,
  remote access, and session management over both.
- **The same actions from any device.** List, resume, send, approve a permission,
  start a session — identical on phone and desktop, where it installs as a PWA.
  (The official GUI skips Linux; usher runs anywhere there's a browser.)
- **Local-first, your own tunnel.** Sessions, transcripts, and CLI processes never
  leave your machine. No account, cloud, or relay — reach it from elsewhere via
  [Tailscale](https://tailscale.com/) or a
  [Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/).
- **Tiny and auditable.** A single static Go binary, almost all standard library
  (just `fsnotify` and `golang.org/x/crypto`), with a plain-JS frontend — no npm,
  no build step, no framework.

## Remote access

usher has no relay or cloud component. To use it from another device, run a
tunnel on the same machine and point it at usher's loopback port — usher stays on
`127.0.0.1:7777` and the tunnel reaches it locally.
[Tailscale](https://tailscale.com/) and
[Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/)
both work. Set a usher password too: with a tunnel fronting loopback, usher's
bind gate doesn't trip, so nothing else forces one.

Step-by-step for both tunnels, plus the auth internals and threat model, is in
**[docs/remote-access.md](docs/remote-access.md)**.

## Configuration

`usher serve --help` lists every flag. Each backend turns on only if its session
dir exists, so usher runs with any installed CLI (it needs at least one). The
most common:

| Flag | Default | Purpose |
|---|---|---|
| `--addr` | `127.0.0.1:7777` | Listen address. Non-loopback requires a password. |
| `--data-dir` | `$XDG_DATA_HOME/usher` | usher's state (auth, hook socket, chat history). |
| `--projects-dir` | `~/.claude/projects` | Claude Code session dir; enables the Claude backend when present. |
| `--codex-sessions-dir` | `~/.codex/sessions` | Codex session dir; enables the Codex backend when present. |
| `--pi-sessions-dir` | `~/.pi/agent/sessions` | pi coding-agent session dir; enables the pi backend when present. |
| `--pi` | `pi` | pi executable used for RPC workers. |
| `--pi-args` | empty | Extra flags passed to spawned pi RPC workers. |
| `--dsh` | `dsh` | dsh binary for the embedded DeepSeek Harness UI; empty disables. |
| `--dsh-port` | `7781` | usher-side port for the embedded dsh UI; `0` disables. |
| `--opencode2` | `opencode2` | OpenCode 2 executable for the session backend. Empty disables it. |
| `--kimi` | empty | Kimi Code 2.x CLI for ACP conversations, quota and the optional web interface. |
| `--kimi-port` | `7783` | usher-side port for the embedded Kimi Code UI; `0` disables. |
| `--kiro` | `kiro-cli` | kiro-cli executable (Kiro v3 backend); the backend auto-enables when its session dir exists. |
| `--kiro-sessions-dir` | `~/.kiro/sessions` | Kiro v3 session dir (`<hash>/sess_*/messages.jsonl`); enables the kiro backend when present. |
| `--agy` | `agy` | Antigravity CLI executable (Google Antigravity backend); empty disables. |
| `--agy-sessions-dir` | `<data-dir>/agy-sessions` | usher-owned shadow transcript dir mirrored from agy's native conversations. |
| `--permission-mode` | `default` | Claude only. `default` uses the hook UI; `bypassPermissions` skips prompting. |
| `--tmux-socket` | `usher` | Socket prefix for optional session terminals (`<name>-terminal`). |
| `--terminal-shell` | `$SHELL` or `bash` | Shell executable used by session terminals. |
| `--max-live-sessions` | `8` | Cap on live CLI processes; least-recently-used are evicted and re-spawned on the next send. |
| `--agent-mode` | `rule` | Main-chat agent: `rule` or `llm` (see below). |

## Main chat

The **main chat** link opens a conversation with usher's routing agent.
Sending never blocks the chat: a routed message returns immediately, and when
the target session finishes its turn the reply is posted back into the chat
verbatim — whether that takes seconds or hours. The default **rule agent** is
a few slash commands:

```
/list                          list sessions (shows auto-approve / archived flags)
/focus <prefix>                switch focus without sending or reading
/send <prefix> <text>          send to the matching session (by id prefix or title)
/read <prefix> [n] [offset]    show n turns of a session (default 20), from offset (default: most recent)
/search <query>                find sessions whose transcripts contain query
/search --session <prefix> <query>
                               find matching turns inside one session
/new <cwd> <text>              start a new session in <cwd> with an initial message
/pending                       list pending permission requests
/approve | /deny <id>          resolve a pending request
/archive | /unarchive <prefix> hide / restore a session
/auto-approve <prefix> on|off  toggle auto-approving the session's prompts
```

The optional **LLM agent** (`--agent-mode llm`) takes natural language instead.
It speaks the OpenAI Chat Completions format, so any OpenAI-compatible backend
works (OpenAI, Anthropic's OAI-compatible endpoint, Ollama, DeepSeek, Groq, …):

```
./usher serve --agent-mode llm \
  --llm-base-url https://api.openai.com/v1 \
  --llm-model gpt-4o-mini \
  --llm-api-key-env OPENAI_API_KEY
```

For a keyless local backend point `--llm-base-url` at it (e.g. Ollama's
`http://localhost:11434/v1`) and pass `--llm-api-key-env ""`. The agent can read
transcripts, send, create sessions, and resolve permissions, and tracks which
session you're working with so you can keep talking as if there's just one.

## How it works

```mermaid
flowchart LR
  phone["browser / phone"]
  subgraph host["your machine"]
    usher["usher<br/>web · API · hook listener"]
    drivers["protocol drivers<br/>claude stream-json · codex app-server"]
    files[("~/.claude/projects · ~/.codex/sessions<br/>session logs")]
  end
  phone <-->|"HTTP · SSE"| usher
  usher -->|"send · resume · interrupt"| drivers
  drivers -->|"writes turns"| files
  usher -.->|"watch + tail (read-only)"| files
  drivers -->|"PreToolUse / approval request"| usher
  usher -->|"allow / deny"| drivers
```

- **Discovery** is read-only: usher watches `~/.claude/projects/` and
  `~/.codex/sessions/`, listing every session — including ones you started in a
  terminal or IDE — tagged with the CLI that produced it. It never takes ownership.
- **Sending** uses a long-running `claude -p` stream-json process per active
  Claude session and one shared `codex app-server`. Session logs remain the
  content source; protocols provide lifecycle, interrupts, and approvals. New
  sessions route by the model
  you pick: `claude-*` → Claude Code, `gpt-*` → Codex.
- **Permissions** flow through Claude's streaming `can_use_tool` callback and
  Codex app-server approval requests. Claude keeps a narrow `PreToolUse` hook
  for `AskUserQuestion` answers. A request blocks until you decide in the UI;
  "allow always" uses each backend's native session approval when available,
  and usher's blanket auto-approve works for both backends.
- **Session terminals** provide one tmux shell per conversation, starting in its
  cwd. Hiding the panel leaves the shell running; `exit` or session deletion
  closes it.

## Roadmap

- **Richer main chat** — manage sessions and reach it from IM apps (Telegram,
  Slack); still early today.
- **File viewing** — open images, HTML, and markdown a session produced.
- *Exploring:* scheduled (cron) jobs.

## Non-goals

- **A generic multi-harness platform.** usher wraps exactly two CLIs — Claude
  Code and Codex — each integrated deliberately (discovery, hooks, fork, model
  routing). It is not a plugin host for arbitrary CLIs, and there's no plan for a
  third.
- **Owning your sessions.** Discovery stays read-only and observational; usher
  drives the official CLIs rather than replacing them with its own agent loop.
