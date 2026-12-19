# srcode-lark

Mirrors SR Code's sessions into a Lark / Feishu (飞书) group chat, one thread
per session: assistant replies stream into the thread, typing in the thread
sends to that session, and permission prompts are interactive cards with
Allow / Deny buttons.

This is an out-of-process **SR Code plugin**. It lives in its own Go module so
the Lark SDK's dependency tree (websocket, protobuf) never enters SR Code's
`go.mod`, and talks to a running `srcode serve` through the plugin socket
(`<data-dir>/plugin.sock`). Events arrive over the SDK's websocket long
connection — no public HTTPS endpoint is needed, matching SR Code's
loopback/Tailscale deployment model.

If SR Code uses a custom data directory, pass `--srcode-socket <data-dir>/plugin.sock` to `srcode-lark`.

## Build

```sh
make lark          # from the repo root; builds ./srcode-lark
```

## Lark app setup (once)

1. Create a **self-built app** in the [developer console](https://open.feishu.cn/app)
   (or open.larksuite.com for Lark) and enable the **bot** capability.
2. Grant permissions: read/send group messages (`im:message`), upload images
   (`im:resource`), add reactions (`im:message.reactions:write`), and message
   history read for guest thread context. `im:chat:readonly` is optional and
   improves member names; the optional **Get application information**
   permission improves names of other bots/apps in guest transcripts.
3. Under **Events & callbacks**, set the subscription mode to **long
   connection** (长连接) and subscribe to `im.message.receive_v1`; set the
   card callback mode to the long connection as well.
4. Publish the app version, then add the bot to your (private) target group.
5. Get the group's `chat_id` (`oc_...`) — e.g. from the group's bot settings
   or the chat-id lookup in the API explorer.

## Start with SR Code

Build both executables with `make build lark`. Put `srcode-lark` beside
`srcode` or on `PATH`. Export the following variables in the shell or
service environment that launches SR Code. Keep the secret in a private
environment file outside the repository.

```sh
export LARK_APP_ID=cli_xxx
export LARK_APP_SECRET=...
export LARK_OC_ID=oc_xxx
export LARK_OU_ID=ou_xxx,ou_yyy
./srcode serve
```

`LARK_OC_ID` selects the group. `LARK_OU_ID` lists the users who can drive
sessions. Managed startup requires all four variables and uses Feishu.
SR Code starts one plugin after binding the socket, retries unexpected
exits with a delay of up to one minute, and stops it on shutdown. It uses
`plugin.sock` and `lark-threads.json` under the server's data directory.

Use `--lark /path/to/srcode-lark` to select a binary. Use `--lark=` to disable
managed startup, including when running the plugin separately. Only run
one copy for a given bot and thread map.

## Trusted workspaces

To restrict which sessions Lark can mirror and control, create
`<data-dir>/lark-config.json`:

```json
{
  "trusted_workspaces": [
    "/home/user/project/fs",
    "/home/user/project/drive9",
    "/home/user/project/ti-cli"
  ]
}
```

Each entry trusts that directory and its descendants. Paths are normalized and
existing path components have symlinks resolved. The list must not be empty.
The restriction applies to session mirroring, permission cards, inbound thread
messages, interactive creation, and direct `--cwd` creation. In restricted
mode the wizard lists only the trusted roots and has no custom-path input.

Managed startup passes this file to the plugin explicitly. Standalone startup
uses `lark-config.json` under SR Code's default data directory; pass `--config`
to select another file. A missing file preserves the legacy unrestricted
behavior. Changes take effect the next time the plugin starts.

## Run separately

```sh
export LARK_APP_SECRET=...       # from the app's credentials page
./srcode-lark \
  --app-id cli_xxx \
  --chat-id oc_xxx \
  --allowed-user-ids ou_xxx      # your open_id; empty = any canonical chat member, disables guest sessions
```

`--domain lark` switches to open.larksuite.com (default is feishu).
`srcode serve` must already be running on the same machine; the plugin fails
fast when the socket is unreachable and reconnects automatically if SR Code
restarts.

## Interactive session creation

When `--allowed-user-ids` is non-empty, an allowlisted user can start the
four-step creation wizard in the mirror chat or any other group where the bot
is present:

```text
@bot new
```

`/new`, `new session`, and `新建` are accepted too. The first card selects a
recent or default workspace and an agent. Without a trusted-workspace config,
an optional input accepts another absolute path or `~/project`. The second
card selects a model, the third selects that model's reasoning effort, and the
fourth collects the first task. Agent options use full display names. Continuing and
submitting are limited to the user who opened the wizard. Drafts expire after 30 minutes,
and duplicate submissions create only one session.

The new session stays in the wizard's thread. Without a trusted-workspace
config, the workspace list is derived from existing sessions plus
`--default-cwd`; the wizard does not browse the filesystem.

## Guest sessions

An allowlisted user can also create directly with creation flags by mentioning
the bot in any Lark group where the bot is present:

```text
@bot [--cwd /path] [--backend backend-name] [--model model-name] instruction
```

The first mention with an instruction creates a new SR Code session rooted at
that Lark message. Later mentions in the same thread are turn boundaries: messages between
mentions are pulled from Lark history and included as background context, but
they are not sent as prompts by themselves.
When a thread starts from an interactive card, its visible title and content
are included in that background context; mentions inside the card do not
trigger a turn.

Attachments on the first mention are not transferred into the new session.
The session ID—and therefore its managed attachment directory—does not exist
until the initial prompt has already been sent. Rich-text resource elements in
that creation prompt remain textual placeholders. On later turns, ordinary
image/file/media messages and resources embedded in posts are downloaded into
the session attachment directory and passed to the agent by absolute path.
Feishu does not allow downloading resources inside cards or merged-forward
child messages, so those remain textual placeholders.

`--cwd`, `--backend`, and `--model` are accepted only on the creation mention. The default
cwd is `--default-cwd` (default `/tmp`). An empty allowlist disables guest
sessions entirely; the canonical mirror chat keeps its existing empty
allowlist behavior.

## Behavior notes

- Assistant text renders as rich-text (post) md paragraphs — markdown in a
  plain bubble, no card frame. Permission / question prompts are card JSON
  2.0 (buttons need cards; requires Feishu client 7.20+, older clients show
  an upgrade hint). A rejected post falls back to plain text so content is
  never dropped.

- Threads are created lazily: a session gets a thread the first time it
  produces output while the plugin runs; historical sessions are ignored.
- The session↔thread map persists in `<data-dir>/lark-threads.json`, so
  threads are re-adopted across restarts.
- Sessions can be created in the web UI or through Lark's wizard / creation
  flags. Archive and delete stay in the web UI.
- Sessions created through Lark use Auto approval by default, matching the
  web UI's New session default.
- A single-select `AskUserQuestion` shows tappable option buttons; any
  single question can also be answered by typing in the thread. Multi-question
  prompts fall back to the web UI.
- If the plugin restarts while permission prompts are pending, they are
  re-posted once on reconnect (tapping a stale duplicate shows
  "already resolved").
