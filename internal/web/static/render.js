// usher SPA: markdown + turn rendering + appendChatMessage.

import {
  esc, splitPrompt, renderMode, setRenderModeValue, renderPillMd, renderPillRaw,
  isNearBottom, suppressAppendScroll, currentDetailId, currentDraftKey,
} from './state.js';
import { isImageTool, readingPosition, restoreReadingPosition, toolKind, updateTurnActivity } from './conversation.js';

// renderMarkdown turns assistant/user content into safe HTML using the
// vendored marked (GFM: tables, task lists, nested lists, strikethrough,
// autolinks). marked deliberately ships without HTML sanitization, so two
// of our own layers keep things safe:
//
//   1. We let marked do all entity-escaping (it correctly escapes both text
//      and code content) and only neutralize the one thing it would pass
//      through verbatim — raw HTML — by escaping every block/inline `html`
//      token via the renderer hook. A raw `<script>` thus lands as literal
//      text. (The old approach pre-escaped the whole input instead, which
//      double-escaped entities inside code spans/fences because marked
//      re-encodes code content — so `don't` rendered as `don&#39;t`.)
//
//   2. Links and images validate their URL before emitting an attribute.
//
// breaks:true: a single \n becomes <br> so replies keep their line breaks
// (CommonMark would fold a lone \n to a space). Blank line = new paragraph.
window.marked.use({
  gfm: true,
  breaks: true,
  silent: true,
  tokenizer: {
    // GFM autolinks only trim ASCII punctuation at the very end, so prose
    // glued to a URL became part of it: `https://x.com/a，然后` and
    // `https://x.com/a,然后`. End a bare URL at full-width or general
    // punctuation, or at ASCII punctuation followed by a non-ASCII char.
    url(src) {
      const i = src.search(/[\u2000-\u206f\u3000-\u303f\uff00-\uffef]|[,.;:!?)'"](?=[^\x00-\x7f])/);
      if (i <= 0) return false;
      return window.marked.Tokenizer.prototype.url.call(this, src.slice(0, i)) || false;
    },
  },
  renderer: {
    html(token) { return esc(typeof token === 'string' ? token : token.text); },
    code({lang, text, raw}) {
      const language = (lang || '').trim().split(/\s+/, 1)[0];
      if (/^diff$/i.test(language)) return renderSideDiff(text);
      const diagram = /^mermaid$/i.test(language) && closedFence(raw);
      return `<div class="code-block">
        <div class="code-head"><span>${esc(language)}</span>
          <button class="code-copy" type="button" aria-label="Copy code">Copy</button></div>
        <pre tabindex="0"><code>${escapeSource(text)}</code></pre>
        ${diagram ? '<sr-diagram></sr-diagram>' : ''}
      </div>`;
    },
    table(token) {
      const table = window.marked.Renderer.prototype.table.call(this, token);
      return `<div class="markdown-table" tabindex="0" role="region" aria-label="Markdown table">${table}</div>`;
    },
    link(token) {
      const text = this.parser.parseInline(token.tokens);
      const href = token.href || '';
      if (!safeURL(href, /^(https?|mailto|tel|ftp):$/)) return text;
      const title = token.title ? ` title="${esc(token.title)}"` : '';
      const external = href.startsWith('#') ? '' : ' target="_blank" rel="noopener"';
      return `<a href="${esc(href)}"${title}${external}>${text}</a>`;
    },
    image(token) {
      const href = String(token.href || '');
      const alt = String(token.text || '');
      const title = token.title ? ' title="' + esc(String(token.title)) + '"' : '';
      // A relative/absolute filesystem path in a session transcript is served
      // through the same authenticated, contained endpoint as show_image.
      // URLs and hash references retain normal Markdown behavior.
      const external = /^(?:[a-z][a-z0-9+.-]*:|\/\/|#)/i.test(href);
      if (currentDetailId && href && !external) {
        const src = '/api/sessions/' + encodeURIComponent(currentDetailId) +
          '/image?path=' + encodeURIComponent(href);
        return '<span class="markdown-image"><a href="' + esc(src) +
          '" target="_blank" rel="noopener"><img loading="lazy" decoding="async" alt="' +
          esc(alt) + '" src="' + esc(src) + '"' + title + '></a></span>';
      }
      if (!safeURL(href, /^https?:$/)) return esc(alt);
      return '<img loading="lazy" decoding="async" src="' + esc(href) + '" alt="' + esc(alt) + '"' + title + '>';
    },
  },
});

function safeURL(href, protocols) {
  if (!href) return false;
  try { return protocols.test(new URL(href, document.baseURI).protocol); }
  catch { return false; }
}

// Marked returns code tokens even while a block is still streaming.
function closedFence(raw) {
  const open = /^ {0,3}(`{3,}|~{3,})/.exec(raw)?.[1];
  const close = /\n {0,3}(`{3,}|~{3,})[ \t]*\n*$/.exec(raw)?.[1];
  return open && close?.startsWith(open);
}

// ---------- side-by-side diff rendering ----------

// renderSideDiff parses unified-diff text (hunks whose lines carry ' ', '-',
// '+' prefixes) into a GitHub-style split view: old file left, new file
// right, deletions against their paired additions. Falls back to nothing
// fancy when a line doesn't fit — it just lands as context on both sides.
function renderSideDiff(src) {
  const rows = []; // {type: 'hunk'|'pair', left?, right?}
  let oldNo = 0, newNo = 0;
  let dels = []; // pending deletion lines awaiting their addition run

  const flushDels = () => {
    while (dels.length) {
      rows.push({ type: 'pair', left: dels.shift(), right: null });
    }
  };

  for (const raw of src.split('\n')) {
    if (raw.startsWith('@@')) {
      flushDels();
      const m = /@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw);
      if (m) { oldNo = parseInt(m[1], 10); newNo = parseInt(m[2], 10); }
      rows.push({ type: 'hunk', text: raw });
      continue;
    }
    if (raw.startsWith('-')) {
      dels.push({ no: oldNo++, text: raw.slice(1) });
      continue;
    }
    if (raw.startsWith('+')) {
      const add = { no: newNo++, text: raw.slice(1) };
      if (dels.length) {
        rows.push({ type: 'pair', left: dels.shift(), right: add });
      } else {
        rows.push({ type: 'pair', left: null, right: add });
      }
      continue;
    }
    // Context line (' ' prefix) or anything unrecognized.
    flushDels();
    const text = raw.startsWith(' ') ? raw.slice(1) : raw;
    rows.push({
      type: 'pair',
      left: { no: oldNo++, text, ctx: true },
      right: { no: newNo++, text, ctx: true },
    });
  }
  flushDels();

  const cell = (side, kind) => {
    if (!side) return `<span class="diff-cell diff-empty"></span>`;
    const cls = side.ctx ? 'diff-ctx' : (kind === 'left' ? 'diff-del' : 'diff-add');
    return `<span class="diff-cell ${cls}"><span class="diff-no">${side.no}</span>` +
      `<span class="diff-text">${esc(side.text)}</span></span>`;
  };
  const body = rows.map(r => {
    if (r.type === 'hunk') {
      return `<div class="diff-row diff-hunkrow"><span class="diff-hunk">${esc(r.text)}</span></div>`;
    }
    return `<div class="diff-row">${cell(r.left, 'left')}${cell(r.right, 'right')}</div>`;
  }).join('');
  return `<div class="diff-view" role="table" aria-label="file diff">${body}</div>`;
}

export function renderMarkdown(md) {
  return renderMode === 'raw' ? renderRawSource(md) : window.marked.parse(String(md ?? ''));
}

// An HTML parser normalizes literal CR bytes in attributes and text nodes.
// Encoding them and nesting code inside pre preserves the original line breaks.
function escapeSource(source) {
  return esc(source ?? '').replace(/\r/g, '&#13;');
}

export function renderRawSource(source) {
  return `<pre class="raw-markdown"><code>${escapeSource(source)}</code></pre>`;
}

export function renderTranscriptBody(source, cssClass = 'content') {
  return `<div class="${cssClass}" data-raw="${escapeSource(source)}">${renderMarkdown(source)}</div>`;
}

export function uploadPreview(base, path) {
  if (!base || !path || !/\.(png|jpe?g|gif|webp)$/i.test(path)) return '';
  const [batch, name] = path.split('/').slice(-2);
  return base + '/image?' + new URLSearchParams({batch, name});
}

// Resolve only managed uploads. Keep the agent's original text in data-raw
// for matching the optimistic message with its later transcript echo.
export function renderUserPrompt(source) {
  const {text, files} = splitPrompt(source);
  const body = text ? renderMarkdown(text) : '';
  if (!files.length) return body;
  const base = currentDetailId ? '/api/sessions/' + encodeURIComponent(currentDetailId)
    : currentDraftKey?.startsWith('c:') ? '/api/mainchats/' + encodeURIComponent(currentDraftKey.slice(2)) : '';
  const items = files.map(({path}) => {
    const name = path.split('/').pop();
    const label = `<span class="attach-chip"><span class="attach-name">${esc(name)}</span></span>`;
    const src = esc(uploadPreview(base, path));
    if (!src) return label;
    return `<a class="prompt-image" href="${src}" target="_blank" rel="noopener">
      <img loading="lazy" alt="${esc(name)}" src="${src}"></a>`;
  });
  return body + '<div class="prompt-files">' + items.join('') + '</div>';
}

document.addEventListener('error', event => {
  const img = event.target;
  if (!img.matches?.('.prompt-image img') || !img.parentNode) return;
  const fallback = document.createElement('span');
  fallback.className = 'attach-chip';
  fallback.textContent = img.alt + ' · Preview unavailable';
  img.parentNode.replaceWith(fallback);
}, true);

export async function copyText(source) {
  if (navigator.clipboard && window.isSecureContext) {
    try { await navigator.clipboard.writeText(source); return true; } catch {/* Plain-HTTP fallback below. */}
  }
  const field = document.createElement('textarea');
  field.value = source;
  field.style.position = 'fixed';
  field.style.opacity = '0';
  document.body.appendChild(field);
  field.select();
  let copied = false;
  try { copied = document.execCommand('copy'); } catch {/* Clipboard unavailable. */}
  field.remove();
  return copied;
}

document.addEventListener('click', async event => {
  const button = event.target.closest('.code-copy');
  const code = button?.closest('.code-block')?.querySelector('pre code');
  if (!code) return;
  button.textContent = await copyText(code.textContent) ? 'Copied' : 'Copy failed';
  setTimeout(() => { button.textContent = 'Copy'; }, 1400);
});

// Re-render every element that carries a data-raw markdown source. Called
// whenever the user toggles md/raw mode. Streaming response stays connected
// because we don't tear down the SSE — only the in-place HTML changes.
export function rerenderAllContent() {
  document.querySelectorAll('[data-raw]').forEach(el => {
    el.innerHTML = el.matches('.chat-message.user > .content')
      ? renderUserPrompt(el.dataset.raw) : renderMarkdown(el.dataset.raw);
  });
}

export function setRenderMode(mode) {
  mode = mode === 'raw' ? 'raw' : 'md';
  if (renderMode === mode) return;
  const chat = document.getElementById('chat-scroll');
  const position = readingPosition(chat);
  setRenderModeValue(mode);
  try { localStorage.setItem('usher.renderMode', renderMode); } catch {/* private mode */}
  updateRenderModeBtn();
  rerenderAllContent();
  restoreReadingPosition(chat, position);
}

export function updateRenderModeBtn() {
  document.body.dataset.renderMode = renderMode;
  if (!renderPillMd || !renderPillRaw) return;
  renderPillMd.setAttribute('aria-pressed', renderMode === 'md');
  renderPillRaw.setAttribute('aria-pressed', renderMode === 'raw');
}

if (renderPillMd && renderPillRaw) {
  renderPillMd.addEventListener('click', () => setRenderMode('md'));
  renderPillRaw.addEventListener('click', () => setRenderMode('raw'));
  updateRenderModeBtn();
}

// ---------- Rendering turns ----------

// renderToolPart renders a single tool part as a collapsible <details> element.
// Edit/Write expand by default; others collapse.
// parseImageDims pulls {w,h} out of the show_image tool's JSON result. We extract
// the first {…} span (codex fences tool output) rather than parsing the whole
// string. Returns null if absent/unparseable.
function parseImageDims(content) {
  if (!content) return null;
  const a = content.indexOf('{');
  const b = content.lastIndexOf('}');
  if (a < 0 || b <= a) return null;
  try {
    const o = JSON.parse(content.slice(a, b + 1));
    const w = parseInt(o.w, 10);
    const h = parseInt(o.h, 10);
    if (w > 0 && h > 0) return { w, h };
  } catch (_) { /* not dims JSON — just skip space reservation */ }
  return null;
}

// formatDuration renders a millisecond span the way ChatGPT labels work:
// sub-minute as seconds, then minutes+seconds.
export function formatDuration(ms) {
  const s = Math.round(Number(ms) / 1000) || 0;
  if (s <= 0) return '';
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`;
}

// formatTokens compacts a token count dsh-style: one decimal M at ≥1M,
// one decimal K at ≥1000, raw below. Non-numeric input coerces to 0 — the
// raw branch flows into innerHTML, so it must never echo input through.
export function formatTokens(n) {
  n = Number(n) || 0;
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
  return String(n);
}

// The footer shows token usage, cache hit rate, and elapsed time when recorded.
export function turnMetaHTML(m) {
  const u = m && m.usage;
  if (!u) return '';
  const segs = [];
  const input = u.input || 0, output = u.output || 0;
  const cacheRead = u.cache_read || 0, cacheWrite = u.cache_write || 0;
  const total = input + output + cacheRead + cacheWrite;
  if (total > 0) segs.push(formatTokens(total) + ' tok');
  if (cacheRead > 0) segs.push('cache ' + Math.round(cacheRead / (input + cacheRead) * 100) + '%');
  const dur = turnDuration(m);
  if (dur) segs.push(dur);
  if (!segs.length) return '';
  return '<span class="turn-meta">' + segs.join(' · ') + '</span>';
}

// turnDuration derives a turn's span from fields the transcript already
// carries: the turn's start ts to the last part's ts. '' when not derivable.
function turnDuration(m) {
  if (!m.ts || !m.parts || !m.parts.length) return '';
  const start = Date.parse(m.ts);
  let last = 0;
  for (const p of m.parts) {
    const t = p.ts ? Date.parse(p.ts) : 0;
    if (t > last) last = t;
  }
  if (!start || !last || last <= start) return '';
  return formatDuration(last - start);
}

// Native hunks have file coordinates. An old/new argument pair only
// describes an excerpt, so show signs without inventing line numbers.
function renderToolChanges(p, pending) {
  let added = 0, removed = 0, output = p.content || '';
  const files = [];
  const edits = p.toolEdits || [];
  for (const edit of edits) {
    const patch = edit.patch || '';
    if (!patch && edit.written == null) continue;
    // Older transcript clients also receive native patches in Markdown.
    // Only strip an exact matching block and preserve stdout/stderr.
    const fence = output.match(/^(`{3,})diff\n/);
    if (fence && patch) {
      const block = fence[0] + patch + '\n' + fence[1];
      if (output.startsWith(block)) output = output.slice(block.length).replace(/^\n/, '');
    }
    const excerpt = patch.startsWith('@@ Replacement @@');
    const label = p.failed ? 'Attempted change' : pending ? 'Proposed change'
      : !p.content ? 'Recorded input' : !patch ? 'Written content' : excerpt ? 'Replacement' : 'Changes';
    const file = edits.length > 1 && edit.path ? ' · ' + esc(edit.path) : '';
    let before, after;
    const lines = [];
    if (patch) {
      for (const line of patch.split('\n')) {
        if (line.startsWith('@@')) {
          const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
          if (hunk) { before = Number(hunk[1]); after = Number(hunk[2]); }
          if (!excerpt) lines.push(`<div class="change-hunk">${esc(line)}</div>`);
          continue;
        }
        if (line.startsWith('\\') || !line) {
          if (line) lines.push(`<div class="change-hunk">${esc(line)}</div>`);
          continue;
        }
        const sign = line[0], add = sign === '+', del = sign === '-';
        if (add) added++;
        if (del) removed++;
        const left = !add && before != null ? before++ : '';
        const right = !del && after != null ? after++ : '';
        const nums = before == null ? '' : `<span class="change-nums"><span>${left}</span> <span>${right}</span></span>`;
        const text = add || del || sign === ' ' ? line.slice(1) : line;
        lines.push(`<div class="change-line${add ? ' plus' : del ? ' minus' : ''}">${nums}<span class="change-mark">${add || del ? sign : ' '}</span><code>${escapeSource(text)}</code></div>`);
      }
    } else {
      lines.push(`<pre><code>${escapeSource(edit.written) || '(empty file)'}</code></pre>`);
    }
    files.push(`<div class="change-heading">${label}${file}${edit.truncated ? ' · Partial preview' : ''}</div>` +
      `<div class="change-lines" role="region" aria-label="${label}" tabindex="0">${lines.join('')}</div>`);
  }
  const counts = p.failed || edits.some(e => e.truncated) ? '' : (added ? `<span class="change-add">+${added}</span>` : '') +
    (removed ? `<span class="change-del">−${removed}</span>` : '');
  return { output, counts, html: files.join('') };
}

