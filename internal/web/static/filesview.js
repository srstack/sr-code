// usher SPA: lazy file tree panel on the session detail view.
//
// Read-only directory listing of the session's cwd, served one level at a
// time by GET /api/sessions/{id}/files?dir=<rel> (cwd-fenced, entry-capped,
// names/types only). Clicking a file swaps the panel body to a read-only
// preview from GET /api/sessions/{id}/file?path=<rel> (size-capped,
// binaries rejected). The side panel keeps the tree mounted while reading a
// file, preserving its expansion and scroll.

import { esc } from './state.js';
import { copyText } from './render.js';
import { highlightFileLines } from './files-highlight.js';
import { readingPosition, restoreReadingPosition, reviewRefs } from './conversation.js';

// One live panel at a time. showDetail re-mounts on every navigation and
// replaces `view` wholesale; async level fetches check the active view so a
// response landing after navigation can't write into a dead panel.
let view = null;
let toggleWired = false;

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
const fileNumber = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });
const compactLayout = matchMedia('(max-width: 720px)');

// Small inline-SVG set, one per extension class (14px strokes, currentColor).
const ICON_DOC = 'M4 1.5h5.5L12 4v9.5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V2.5a1 1 0 0 1 1-1zM9.5 1.5V4H12';
const svg = (inner, w) =>
  `<svg viewBox="0 0 16 16" width="${w || 14}" height="${w || 14}" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
const ICONS = {
  dirClosed: svg('<path d="M2 4.2a1 1 0 0 1 1-1h3.1L8 5.1h5a1 1 0 0 1 1 1v5.7a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1z"/>'),
  dirOpen: svg('<path d="M2 4.2a1 1 0 0 1 1-1h3.1L8 5.1h5a1 1 0 0 1 1 1v.9"/><path d="M2 12.4 4.1 7.2a1 1 0 0 1 .9-.6h9.2l-2 5.2a1 1 0 0 1-1 .6H3a1 1 0 0 1-1-.9z"/>'),
  file: svg(`<path d="${ICON_DOC}"/>`),
  md: svg(`<path d="${ICON_DOC}"/><path d="M5.5 8.2h5M5.5 10.6h5"/>`),
  sh: svg(`<path d="${ICON_DOC}"/><path d="M5.4 8.2 6.9 9.7 5.4 11.2M8 11.4h2.6"/>`),
  go: svg(`<path d="${ICON_DOC}"/><text x="7.4" y="11.4" font-size="5" text-anchor="middle" fill="currentColor" stroke="none">go</text>`),
  json: svg(`<path d="${ICON_DOC}"/><text x="7.4" y="11.4" font-size="5.5" text-anchor="middle" fill="currentColor" stroke="none">{}</text>`),
  image: svg('<rect x="2" y="3" width="12" height="10" rx="1"/><circle cx="5.6" cy="6.4" r="1.1"/><path d="M2.5 11.5 6 8l2.4 2.4L10.5 8l3 3"/>'),
  reload: svg('<path d="M13.5 8a5.5 5.5 0 1 1-1.6-3.9M13.5 2.2v2.6H10.9"/>', 13),
  back: svg('<path d="M9.5 3.5 5 8l4.5 4.5M5.5 8h8"/>', 13),
  close: svg('<path d="m4 4 8 8m0-8-8 8"/>', 15),
  expand: svg('<path d="M3 7V3h4m2 10h4V9M3 3l4 4m2 2 4 4"/>', 16),
  restore: svg('<path d="M7 3v4H3m6 6V9h4M3 3l4 4m2 2 4 4"/>', 16),
  chevron: svg('<path d="m6 4 4 4-4 4"/>', 12),
  search: svg('<circle cx="7" cy="7" r="4"/><path d="m10 10 3 3"/>', 15),
};

// The legacy preference belongs to the tree, never to the code reader.
const TREE = { key: 'usher.files.width', min: 160 };
const PREVIEW = { key: 'usher.files.previewWidth', min: 320 };
const MIN_CHAT = 360;

function compactPanel(panel) {
  return compactLayout.matches || panel.parentElement.clientWidth < MIN_CHAT + PREVIEW.min;
}

function formatSize(bytes) {
  if (!Number.isFinite(bytes)) return '';
  if (bytes < 1024) return fileNumber.format(bytes) + ' B';
  if (bytes < 1048576) return fileNumber.format(bytes / 1024) + ' KiB';
  if (bytes < 1073741824) return fileNumber.format(bytes / 1048576) + ' MiB';
  return fileNumber.format(bytes / 1073741824) + ' GiB';
}

// iconFor picks the extension class for a file entry. Anything that isn't a
// regular file ("other": escaping symlinks, sockets, …) gets the generic icon.
function iconFor(entry) {
  if (entry.type !== 'file') return ICONS.file;
  const name = entry.name;
  const dot = name.lastIndexOf('.');
  const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
  if (ext === 'md' || ext === 'markdown') return ICONS.md;
  if (ext === 'sh' || ext === 'bash' || ext === 'zsh') return ICONS.sh;
  if (ext === 'go') return ICONS.go;
  if (ext === 'json') return ICONS.json;
  if (ext === 'png' || ext === 'jpg' || ext === 'jpeg' || ext === 'gif' || ext === 'webp' || ext === 'svg' || ext === 'ico') return ICONS.image;
  return ICONS.file;
}

// setupFilesPanel mounts the panel into the detail view's #files-panel aside
// and reveals the persistent header toggle. Called once per showDetail mount.
export function setupFilesPanel(id, cwd, appendQuote) {
  const panel = document.getElementById('files-panel');
  const toggle = document.getElementById('files-toggle');
  if (!panel) return;
  if (view && view.ro) view.ro.disconnect();

  // Root path header: directory portion greyed, last segment full ink.
  const clean = (cwd || '').replace(/\/+$/, '');
  const idx = clean.lastIndexOf('/');
  const dirPart = idx >= 0 ? clean.slice(0, idx + 1) : '';
  const basePart = clean ? (idx >= 0 ? clean.slice(idx + 1) : clean) : '/';
  panel.innerHTML = `
    <div class="files-resizer" role="separator" tabindex="0" aria-controls="files-panel"
      aria-orientation="vertical" aria-label="Resize files panel"
      title="Drag to resize. Double-click to reset."></div>
    <div class="files-head">
      <span class="files-heading-icon">${ICONS.dirClosed}</span>
      <div class="files-heading">
        <strong>Files</strong>
        <span class="files-root" title="${esc(cwd || '')}"><span class="files-root-dir">${esc(dirPart)}</span><span class="files-root-base">${esc(basePart)}</span></span>
      </div>
      <button type="button" class="files-iconbtn files-reload" title="Refresh file list" aria-label="Refresh file list">${ICONS.reload}</button>
      <button type="button" class="files-iconbtn files-close" title="Close files" aria-label="Close files">${ICONS.close}</button>
    </div>
    <div class="files-workspace">
      <div class="files-browser">
        <div class="files-filter-row">${ICONS.search}<input type="search" class="files-filter" placeholder="Filter loaded files…" aria-label="Filter loaded files"></div>
        <div class="files-tree"></div>
      </div>
      <div class="files-preview" hidden>
        <div class="files-preview-head">
          <button type="button" class="files-iconbtn files-back" title="Back to file list" aria-label="Back to file list">${ICONS.back}</button>
          <span class="files-preview-icon"></span>
          <div class="files-preview-title">
            <strong class="files-preview-name"></strong>
            <span class="files-preview-path"></span>
          </div>
          <button type="button" class="files-iconbtn files-expand" title="Expand preview" aria-label="Expand preview">${ICONS.expand}</button>
        </div>
        <div class="files-preview-bar">
          <div class="files-modes" role="group" aria-label="File view">
            <button type="button" class="files-mode" data-mode="recorded" aria-pressed="false" hidden>Turn patch</button>
            <button type="button" class="files-mode" data-mode="source" aria-pressed="true">Source</button>
            <button type="button" class="files-mode" data-mode="diff" aria-pressed="false">Diff vs HEAD</button>
          </div>
          <div class="files-preview-tools">
            <button type="button" class="files-textbtn files-wrap" title="Wrap long lines" aria-pressed="false">Wrap</button>
            <button type="button" class="files-textbtn files-copy-path" title="Copy workspace-relative path">Copy path</button>
            <button type="button" class="files-textbtn files-copy" title="Copy displayed text" disabled>Copy text</button>
          </div>
        </div>
        <div class="files-review" hidden>
          <span>Select changed lines</span>
          <button type="button" disabled>Add to draft</button>
        </div>
        <div class="files-preview-body" tabindex="0" role="region" aria-label="File contents"></div>
        <div class="files-preview-footer">
          <span class="files-preview-lines"></span>
          <span class="files-preview-note" title="Showing the available portion of this file" hidden>Partial preview</span>
          <span class="files-preview-size"></span>
        </div>
      </div>
    </div>
  `;

  const widths = new Map();
  try {
    for (const mode of [TREE, PREVIEW]) {
      const width = Number(localStorage.getItem(mode.key));
      if (Number.isFinite(width) && width >= mode.min) widths.set(mode, width);
    }
  } catch {/* private mode */}

  view = {
    id,
    panel,
    widths,
    maximized: false,
    resizer: panel.querySelector('.files-resizer'),
    expandBtn: panel.querySelector('.files-expand'),
    filterEl: panel.querySelector('.files-filter'),
    treeEl: panel.querySelector('.files-tree'),
    rootEl: panel.querySelector('.files-root'),
    chatCol: panel.parentElement.querySelector('.detail-col'),
    closeBtn: panel.querySelector('.files-close'),
    backBtn: panel.querySelector('.files-back'),
    modes: panel.querySelector('.files-modes'),
    previewEl: panel.querySelector('.files-preview'),
    previewIcon: panel.querySelector('.files-preview-icon'),
    previewName: panel.querySelector('.files-preview-name'),
    previewPath: panel.querySelector('.files-preview-path'),
    previewSize: panel.querySelector('.files-preview-size'),
    previewLines: panel.querySelector('.files-preview-lines'),
    review: panel.querySelector('.files-review'),
    previewBody: panel.querySelector('.files-preview-body'),
    previewNote: panel.querySelector('.files-preview-note'),
    wrapBtn: panel.querySelector('.files-wrap'),
    wrap: { diff: true, recorded: true },
    copyBtn: panel.querySelector('.files-copy'),
    copyPathBtn: panel.querySelector('.files-copy-path'),
    previewText: '',
    returnPath: '',
    previewReq: 0, // bumped per open/close so stale fetches can't write
    expanded: new Set(), // relative dir paths; survives reload, not navigation
    levels: new Map(),   // path → {status:'loading'} | {status:'error', error} | {status:'ready', entries, truncated}
    lastTreeHTML: '',
    ro: null,
  };

  const mounted = view;
  const add = mounted.review.querySelector('button');
  mounted.previewBody.addEventListener('click', event => {
    const line = event.target.closest('.files-pick');
    if (!line || mounted !== view) return;
    line.setAttribute('aria-pressed', String(line.getAttribute('aria-pressed') !== 'true'));
    const count = mounted.previewBody.querySelectorAll('.files-pick[aria-pressed="true"]').length;
    add.disabled = !count;
    add.textContent = count ? 'Add to draft (' + count + ')' : 'Add to draft';
  });
  add.onclick = () => {
    if (mounted !== view) return;
    const selected = mounted.previewBody.querySelectorAll('.files-pick[aria-pressed="true"]');
    const lines = Array.from(selected, button => button.dataset.ref + '  ' + button.nextElementSibling.textContent);
    if (!lines.length) return;
    const label = mounted.mode === 'recorded' ? 'recorded patch' : 'diff vs HEAD';
    appendQuote(mounted.returnPath + ' (' + label + ')\n' + lines.join('\n'), () => {
      selected.forEach(button => button.setAttribute('aria-pressed', 'false'));
      add.disabled = true;
      add.textContent = 'Add to draft';
      returnToDraft(mounted);
    });
  };
  mounted.chatCol.addEventListener('review-file', e => {
    if (view !== mounted) return;
    setOpen(true);
    openFile(e.detail.path, e.detail.patches);
  });
  view.treeEl.addEventListener('click', (e) => {
    if (view !== mounted) return;
    const dir = e.target.closest('.files-dir');
    if (dir) {
      if (view.filterEl.value.trim()) revealDirectory(dir.dataset.path);
      else toggleDir(dir.dataset.path);
      return;
    }
    const file = e.target.closest('.files-file');
    if (file && file.dataset.path) openFile(file.dataset.path);
  });
  view.filterEl.addEventListener('input', renderTree);
  panel.querySelector('.files-reload').addEventListener('click', reload);
  view.closeBtn.addEventListener('click', () => setOpen(false, true));
  panel.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || event.target === mounted.filterEl && mounted.filterEl.value) return;
    event.preventDefault();
    if (mounted.maximized) maximizePreview(mounted, false);
    else if (!mounted.previewEl.hidden) closePreview();
    else setOpen(false, true);
  });
  view.backBtn.addEventListener('click', closePreview);
  view.expandBtn.addEventListener('click', () => maximizePreview(mounted, !mounted.maximized));
  view.modes.addEventListener('click', (event) => {
    const button = event.target.closest('.files-mode');
    if (button && button.getAttribute('aria-pressed') !== 'true') loadFileView(mounted, button.dataset.mode);
  });
  view.wrapBtn.addEventListener('click', () => {
    mounted.wrap[mounted.mode] = !mounted.previewBody.classList.contains('is-wrapped');
    applyWrap(mounted);
  });
  wireCopyButton(view.copyBtn, mounted, () => mounted.previewText);
  wireCopyButton(view.copyPathBtn, mounted, () => mounted.returnPath);
  wireResizer(mounted);

  // Fade the clipped START of the root path when it overflows. The element
  // is scrolled to its end (scrollLeft clamps even with overflow:hidden), so
  // the tail — the meaningful part of the path — stays visible.
  const measureRootClip = () => {
    const v = view;
    if (!v || !v.rootEl || v.rootEl.closest('.files-panel').hidden) return;
    const el = v.rootEl;
    el.scrollLeft = el.scrollWidth;
    if (el.scrollWidth > el.clientWidth + 1) el.dataset.clipped = 'start';
    else delete el.dataset.clipped;
  };
  if (typeof ResizeObserver !== 'undefined') {
    view.ro = new ResizeObserver(entries => {
      if (view !== mounted) return;
      if (entries.some(entry => entry.target === panel.parentElement)) layoutPanel(mounted);
      if (!panel.hidden && !mounted.previewEl.hidden && entries.some(entry => entry.target === panel)) {
        applyWrap(mounted);
      }
      measureRootClip();
    });
    view.ro.observe(panel.parentElement);
    view.ro.observe(panel);
    view.ro.observe(view.rootEl);
  }

  if (toggle) {
    toggle.hidden = false;
    if (!toggleWired) {
      toggleWired = true;
      toggle.addEventListener('click', () => {
        setOpen(toggle.getAttribute('aria-pressed') !== 'true', true);
      });
    }
  }
  let open = false;
  try { open = !compactPanel(panel) && localStorage.getItem('usher.files.open') === '1'; } catch {/* private mode */}
  setOpen(open);
}

function wireCopyButton(button, v, getText) {
  const label = button.textContent;
  button.dataset.label = label;
  let feedback;
  button.addEventListener('click', async () => {
    const request = v.previewReq;
    const copied = await copyText(getText());
    if (request !== v.previewReq) return;
    button.textContent = copied ? 'Copied' : 'Copy failed';
    clearTimeout(feedback);
    feedback = setTimeout(() => {
      if (request === v.previewReq) button.textContent = label;
    }, 1400);
  });
}

function setOpen(open, restoreFocus = false) {
  const v = view;
  if (!v) return;
  const toggle = document.getElementById('files-toggle');
  const compact = compactPanel(v.panel);
  if (!compact) {
    try { localStorage.setItem('usher.files.open', open ? '1' : '0'); } catch {/* private mode */}
  }
  if (toggle) toggle.setAttribute('aria-pressed', open ? 'true' : 'false');
  layoutPanel(v, open);
  if (restoreFocus && (!open || compact)) {
    (open ? v.closeBtn : toggle)?.focus({ preventScroll: true });
  }
  if (open && !v.levels.size) fetchLevel('');
}

function maximizePreview(v, maximized) {
  v.maximized = maximized;
  layoutPanel(v);
}

// Keep the requested width even when a smaller window or a wider workspace
// sidebar temporarily limits the split. Only user actions save a preference.
function layoutPanel(v, open = !v.panel.hidden) {
  if (!open && v.panel.hidden) return;
  const chat = v.chatCol.querySelector('.session-transcript');
  const position = readingPosition(chat);
  const restoreLine = rememberLine(v.previewBody);
  const compact = compactPanel(v.panel);
  if (!open || v.previewEl.hidden || compact) v.maximized = false;
  v.panel.hidden = !open;
  v.panel.classList.toggle('is-overlay', compact || v.maximized);
  v.chatCol.inert = open && (compact || v.maximized);
  v.expandBtn.hidden = compact;
  const label = v.maximized ? 'Restore split view' : 'Expand preview';
  if (v.expandBtn.title !== label) {
    v.expandBtn.title = label;
    v.expandBtn.setAttribute('aria-label', label);
    v.expandBtn.innerHTML = v.maximized ? ICONS.restore : ICONS.expand;
  }
  if (v.chatCol.inert) {
    // Resize with the split view so we capture the old line before reflow.
    v.panel.style.setProperty('--files-width', v.panel.parentElement.clientWidth + 'px');
  } else if (open) {
    const mode = v.previewEl.hidden ? TREE : PREVIEW;
    applyWidth(v, mode, v.widths.get(mode));
  }
  restoreReadingPosition(chat, position);
  if (open) restoreLine();
}

function applyWidth(v, mode, requested) {
  const room = v.panel.parentElement.clientWidth;
  const max = room - MIN_CHAT;
  const fallback = mode === TREE ? 304 : room * 0.6;
  const width = Math.min(max, Math.max(mode.min, Math.round(requested ?? fallback)));
  v.panel.style.setProperty('--files-width', width + 'px');
  v.resizer.setAttribute('aria-valuemin', mode.min);
  v.resizer.setAttribute('aria-valuemax', max);
  v.resizer.setAttribute('aria-valuenow', width);
  return width;
}

// toggleDir expands a directory (fetching its level lazily on first expand)
// or collapses it. Collapsing keeps the loaded level, so a re-expand is
// instant; re-expanding a failed level retries the fetch.
function toggleDir(path) {
  const v = view;
  if (!v) return;
  if (v.expanded.has(path)) {
    v.expanded.delete(path);
    renderTree();
    return;
  }
  v.expanded.add(path);
  const lvl = v.levels.get(path);
  if (lvl && lvl.status === 'ready') renderTree();
  else fetchLevel(path);
}

// reload drops every fetched level but keeps the expanded set, then re-fetches
// root plus each expanded directory in parallel.
function reload() {
  const v = view;
  if (!v) return;
  v.levels = new Map();
  v.lastTreeHTML = '';
  fetchLevel('');
  for (const p of v.expanded) fetchLevel(p);
}

async function fetchLevel(path) {
  const v = view;
  if (!v) return;
  const levels = v.levels;
  const pending = { status: 'loading' };
  const current = () => view === v && v.levels === levels && levels.get(path) === pending;
  levels.set(path, pending);
  renderTree();
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(v.id) + '/files?dir=' + encodeURIComponent(path));
    const body = await res.json().catch(() => ({}));
    if (!current()) return;
    if (!res.ok) {
      // The server's 400 reason ("not a directory", "outside workspace", …)
      // is shown plainly as the level's content.
      view.levels.set(path, { status: 'error', error: body.error || ('HTTP ' + res.status) });
    } else {
      const entries = (body.entries || []).slice().sort((a, b) => {
        const ad = a.type === 'directory' ? 0 : 1;
        const bd = b.type === 'directory' ? 0 : 1;
        return ad - bd || collator.compare(a.name, b.name);
      });
      view.levels.set(path, { status: 'ready', entries, truncated: !!body.truncated });
    }
  } catch (e) {
    if (!current()) return;
    view.levels.set(path, { status: 'error', error: String((e && e.message) || e) });
  }
  renderTree();
}

function renderTree() {
  const v = view;
  if (!v || !v.treeEl.isConnected) return;
  const filter = v.filterEl.value.trim().toLocaleLowerCase();
  const html = filter ? filteredHTML(v, filter) : levelHTML('', 0);
  // innerHTML cache: skip the write when nothing changed (rebuilds restart
  // CSS transitions and reset hover states for no reason).
  if (html === v.lastTreeHTML) return;
  v.lastTreeHTML = html;
  const focus = v.treeEl.contains(document.activeElement) ? document.activeElement.dataset.path : '';
  v.treeEl.innerHTML = html;
  if (focus) focusFileRow(v, focus);
}

function filteredHTML(v, filter) {
  const matches = [];
  for (const [dir, level] of v.levels) {
    if (level.status !== 'ready') continue;
    for (const entry of level.entries) {
      const path = dir ? dir + '/' + entry.name : entry.name;
      if (path.toLocaleLowerCase().includes(filter)) matches.push({ dir, path, entry });
    }
  }
  matches.sort((a, b) => collator.compare(a.path, b.path));
  return matches.length
    ? matches.map(({dir, entry}) => rowHTML(entry, dir, 0, true)).join('')
    : '<div class="files-note">No matching loaded files.</div>';
}

function focusFileRow(v, path) {
  const row = [...v.treeEl.querySelectorAll('button[data-path]')].find(item => item.dataset.path === path);
  row?.focus({preventScroll: true});
  return row;
}

function revealDirectory(path) {
  const v = view;
  v.filterEl.value = '';
  const pieces = path.split('/');
  for (let i = 1; i <= pieces.length; i++) v.expanded.add(pieces.slice(0, i).join('/'));
  if (v.levels.get(path)?.status === 'ready') renderTree();
  else fetchLevel(path);
  focusFileRow(v, path);
}

function levelHTML(path, depth) {
  const v = view;
  const lvl = v.levels.get(path);
  if (!lvl || lvl.status === 'loading') {
    return `<div class="files-note" role="status" style="--depth:${depth}">Loading files…</div>`;
  }
  if (lvl.status === 'error') {
    return `<div class="files-note files-error" style="--depth:${depth}">${esc(lvl.error)}</div>`;
  }
  let html = lvl.entries.map(e => rowHTML(e, path, depth)).join('');
  if (!lvl.entries.length) {
    html = `<div class="files-note" style="--depth:${depth}">This folder is empty.</div>`;
  }
  if (lvl.truncated) {
    html += `<div class="files-note" style="--depth:${depth}">Showing the first ${lvl.entries.length} entries.</div>`;
  }
  return html;
}

function rowHTML(entry, parentPath, depth, filtered = false) {
  const v = view;
  const childPath = parentPath ? parentPath + '/' + entry.name : entry.name;
  const name = `<span class="files-name">${esc(entry.name)}${filtered && parentPath ? `<small>${esc(parentPath)}</small>` : ''}</span>`;
  const attrs = `data-path="${esc(childPath)}" title="${esc(childPath)}" style="--depth:${Math.min(depth, 8)}"`;
  if (entry.type === 'directory') {
    const open = v.expanded.has(childPath);
    let html = `<button type="button" class="files-row files-dir" ${attrs} ${filtered ? '' : `aria-expanded="${open}"`}>` +
      `<span class="files-disclosure">${ICONS.chevron}</span>` + (open ? ICONS.dirOpen : ICONS.dirClosed) +
      name + '</button>';
    if (open && !filtered) html += levelHTML(childPath, depth + 1);
    return html;
  }
  const isFile = entry.type === 'file';
  const current = v.returnPath === childPath ? 'aria-current="true"' : '';
  const size = isFile ? `<span class="files-entry-size" aria-hidden="true">${formatSize(entry.size ?? 0)}</span>` : '';
  return `<button type="button" class="files-row files-file" ${attrs} ${current} ${isFile ? '' : 'disabled'}>` +
    '<span class="files-disclosure"></span>' + iconFor(entry) + name + size + '</button>';
}

function wireResizer(v) {
  const handle = v.resizer;
  const mode = () => v.previewEl.hidden ? TREE : PREVIEW;
  function save(target, width) {
    if (width == null) v.widths.delete(target);
    else v.widths.set(target, width);
    try {
      if (width == null) localStorage.removeItem(target.key);
      else localStorage.setItem(target.key, String(width));
    } catch {/* private mode */}
  }
  function reset() {
    save(mode(), null);
    layoutPanel(v);
  }
  handle.addEventListener('dblclick', reset);
  handle.addEventListener('keydown', e => {
    const step = e.shiftKey ? 96 : 32;
    const width = v.panel.offsetWidth;
    const sizes = {
      ArrowLeft: width + step, ArrowRight: width - step,
      Home: mode().min, End: v.panel.parentElement.clientWidth - MIN_CHAT,
    };
    if (e.key === 'Enter') reset();
    else if (Object.hasOwn(sizes, e.key)) {
      const target = mode();
      const width = Math.max(target.min, Math.min(sizes.End, sizes[e.key]));
      save(target, width);
      layoutPanel(v);
    } else return;
    e.preventDefault();
  });
  handle.addEventListener('pointerdown', e => {
    if (e.button !== 0 || !e.isPrimary) return;
    e.preventDefault();
    handle.focus({preventScroll: true});
    handle.setPointerCapture(e.pointerId);
    handle.classList.add('is-dragging');
    const target = mode();
    const start = v.panel.offsetWidth;
    const chat = v.chatCol.querySelector('.session-transcript');
    const position = readingPosition(chat);
    const restoreLine = rememberLine(v.previewBody);
    let width;
    const move = event => {
      if (event.pointerId !== e.pointerId || v.chatCol.inert) return;
      width = applyWidth(v, target, start + e.clientX - event.clientX);
    };
    const finish = event => {
      if (event.pointerId !== e.pointerId) return;
      handle.removeEventListener('pointermove', move);
      handle.removeEventListener('pointerup', finish);
      handle.removeEventListener('lostpointercapture', finish);
      handle.classList.remove('is-dragging');
      if (event.type === 'pointerup' && width != null && width !== start && !v.chatCol.inert) {
        save(target, width);
      } else layoutPanel(v);
      restoreReadingPosition(chat, position);
      restoreLine();
    };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', finish);
    handle.addEventListener('lostpointercapture', finish);
  });
}

function paintFileContents(v, diff = false) {
  const chunks = v.previewText.split(/(\r\n|\n|\r)/);
  const refs = diff && v.chatCol.querySelector('.session-dock #prompt:not(:disabled):not([readonly])')
    ? (v.mode === 'recorded' ? v.patches.flatMap(patch => [...reviewRefs(patch), '']) : reviewRefs(v.previewText))
    : [];
  v.review.hidden = !refs.some(Boolean);
  v.previewBody.classList.toggle('has-review', !v.review.hidden);
  const highlighted = diff ? null : highlightFileLines(v.previewText, v.returnPath);
  const lines = [];
  for (let i = 0; i < chunks.length; i += 2) {
    const line = chunks[i];
    if (!line && i === chunks.length - 1) break;
    // Separate line breaks from the numbered spans, keeping the original
    // text selectable and aligning the number with the start of wrapped lines.
    const eol = (chunks[i + 1] || '').replace(/\r/g, '&#13;');
    let kind = '';
    if (diff) {
      if (line.startsWith('@@ ')) kind = ' files-diff-hunk';
      else if (line.startsWith('+')) kind = ' files-diff-add';
      else if (line.startsWith('-')) kind = ' files-diff-remove';
    }
    const html = highlighted?.[i / 2] ?? esc(line);
    const ref = refs[lines.length];
    const gutter = ref
      ? `<button class="files-pick" type="button" aria-pressed="false" aria-label="Select ${ref}, row ${lines.length + 1}" title="${ref}" data-ref="${ref}"></button>`
      : '<span class="files-line-no" aria-hidden="true"></span>';
    lines.push(`<span class="files-source-line${kind}" data-line="${lines.length + 1}">${gutter}<span class="files-line-text">${html}</span></span>${eol}`);
  }
  if (!lines.length) showPreviewMessage(v, 'This file is empty.');
  else v.previewBody.innerHTML = `<pre class="files-source">${lines.join('')}</pre>`;
  v.previewLines.textContent = fileNumber.format(lines.length) + (lines.length === 1 ? ' line' : ' lines');
}

function showPreviewMessage(v, message, error = false) {
  const note = document.createElement('p');
  note.className = 'files-preview-message' + (error ? ' files-error' : '');
  note.setAttribute('role', 'status');
  note.textContent = message;
  v.previewBody.replaceChildren(note);
}

// Selection keeps the tree mounted while the read-only preview loads.
function openFile(path, patches = []) {
  const v = view;
  if (!v) return;
  v.returnPath = path;
  v.patches = patches;
  v.modes.querySelector('[data-mode="recorded"]').hidden = !patches.length;
  v.panel.classList.add('has-preview');
  v.previewEl.hidden = false;
  layoutPanel(v);
  const slash = path.lastIndexOf('/');
  const name = path.slice(slash + 1);
  v.previewIcon.innerHTML = iconFor({type: 'file', name});
  v.previewName.textContent = name;
  v.previewName.title = name;
  v.previewPath.textContent = slash < 0 ? 'Workspace root' : path.slice(0, slash);
  v.previewPath.title = path;
  v.copyPathBtn.textContent = v.copyPathBtn.dataset.label;
  renderTree();
  v.backBtn.focus({preventScroll: true});
  loadFileView(v, patches.length ? 'recorded' : 'source');
}

// A pixel scroll offset drifts to a different source line when lines rewrap.
// Track the top visible row once per gesture, even in a very long file.
function rememberLine(body) {
  if (!body.scrollTop) return () => {};
  const rect = body.getBoundingClientRect();
  const row = document.elementFromPoint(rect.left + 24, rect.top + 1)
    ?.closest('.files-source-line');
  if (!row || !body.contains(row)) return () => {};
  const offset = row.getBoundingClientRect().top - rect.top;
  return () => {
    if (!row.getClientRects().length) return;
    const bounds = row.getBoundingClientRect();
    body.scrollTop += bounds.top - body.getBoundingClientRect().top - Math.max(offset, 1 - bounds.height);
  };
}

// Soft-wrap narrow source panes until the reader explicitly toggles Wrap.
function applyWrap(v) {
  const wrap = v.wrap[v.mode] ?? (v.panel.clientWidth < 640);
  if (v.previewBody.classList.contains('is-wrapped') === wrap) return;
  const restoreLine = rememberLine(v.previewBody);
  v.previewBody.classList.toggle('is-wrapped', wrap);
  v.wrapBtn.setAttribute('aria-pressed', String(wrap));
  restoreLine();
}

async function loadFileView(v, mode) {
  const req = ++v.previewReq;
  const path = v.returnPath;
  const diff = mode !== 'source';
  v.mode = mode;
  for (const button of v.modes.querySelectorAll('.files-mode')) {
    button.setAttribute('aria-pressed', String(button.dataset.mode === mode));
  }
  v.review.hidden = true;
  const add = v.review.querySelector('button');
  add.disabled = true;
  add.textContent = 'Add to draft';
  v.previewBody.classList.toggle('files-diff', diff);
  applyWrap(v);
  v.previewSize.textContent = '';
  v.previewLines.textContent = '';
  v.previewText = '';
  v.copyBtn.disabled = true;
  v.copyBtn.textContent = v.copyBtn.dataset.label;
  showPreviewMessage(v, 'Loading preview…');
  v.previewNote.hidden = true;
  if (mode === 'recorded') {
    // These are chronological excerpts, not a reconstructed net diff.
    v.previewText = v.patches.join('\n\n');
    paintFileContents(v, true);
    v.previewLines.textContent = v.patches.length === 1 ? 'Recorded patch' : v.patches.length + ' recorded patches';
    v.previewNote.hidden = !v.patches.some(p => p.includes('… (truncated)'));
    v.previewBody.scrollTop = v.previewBody.scrollLeft = 0;
    v.copyBtn.disabled = false;
    return;
  }
  try {
    const params = new URLSearchParams({path});
    if (diff) params.set('view', 'diff');
    const res = await fetch('/api/sessions/' + encodeURIComponent(v.id) + '/file?' + params);
    const body = await res.json().catch(() => ({}));
    if (view !== v || v.previewReq !== req) return;
    if (!res.ok) {
      // The server's reason ("not a regular file", "binary file", …) is
      // shown plainly as the preview's content.
      showPreviewMessage(v, body.error || ('HTTP ' + res.status), true);
      return;
    }
    v.previewText = body.content || '';
    if (diff) {
      if (v.previewText) paintFileContents(v, true);
      else showPreviewMessage(v, body.baseline === 'new' ? 'New empty file.' : 'No changes from HEAD.');
      v.previewLines.textContent = body.baseline === 'new' ? 'New file' : 'Changes from HEAD';
    } else paintFileContents(v);
    v.previewBody.scrollTop = v.previewBody.scrollLeft = 0;
    v.copyBtn.disabled = !v.previewText;
    v.previewSize.textContent = formatSize(body.size);
    v.previewNote.hidden = !body.truncated;
  } catch (e) {
    if (view !== v || v.previewReq !== req) return;
    showPreviewMessage(v, String((e && e.message) || e), true);
  }
}

// Patch line numbers describe the displayed diff, never source coordinates.
export function fileQuote(range) {
  const v = view;
  if (!v || v.panel.hidden || v.previewEl.hidden || !v.previewBody.contains(range.commonAncestorContainer)) return;
  const source = v.previewBody.querySelector('.files-source');
  if (!source?.contains(range.commonAncestorContainer) || !range.toString().trim()) return;
  // A range can end between numbered spans or on their newline text nodes.
  function lineAt(node, offset, end) {
    if (node === source) node = source.childNodes[end ? offset - 1 : offset];
    if (node?.parentElement === source && node.nodeType === Node.TEXT_NODE) {
      node = end ? node.previousElementSibling : node.nextElementSibling;
    }
    const el = node?.nodeType === Node.ELEMENT_NODE ? node : node?.parentElement;
    return el?.closest('.files-source-line')?.dataset.line;
  }
  const start = lineAt(range.startContainer, range.startOffset, false);
  const end = lineAt(range.endContainer, range.endOffset, true);
  if (!start || !end) return;
  const lines = start === end ? start : start + '-' + end;
  const label = v.mode === 'recorded' ? 'recorded patch' : 'diff vs HEAD';
  const ref = v.mode === 'source' ? v.returnPath + ':' + lines : v.returnPath + ' (' + label + ', lines ' + lines + ')';
  return {
    text: ref + '\n' + range.toString(),
    onQuote() { returnToDraft(v); },
  };
}

function returnToDraft(v) {
  if (compactPanel(v.panel)) setOpen(false);
  else if (v.maximized) maximizePreview(v, false);
}

function closePreview() {
  const v = view;
  if (!v) return;
  v.previewReq++; // cancel any in-flight preview fetch
  v.previewEl.hidden = true;
  v.panel.classList.remove('has-preview');
  layoutPanel(v);
  renderTree();
  if (!focusFileRow(v, v.returnPath)) v.filterEl.focus({preventScroll: true});
}

// The header toggle is persistent chrome (index.html) but only meaningful on
// session detail routes; hide it everywhere else. The detail mount re-shows
// it via setupFilesPanel (hashchange fires before the route re-renders).
window.addEventListener('hashchange', () => {
  if (location.hash.startsWith('#/s/')) return;
  const toggle = document.getElementById('files-toggle');
  if (toggle) toggle.hidden = true;
  if (view && view.ro) view.ro.disconnect();
  view = null;
});
