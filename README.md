# SR Code

[简体中文](README.zh-CN.md) · [Quick start](#quick-start) · [Supported agents](#supported-agents) · [Remote access](#remote-access)

Run coding agents across several projects from one browser. Start a task on your
desktop, answer a question from your phone, then open the conversation to see
which files changed and what the tests printed.

SR Code runs on the machine where your agent CLIs and workspaces live. Each
agent uses its own login, model catalog and tools.

![SR Code showing an inline edit, the test command and sessions waiting for review or running in other workspaces](docs/screenshot.png)

*Example session with sample data. Expand the activity summary above a reply to inspect the commands and edits in order.*

## Quick start

Install and sign in to at least one [supported agent](#supported-agents). Run it
once in a project so it can create its session directory. Build on Linux or
macOS with Git, Make, Go 1.25+, Node.js 24+ and the
[pinned pnpm version](frontend/package.json). Install `tmux` for the optional terminal.

```sh
git clone https://github.com/srstack/sr-code.git
cd sr-code
make build
./srcode serve
```

The build embeds the web UI in **`./srcode`**. Run `make install` to install
`srcode` into Go's binary directory (usually `~/go/bin`).

Upgrading from `usher`? Update the executable path in your existing service
and keep the same flags, especially `--data-dir`. Stop the old service before
starting a new one on the same port.

1. Open [SR Code](http://127.0.0.1:7777). Choose **New session** or resume a conversation in **Workspaces**.
2. Select a folder on the host, an agent and a model. Choose reasoning effort when available.
3. Check the approval mode before sending. Try asking *Which tests cover this project’s main entry point?*

> **New web sessions start in Auto.** SR Code automatically allows ordinary tool
> requests, including commands and file edits, from the first message. Switch
> to **Ask** to review requests the agent forwards to SR Code. Questions and
> requests that require a choice still wait for you. Existing sessions keep their setting.

## Working with sessions

| Task | Where to go |
| --- | --- |
| Find a conversation | Press **Ctrl+K** or **Cmd+K** to search by title, folder or agent. Pin a session or workspace in the sidebar. The last workspace you pin appears first. |
| Find a message | Open the magnifier in the chat header. Browse prompts or search loaded prompts and replies, including code. Choose a result to jump to it. Choose **Search all** to search the entire recorded conversation without loading earlier messages. |
| Comment on lines | Open a related file in **Turn patch** or **Diff vs HEAD**, select changed lines with **+**, then choose **Add to draft**. Add your comments and send when ready. Only writable sessions offer this action. |
| Check progress | **Running** shows active work. **Needs attention** groups sessions waiting for a decision. Enable notifications in **Settings** to follow work away from the tab. |
| Inspect scheduled runs | Expand **Automations** under the parent session in the sidebar. **Subagents** expands independently. The **Automations** tab in Sessions lists all current runs. Recognized runs stay out of workspace activity, **Running** and **Unread**. Requests for approval still appear in **Needs attention**. |
| Catch up on replies | **Unread** groups sessions that finished while you were away, newest first. Reach the bottom of the conversation or choose **Mark as read** from the session menu (long-press on mobile). Read status syncs across devices. |
| Send more context | Paste a screenshot or attach a file. Queue follow-ups, edit them in place or move one to the front with **Send next**. On supported agents, **Insert** sends a queued message into the current turn. |
| Review a change | Expand the activity summary in **Chat** for tool output and recorded patches. Switch to **Timeline** to follow the sequence of events. Open a related file for a read-only preview or compare it with Git HEAD. |
| Check usage | Open **Quota** for usage, remaining balances and reset times where the provider reports them. Look under **DeepSeek** for your API balance. The model picker lists the models offered by the selected agent. |

### Group scheduled runs

When a script creates a new session, start its first user message with `[automation parent=SESSION_ID] Check builds`. Replace `SESSION_ID` with the parent session ID from the same agent. This convention works with Claude Code, Codex exec, Kimi Code, DeepSeek Harness, OpenCode 2, Antigravity, Kiro (including read-only legacy logs), and Pi. SR Code reads the marker from the transcript. Scheduling stays with the script.

Use `[automation]` for a standalone run. If the parent is missing or archived separately, the run remains accessible in the collapsed **Automations** group. Native child links take precedence. Pi branches stay independent, and Antigravity's mirrored conversations need an explicit marker to link a scheduled run.

For the older GitHub PR watcher template (`Carry out one authorized monitoring pass on https://github.com/OWNER/REPO/pull/NUMBER`), SR Code looks for a single session whose recorded setup command contains the template, `codex exec`, and a `codex queue --thread` callback to that session. Manual runs stay in their own workspace.

### Terminal

Open the terminal beside the composer to start one tmux shell per conversation
in its working directory. Hiding it keeps the shell alive. Type `exit` to end it.

- **Desktop** — type directly, use **Tab** for completion and **Ctrl+C** to interrupt when no text is selected. **Shift+PageUp** and **Shift+PageDown** scroll up to 200 lines of history.
- **Touch** — enter a command and tap **Run**, or use the shortcut keys. The keyboard button switches modes without restarting the shell.

### Following an active turn

Open a conversation on the web or Android to see the latest reported activity. The status can show thinking, streaming text, tools, retries or a wait. After 12 seconds without new text, **Responding** changes to **Waiting for agent**. After 90 seconds of silence, the status shows how long it has been quiet. A known timer counts down first. Silence never completes a turn or advances the queue.

- **Antigravity** shows scheduled waits, background jobs and per-turn token usage when reported. **Review** delegates tool review to Antigravity from the next prompt. **Ask** and **Allow all** use SR Code's approval settings.
- **Codex** shows MCP progress when supplied. Reconnecting to a running server restores the public reply in progress on the web.
- **OpenCode 2** offers **Persistent** only for models that advertise this variant. Select the default variant to switch back.

### Queue or insert

- **Send** during a turn adds a follow-up. **Send next** puts an item first without interrupting the agent. Editing a queued message preserves its attachments, model and position. A stale edit cannot overwrite another device's change.
- **Insert now** (Ctrl+Enter or Cmd+Enter on the web) submits your draft for the agent's next available step. **Insert** does the same for a queued item without changing your draft. Both use the model already running. An accepted insertion may still be waiting for a tool to finish.
- The current integrations support insertion with Codex, DeepSeek, Kimi Code, OpenCode 2, Kiro (both engines) and Pi. Kimi must advertise steering. For DeepSeek, SR Code loads a temporary Cordis overlay in its own ACP process. If it cannot load, ordinary queueing stays available. Claude Code and Antigravity offer **Send next** through SR Code.
- If a queued insertion cannot be confirmed, it stays in the queue. Automatic delivery stops at that item until you check the chat and remove it or explicitly retry it.

If a send response is lost, the client checks its receipt before offering a retry. The server keeps up to 1,024 receipts in memory for up to 15 minutes. Check the conversation before resending an unconfirmed message, especially after a restart.

### Review a session

Open the chat magnifier on the web or Android.

- **Search all** finds earlier prompts, replies and code, with 30 results per page. **Reuse text** appends a prompt to the draft. **Quote** appends a reply, patch or failure. Neither sends a message. Attachments are not reattached.
- **Plan** shows a structured checklist when the agent supplies one. **Current turn** uses live updates. **Latest recorded plan** may belong to an older turn. Refresh or tap the tab again for new steps.
- **Files** groups recorded edits by path, newest first. It skips reported failures and never reads the working tree. **Failures** shows failed tools with their commands and output when recorded. Long excerpts are marked.
- **Fork** continues in a separate session from the selected reply. It appears on eligible idle Claude Code, Codex and Pi sessions with a recorded fork point. Forking leaves the workspace files in place.

Open the web conversation search or Android session menu and choose **Export Markdown** to save the recorded conversation. The file includes tool commands, edits and results, which may contain sensitive information. It omits private reasoning, queued drafts and attachment contents.

## Supported agents

At startup, SR Code looks for agent executables on the service's `PATH`.
Use an agent flag to specify a different executable (for example,
`--kimi /opt/bin/kimi`) or pass an empty value to disable that agent
(`--kimi=""`). Run `srcode serve --help` for all flags.

SR Code discovers native session logs where available. For OpenCode 2 and
Antigravity it maintains local transcript copies under the data directory.
If the Claude Code, Codex, pi or dsh executable is missing, existing
session logs remain readable and the agent is omitted from **New session**.
Model choices, permissions, history and quota reporting vary by agent.

| Agent | How SR Code connects |
| --- | --- |
| Claude Code | `claude` with streaming JSON. Discovers `~/.claude/projects`. |
| Codex | `codex app-server`. Reads `~/.codex/sessions` and the sibling `archived_sessions` directory. |
| Kimi Code 2.x | Detects `kimi` 2.x with the `acp` command. Reads `$KIMI_CODE_HOME/sessions` (default `~/.kimi-code/sessions`). |
| DeepSeek Harness | Uses `dsh` over ACP and `$DSH_HOME/sessions` (default `~/.dsh/sessions`). Close the session in dsh Web before driving it here. |
| OpenCode 2 | Detects `opencode2` on PATH and uses its background service API in the shared conversation view. |
| Antigravity | Detects `agy` on PATH and uses ACP to load and run conversations. |
| Kiro | Requires `kiro-cli` and `~/.kiro/sessions`. Also resumes legacy sessions under `cli/`. |
| pi | Uses `pi` in RPC mode. The default session directory is `~/.pi/agent/sessions`. |

The optional native dsh and Kimi web interfaces use ports `7781` and `7783`.
Set `--dsh-port 0` or `--kimi-port 0` to disable the corresponding interface.
With Kimi Web enabled, SR Code requests that new sessions appear in Kimi Web
and the CLI after the first turn and background tasks finish.

## Remote access

Anyone with access to the dashboard can run commands as the host user.
Keep the server on loopback and set a password **before** connecting a tunnel.
Stop the local server first, then run the following from the build directory.

```sh
./srcode set-password
./srcode serve
```

Use the same `--data-dir` for both commands if you override it. A direct
non-loopback bind requires a password. A tunnel to loopback does not trigger
that check. See the [remote access guide](docs/remote-access.md) for Tailscale
and Cloudflare Tunnel. **Settings → Two-factor auth** adds a second factor.

## Android

The native Android app groups sessions by workspace. Tap the pin next to a
workspace to move it to the top or **+** to start a session there. The most
recently pinned workspace comes first. Other workspaces follow in order of
latest activity. Pins are local to each browser or Android server profile.
Inside each workspace, sessions from all agents appear in order of latest
activity. Swipe left to reveal **Archive** or **Restore**, or tap **…** for
session actions including deletion. The inbox shows drafts and agent status.
Tap the folder icon to jump to a workspace. **Archived** and **New chat**
stay below the list. Swipe across the agent row when starting a chat to
choose the agent before picking a model.

Tap a photo in the conversation to enlarge it. You can
also switch servers, search by project, attach multiple images, inspect tool
output and respond to questions or approval requests. On unfolded phones
and other wide windows, [view sessions and chat side by side](docs/images/android-unfolded.png)
or tap the panel icon to give code and tables the full width. The default
layout takes both window width and system text size into account. Tap the
step count below a reply to inspect tools, or **Review** to quote changed
lines from a recorded patch.

![Native Android session list](docs/images/android-sessions.png)

The app requires Android 8.0 or newer. See the [Android guide](android/README.md)
for screenshots, APK installation and instructions for prefilling a server
address in a personal build.

## Configuration and development

- Run `./srcode serve --help` for all flags. State defaults to `$XDG_DATA_HOME/usher` or `~/.local/share/usher`. It includes authentication data, attachments and session preferences.
- SR Code enables `show_image` by default. Claude Code, Codex, Kimi Code, DeepSeek Harness, Antigravity and Kiro receive the MCP server for managed sessions. Availability depends on the agent's MCP support. Pi uses its native extension.
- OpenCode 2 shares runtime MCP servers across a working directory. Other sessions there can see `srcode` during a turn. SR Code removes its registration after the last active turn and leaves existing servers named `srcode` alone. Use `./srcode serve --disable-srcode-tools` to disable registration across all agents.
- Mermaid diagrams load the bundled [Pele renderer](internal/web/static/vendor/pele.LICENSE) on demand. Click a diagram to zoom or switch to Raw to read its source.
- If startup reports `no backend found`, check the agent table, the service user's PATH and the session directories. For older conversations, check archived sessions or set `--auto-archive-days 0` to disable the default seven-day filter.
- To run in the background, adapt the binary path, PATH and agent flags in the [systemd user unit](docs/srcode.service) or [macOS LaunchAgent](docs/io.github.srstack.srcode.plist).
- Open [main chat](http://127.0.0.1:7777/#/chat) and enter `/help` for routing commands such as `/list`, `/search` and `/send`. The selected session handles the task. For natural-language routing, set `--agent-mode llm` and `--llm-model` with an OpenAI-compatible endpoint. Use `--llm-base-url` and `--llm-api-key-env` to configure the endpoint and key source.
- To follow sessions in a messaging app, see the Telegram flags in `./srcode serve --help` or [start the Lark/Feishu plugin with SR Code](plugins/lark/README.md#start-with-sr-code). Build both binaries with `make build lark`.
- `make build` builds the [Vue and TDesign components](frontend/) and embeds them alongside the [browser client](internal/web/static/). `make check` runs Go vet and tests. See the [Makefile](Makefile) for other targets.

## Origins and license

SR Code is an independently maintained fork of [nexustar/usher](https://github.com/nexustar/usher).
It retains the original Go module path. Released under the
[MIT License](LICENSE).
