# usher — instructions for coding agents

usher is a thin web router over local coding-agent sessions (Claude Code,
Codex). It renders conversations; it does not browse the machine.

## Dependencies: stdlib-first

Default to the Go standard library. A third-party dependency is acceptable
only when it is trustworthy AND significantly simplifies the code — ask before
adding one, and prefer writing 50 more lines over adding a dep. An auditable
dependency chain is a stated project goal.

Do not introduce:

- HTTP frameworks (gin/echo/fiber/chi) — use `net/http` + Go 1.22 ServeMux
- CLI frameworks (cobra/urfave-cli) — use stdlib `flag`
- Loggers (zap/logrus/zerolog) — use `log/slog`
- Testing libs (testify) — use stdlib `testing`
- Config libs (viper) — use `encoding/json`
- SDKs for LLM/IM/etc. APIs — write a small HTTP client instead
- Utility libs (lo, samber/*) — write what you need

## Frontend

The frontend uses Vue 3, TDesign Vue Next, and Vite for component views
under frontend/. Keep existing hash routes and API contracts. The Go
server embeds the built assets, so Node.js is only needed at build time.
During migration the plain JS views under internal/web/static/ remain
available in Go-only builds. Keep dependencies locked and ask before
adding a frontend library beyond the approved stack.

- Polled `innerHTML` rebuilds restart CSS animations. Cache the last rendered
  HTML and skip the write when unchanged.
- Never bump the `CACHE` const in `sw.js` as part of an edit. The service
  worker is stale-while-revalidate, so changes propagate on their own; bumping
  is a per-deploy-batch decision made by the maintainer, not per commit.
- Every focusable text input/textarea needs `font-size` ≥ 16px (iOS Safari
  zooms on focus below that). Keep one set of type sizes in base rules — no
  per-breakpoint font/padding overrides of the same selector.
- UI copy is always English.

## Product boundaries

- **usher renders conversations; it does not browse the machine.** It may
  dereference references that appear in a transcript (e.g. images shown by a
  tool), but it never offers filesystem navigation or interpretation. The only
  exception is one tmux shell per conversation, opened in its cwd and limited
  to keystroke-level input (typed text, pasted text, and an allow-listed set
  of tmux control keys) — whole-line submit is a convenience on top. It is
  not a filesystem API or security boundary. Directory listings and a
  read-only file preview are fenced to the session's cwd (entry/size-capped,
  no editing, no navigation beyond the fence) — they exist to
  render references in the transcript's own workspace, not to browse the
  machine. The preview can highlight supported file types or compare the
  selected file with its Git HEAD version. Repository-wide diff views, path
  linkification in prose, and native VSCode extensions remain out of scope.
- **The main-chat agent never answers substantive questions itself.** Its only
  local job is session management (list, route, focus, permission handling,
  create). Anything else — however trivial-looking — is forwarded to a
  session; usher's value is the full-context session behind it.
- **The permission UI supervises the model; it is not a security boundary
  against the authenticated user.** The real boundary is web auth (password,
  cookie, socket isolation). Don't add in-tool gates to protect users from
  themselves; real isolation is perimeter-level (container/VM/separate user).
- **Embedded native UIs: for agents that ship their own local web UI (dsh,
  opencode, kimi), usher spawns the UI as a loopback-only child and
  reverse-proxies it on a dedicated port behind the same web auth.** The
  embedded UI is the agent's own product surface — usher does not
  re-implement its features (permissions, interrupts, model pickers) and
  does not treat anything inside the iframe as usher's UI to style.
- **dsh sessions are driven over ACP (`dsh --profile acp`) when the dsh
  binary is configured; the transcript of record stays the on-disk event
  log.** dsh's session store is single-writer: a session open in the
  embedded DeepSeek Harness UI holds a write handle, so usher can only
  drive it once closed there. Without a dsh binary the backend falls back
  to read-only rendering from disk.
- Sessions are a derived view of the jsonl files on disk — no SQLite, no
  session registry.