// Only unwrap fences added by a transcript adapter. Markdown, HTML and
// nested fences printed by a tool are all literal output, even in MD mode.
function toolOutputText(output, fenced) {
  if (!fenced) return output;
  const blocks = [];
  let rest = output;
  while (rest) {
    const head = /^(`{3,})\n/.exec(rest);
    if (!head) return output;
    const end = rest.indexOf('\n' + head[1], head[0].length);
    if (end < 0) return output;
    blocks.push(rest.slice(head[0].length, end));
    rest = rest.slice(end + head[1].length + 1).replace(/^\n/, '');
  }
  return blocks.join('\n');
}

function renderToolOutput(output, p, kind) {
  if (output === '(no output)') return '<div class="tool-body">No output</div>';
  const text = toolOutputText(output, p.toolFenced);
  const lines = text.split('\n').length - Number(text.endsWith('\n'));
  const label = { read: 'File content', search: 'Search results', command: 'Command output',
    fetch: 'Web response', task: 'Task result' }[kind] || 'Output';
  const size = text.includes('… (truncated) …') ? 'Partial output' : lines === 1 ? '1 line' : lines + ' lines';
  return `<div class="tool-body code-block"><div class="code-head"><span>${label} · ${size}</span>` +
    '<button class="code-copy" type="button" aria-label="Copy output">Copy</button></div>' +
    `<pre tabindex="0"><code>${escapeSource(text)}</code></pre></div>`;
}

export function renderToolPart(p, live = false) {
  const name = p.toolName || 'tool';
  const target = p.toolCommand || p.toolTarget || '';
  // show_image renders as an inline image (not a collapsible tool block). The
  // path travels only as an encodeURIComponent'd query param, so it can't break
  // out of the attribute; /image resolves+validates it against the session cwd.
  if (!p.failed && target && currentDetailId && isImageTool(name)) {
    const src = '/api/sessions/' + encodeURIComponent(currentDetailId) +
      '/image?path=' + encodeURIComponent(target);
    const fname = target.split('/').pop() || 'image';
    // width/height reserve layout space so the image doesn't reflow on load.
    const dims = parseImageDims(p.content);
    const dimAttrs = dims ? ' width="' + dims.w + '" height="' + dims.h + '"' : '';
    // <a> opens the full-size image (inline view is capped via .tool-image CSS).
    const source = p.content ? target + '\n' + p.content : target;
    return '<div class="tool-image">' +
      '<a href="' + esc(src) + '" target="_blank" rel="noopener">' +
      '<img loading="lazy" decoding="async" alt="' + esc(fname) + '" src="' + esc(src) + '"' + dimAttrs + '>' +
      '</a><div class="tool-image-source">' + renderRawSource(source) + '</div></div>';
  }
  const expandByDefault = p.failed || (!live && /^(Edit|Write)$/i.test(name));
  const openAttr = expandByDefault ? ' open' : '';
  // Inline SVG, not a text glyph (⧉ renders as tofu on fonts without coverage).
  const copyIcon =
    '<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true">' +
    '<rect x="6" y="6" width="8" height="8" rx="1.5"/>' +
    '<path d="M4.5 10.5h-1a1.5 1.5 0 0 1-1.5-1.5V3.5A1.5 1.5 0 0 1 3.5 2h5.5A1.5 1.5 0 0 1 10.5 3.5v1"/>' +
    '</svg>';
  const kind = toolKind(name);
  const isShell = kind === 'command';
  const label = isShell && target ? '<span class="tool-prompt" aria-label="Shell">$</span>' : esc(name);
  const targetHtml = target ? ` <span class="tool-target" title="${esc(target)}">${esc(target)}</span>` : '';
  const copy = target ? `<button class="tool-copy" type="button" title="Copy target" aria-label="Copy target">${copyIcon}</button>` : '';
  const dur = formatDuration(p.duration_ms) || (p.duration_ms > 0 ? '<1s' : '');
  const pending = live && !p.content && !p.failed;
  const changes = renderToolChanges(p, pending);
  const status = pending ? 'Running' : [p.failed ? 'Failed' : '', dur].filter(Boolean).join(' · ');
  const suffix = changes.counts + (status ? `<span class="tool-duration">${esc(status)}</span>` : '');
  const detail = p.toolDetail ? `<div class="tool-detail">${esc(p.toolDetail)}</div>` : '';
  const bodyHtml = detail + changes.html + (changes.output
    ? renderToolOutput(changes.output, p, kind)
    : pending ? '<div class="tool-body tool-running"><span class="tool-running-dot"></span>running…</div>'
      : changes.html && p.content ? '' : '<div class="tool-body">No output recorded</div>');
  return `<details class="tool-details${pending ? ' running' : ''}${p.failed ? ' failed' : ''}"${openAttr}>` +
    `<summary><span class="tool-label">${label}${targetHtml}</span>${suffix}${copy}</summary>` +
    bodyHtml +
    `</details>`;
}

// forkBtnHTML is the fork control at the foot of a completed assistant turn —
// the fork keeps everything above the divider and drops everything below (on
// the last turn: fork the current state). data-uuid is the fork point the
// server expects; clicks are handled by a document-level delegate.
function forkBtnHTML(uuid) {
  return `<button class="turn-fork" type="button" data-uuid="${esc(uuid)}" title="Branch a new session from this point">Fork</button>`;
}

// copyBtnHTML is the copy control beside fork at a turn's foot — copies the
// turn's text (and thinking) to the clipboard. Clicks are delegated like fork.
function copyBtnHTML() {
  return '<button class="turn-copy" type="button" title="Copy this reply" aria-label="Copy reply">'
    + '<svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true">'
    + '<rect x="6" y="6" width="8" height="8" rx="1.5"/>'
    + '<path d="M4.5 10.5h-1a1.5 1.5 0 0 1-1.5-1.5V3.5A1.5 1.5 0 0 1 3.5 2h5.5A1.5 1.5 0 0 1 10.5 3.5v1"/>'
    + '</svg></button>';
}

export function turnFooterHTML(m) {
  return `<div class="turn-footer">${copyBtnHTML()}${m.uuid ? forkBtnHTML(m.uuid) : ''}${turnMetaHTML(m)}</div>`;
}

// Copy only the user-facing reply, regardless of which steps are expanded.
export function turnCopyText(node) {
  if (!node) return '';
  const parts = [];
  node.querySelectorAll(':scope > .content').forEach(el => {
    const raw = el.dataset && el.dataset.raw;
    const text = raw != null ? raw : el.textContent;
    if (text) parts.push(text);
  });
  return parts.join('\n\n');
}

// These are committed reasoning blocks. Live thought notifications only
// update the composer status and never enter the answer preview.
export function renderThinkingPart(p) {
  const dur = formatDuration(p && p.duration_ms);
  const label = dur ? `Thought for ${dur}` : 'Reasoning';
  return '<details class="thinking-details">' +
    `<summary>${label}</summary>` +
    renderTranscriptBody(p.content, 'content thinking-body') +
    `</details>`;
}

export function renderTextPart(p) {
  if (!p.question_id || !p.questions?.length) return renderTranscriptBody(p.content);
  const first = p.questions[0].title;
  const more = p.questions.length > 1 ? ' +' + (p.questions.length - 1) : '';
  return `<details class="async-question" data-question-id="${esc(p.question_id)}" data-title="${esc(first)}">
    <summary><strong>Question</strong> ${esc(first)}${more}</summary>
    ${renderTranscriptBody(p.content)}
  </details>`;
}

// renderAssistantParts renders the parts array of a grouped assistant turn.
export function renderAssistantParts(parts) {
  return (parts || []).map(p => {
    if (p.type === 'tool') return renderToolPart(p);
    if (p.type === 'thinking') return renderThinkingPart(p);
    return renderTextPart(p);
  }).join('');
}

// DSH prefixes context injections with their source kind.
export function systemEventLabel(source) {
  const kind = /^\[([a-z][a-z0-9_-]{0,47})\]\s/.exec(source || '')?.[1];
  if (!kind) return 'System event';
  return kind[0].toUpperCase() + kind.slice(1).replace(/[-_]+/g, ' ');
}

function systemEvent(source, timestamp) {
  const details = document.createElement('details');
  const label = systemEventLabel(source);
  details.innerHTML = `<summary><span class="system-event-label">${esc(label)}</span>${timestamp}</summary>`;
  const renderSource = () => {
    if (!details.open) return;
    details.insertAdjacentHTML('beforeend',
      `<div class="system-event-source" tabindex="0" role="region" aria-label="${esc(label)} source">${renderRawSource(source)}</div>`);
    details.removeEventListener('toggle', renderSource);
  };
  details.addEventListener('toggle', renderSource);
  return details;
}

export function appendChatMessage(m) {
  const list = document.getElementById('chat-scroll');
  if (!list) return null;
  // Decide stick-to-bottom BEFORE inserting — the insert changes scrollHeight.
  const stick = !suppressAppendScroll && isNearBottom(list);
  const div = document.createElement('div');
  const role = m.role || 'agent';
  const backend = list.dataset.backend;
  div.className = 'chat-message ' + role + (m._placeholder ? ' placeholder' : '');
  const ts = m.ts ? `<time class="ts">${esc(new Date(m.ts).toLocaleString())}</time>` : '';
  const modelAttr = m.model ? ` title="${esc(m.model)}"` : '';
  // A relay message is a session's own reply forwarded verbatim into the main
  // chat — label it as the session speaking, linked to its detail view.
  let roleLabel = esc(role);
  if (role === 'user') roleLabel = 'You';
  if (role === 'assistant') {
    roleLabel = (backend ? backendMark(backend) : '') + `<span class="role-label">${esc(backendName(backend, 'Assistant'))}</span>`;
  }
  if (role === 'relay') {
    roleLabel = m.source_session
      ? `<a class="relay-source" href="#/s/${esc(m.source_session)}">session ${esc(m.source_session.slice(0, 8))}</a>`
      : 'session';
  }

  if (role === 'system' && typeof m.content === 'string' && m.content.startsWith('Context compacted')) {
    div.classList.add('compaction');
    div.innerHTML = `<span>${esc(m.content)}${ts}</span>`;
  } else if (role === 'system') {
    div.classList.add('system-event');
    div.appendChild(systemEvent(m.content, ts));
  } else if (role === 'assistant' && m.parts) {
    // Live turns append parts after the identity row. The footer is added
    // when the turn settles, after the last part.
    div.innerHTML =
      `<div class="role"${modelAttr}>${roleLabel}${ts}</div>` +
      renderAssistantParts(m.parts);
    if (!m._live) {
      updateTurnActivity(div, m.parts, list);
      div.insertAdjacentHTML('beforeend', turnFooterHTML(m));
    }
  } else if (role === 'summary') {
    // Compaction marker: earlier turns were folded into this standing
    // summary (model-side only — the full history stays above). Collapsed
    // by default to keep the chat readable.
    div.innerHTML =
      `<details class="summary-body">` +
      `<summary>earlier conversation compressed${ts}</summary>` +
      renderTranscriptBody(m.content) +
      `</details>`;
  } else if (role === 'user') {
    if (m.content?.startsWith('Question: ')) {
      const card = [...list.querySelectorAll('.async-question')].reverse()
        .find(el => m.content.startsWith('Question: ' + el.dataset.title + '\nAnswer: '));
      if (card) card.querySelector('strong').textContent = 'Answered';
    }
    div.innerHTML =
      `<div class="role">${roleLabel}${ts}</div>` +
      `<div class="content" data-raw="${escapeSource(m.content)}">${renderUserPrompt(m.content)}</div>`;
  } else {
    // Error, agent, relay, or streaming placeholder (flat content).
    div.innerHTML =
      `<div class="role"${modelAttr}>${roleLabel}${ts}</div>` +
      renderTranscriptBody(m.content);
  }
  // Main chat keeps its sticky composer inside the scroll container.
  const sendAnchor = list.querySelector(':scope > .send-anchor');
  if (sendAnchor) list.insertBefore(div, sendAnchor);
  else list.appendChild(div);
  if (m.ts && list.classList.contains('session-transcript') && (role === 'user' || role === 'assistant')) updateMessageTs(div, m.ts);
  if (stick) list.scrollTop = list.scrollHeight;
  return div;
}

// updateMessageTs sets (or inserts) the timestamp span on an existing
// chat-message node. Used to canonicalize optimistic messages once the
// server returns the persisted ts.
export function updateMessageTs(node, ts) {
  if (!node || !ts) return;
  const roleEl = node.querySelector('.role');
  if (!roleEl) return;
  let span = roleEl.querySelector('.ts');
  if (!span) {
    span = document.createElement('time');
    span.className = 'ts';
    roleEl.appendChild(span);
  }
  const date = new Date(ts);
  span.title = date.toLocaleString();
  if (node.classList.contains('user')) node.querySelector('.content').title = span.title;
  span.dateTime = ts;
  span.textContent = node.closest('.session-transcript')
    ? date.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
    : span.title;
}

// statusDot renders the sidebar run-state indicator: a dim green dot when
// usher holds a warm-but-idle process ("live"), and a brighter pulsing dot
// while a turn is executing ("running"). Idle/undiscovered sessions get none.
export function statusDot(status) {
  if (status === 'running') return '<span class="running-dot executing" title="executing">●</span>';
  if (status === 'live') return '<span class="running-dot" title="process live">●</span>';
  return '';
}

const BACKEND_NAMES = {
  agy: 'Antigravity', claude: 'Claude Code', codex: 'Codex', dsh: 'DeepSeek Harness',
  kimi: 'Kimi Code', kiro: 'Kiro', 'kiro-legacy': 'Kiro Legacy',
  opencode: 'OpenCode', opencode2: 'OpenCode', pi: 'Pi',
};

export function backendName(backend, fallback = backend || 'Agent') {
  return Object.hasOwn(BACKEND_NAMES, backend) ? BACKEND_NAMES[backend] : fallback;
}

// Official assets are embedded locally. See ../icons-src/agent-sources.md.
const BACKEND_ICONS = {
  claude: 'claude.svg',
  codex: 'codex.png',
  pi: 'pi.svg',
  opencode2: 'opencode.svg',
  opencode: 'opencode.svg',
  dsh: 'dsh.svg',
  kiro: 'kiro.svg',
  'kiro-legacy': 'kiro.svg',
  agy: 'antigravity.svg',
  kimi: 'kimi.png',
};

export function backendMark(backend) {
  if (!Object.hasOwn(BACKEND_ICONS, backend)) {
    return '<svg class="backend-mark backend-mark--unknown" viewBox="0 0 24 24" aria-hidden="true" focusable="false">'
      + '<path d="M5 5h14v11h-8l-4 4v-4H5z" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linejoin="round"/></svg>';
  }
  return `<img class="backend-mark" src="/icons/agents/${BACKEND_ICONS[backend]}" alt="" aria-hidden="true">`;
}

// ---------- inline image lightbox ----------
// Click an inline image to view it full-size in an overlay. The <a href> stays
// as the fallback: ctrl/cmd/shift-click (and no-JS) opens it in a new tab.
function openLightbox(src) {
  let ov = document.getElementById('img-lightbox');
  if (!ov) {
    ov = document.createElement('div');
    ov.id = 'img-lightbox';
    ov.innerHTML = '<img alt=""><button type="button" aria-label="Close image">×</button>';
    ov.addEventListener('click', e => {
      if (e.target.tagName === 'IMG') ov.classList.toggle('zoomed');
      else ov.classList.remove('open');
    });
    document.body.appendChild(ov);
  }
  ov.classList.remove('zoomed');
  ov.querySelector('img').src = src;
  ov.classList.add('open');
  ov.scrollTo(0, 0);
}

document.addEventListener('click', (e) => {
  const a = e.target.closest('.tool-image a, .markdown-image a, a.prompt-image');
  if (!a) return;
  if (e.metaKey || e.ctrlKey || e.shiftKey) return; // let the new-tab default win
  e.preventDefault();
  openLightbox(a.getAttribute('href'));
});

document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  const ov = document.getElementById('img-lightbox');
  if (ov) ov.classList.remove('open');
});

// Only connected, complete Mermaid blocks need the renderer. Keep their
// original code for Copy, Raw mode and unsupported syntax.
let peleImport, pele;
let diagramID = 0;
customElements.define('sr-diagram', class extends HTMLElement {
  async connectedCallback() {
    if (this.firstChild) return;
    const source = this.previousElementSibling;
    if (!source?.matches('pre')) return;
    try {
      peleImport ??= import('./vendor/pele.js');
      pele = await peleImport;
      if (!this.isConnected || this.firstChild) return;
      const prefix = 'sr-diagram-' + (++diagramID) + '-';
      const {svg} = pele.render(source.textContent, {
        idPrefix: prefix, fontFamily: getComputedStyle(this).fontFamily,
        fontSize: 14, links: false, images: false,
      });
      const chat = this.closest('#chat-scroll');
      const position = readingPosition(chat);
      this.dataset.prefix = prefix;
      this.innerHTML = svg;
      this.tabIndex = 0;
      this.setAttribute('role', 'button');
      this.setAttribute('aria-label', 'Open diagram');
      source.hidden = true;
      this.onclick = () => { if (!getSelection()?.toString()) openDiagram(this); };
      this.onkeydown = e => {
        if (e.key !== 'Enter' && e.key !== ' ') return;
        e.preventDefault();
        openDiagram(this);
      };
      restoreReadingPosition(chat, position);
    } catch {
      if (!pele) peleImport = null;
    }
  }
});

function openDiagram(box) {
  const svg = box.querySelector('svg');
  if (!svg || !pele) return;
  let ov = document.getElementById('diagram-viewer');
  if (!ov) {
    ov = document.createElement('dialog');
    ov.id = 'diagram-viewer';
    ov.setAttribute('aria-label', 'Diagram viewer');
    ov.addEventListener('click', (e) => {
      if (!e.target.closest('svg, .pele-zoom')) ov.close();
    });
    ov.addEventListener('close', () => {
      ov.zoom?.destroy();
      ov.zoom = null;
      ov.replaceChildren();
    });
    document.body.appendChild(ov);
  }
  // A second copy of the ids would resolve marker/gradient refs to the inline one.
  const prefix = box.dataset.prefix;
  // pele wants the svg first; the close button is for touch, which has no Esc.
  ov.innerHTML = (prefix ? svg.outerHTML.replaceAll(prefix, 'v' + prefix) : svg.outerHTML) +
    '<button class="diagram-close" type="button" aria-label="Close diagram">×</button>';
  const big = ov.firstElementChild;
  const w = Number(big.getAttribute('width')) || 1;
  const h = Number(big.getAttribute('height')) || 1;
  // Fit the screen, upscaling a small diagram at most 2x.
  big.style.width = `min(100%, calc((100dvh - 4vh) * ${w} / ${h}), ${w * 2}px)`;
  if (!ov.open) ov.showModal();
  ov.focus(); // not the close button, which would show a focus ring unasked
  ov.zoom = pele.enableZoom(ov, { always: true, maxScale: 8 });
}
