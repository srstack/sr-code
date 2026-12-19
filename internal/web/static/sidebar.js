// usher SPA: sidebar rendering, kebab popover, toggle, settings menu.

import {
  imeKey, esc, fetchSessions,
  isUnread, markRead,
  getLastSessions, setLastSessions,
  updateTabBadge,
  registerRenderSidebarSessions,
  refreshSubtitle, currentDetailId,
  editorUrl, pendingPermissionCount,
} from './state.js';
import { statusDot, backendMark } from './render.js';
import { subagentTree, shortAgentID } from './subagents.js';
import { loadList } from './list.js';

// --- sidebar-private state ---
// Last sidebar HTML written to the DOM. The sidebar re-polls every 5s; skipping
// the innerHTML rewrite when nothing changed keeps the live-dot CSS animation
// from restarting (jumping back to its bright peak) on every poll.
const lastSessionSections = new Map();
const subagentExpanded = new Set();
let activeChildID;
let tree = subagentTree([]);
export function parentOf(id) { return tree.parent.get(id); }
const workspaceList = document.getElementById('sidebar-sessions');
const reorderWorkspaces = document.getElementById('sidebar-reorder');
const WORKSPACE_ORDER_KEY = 'usher.workspaceOrder';
let workspaceOrder = [];
try {
  const savedOrder = JSON.parse(localStorage.getItem(WORKSPACE_ORDER_KEY) || '[]');
  if (Array.isArray(savedOrder)) {
    workspaceOrder = [...new Set(savedOrder.filter(cwd => typeof cwd === 'string'))];
  }
} catch {/* private mode or corrupt preference */}

// Discovery sorts by last user input and falls back to the last event when
// the input timestamp is missing, including transcripts with Go's zero time.
const recencyKey = s => {
  const input = Date.parse(s.last_input_at);
  return input > 0 ? input : (Date.parse(s.last_event_at) || 0);
};
const byRecent = (a, b) => recencyKey(b) - recencyKey(a) || a.id.localeCompare(b.id);

function paintHTML(id, html) {
  const element = document.getElementById(id);
  if (!element || lastSessionSections.get(id) === html) return;
  lastSessionSections.set(id, html);
  element.innerHTML = html;
}

// Keep labels short while distinguishing workspaces that share a folder name.
function workspaceLabels(paths) {
  const partsByPath = new Map();
  const suffixCounts = new Map();
  for (const path of paths) {
    const parts = path.split(/[\\/]/).filter(Boolean);
    partsByPath.set(path, parts);
    for (let start = parts.length - 1; start >= 0; start--) {
      const suffix = parts.slice(start).join('/');
      suffixCounts.set(suffix, (suffixCounts.get(suffix) || 0) + 1);
    }
  }
  return new Map([...partsByPath].map(([path, parts]) => {
    for (let start = parts.length - 1; start >= 0; start--) {
      const suffix = parts.slice(start).join('/');
      if (suffixCounts.get(suffix) === 1) return [path, suffix];
    }
    return [path, path];
  }));
}

// ---------- Sidebar ----------
//
// Polled every 5s independently of the active route.

export async function loadSidebar() {
  try {
    const sessions = (await fetchSessions()) || [];
    // Cache the FULL list (incl. subagents): markRead() re-renders the
    // sidebar from this cache on selection, and it must still see subagents
    // or expanded child rows would blink out until the next poll. Unread
    // bookkeeping stays root-only — subagents are read-only and never run.
    const previous = tree.byId.get(currentDetailId);
    const previousOwner = parentOf(currentDetailId);
    setLastSessions(sessions);
    renderSidebarSessions(sessions);
    const current = tree.byId.get(currentDetailId);
    // Some child logs never emit a top-level turn completion marker.
    if (current?.is_subagent) {
      if (current.last_event_at !== previous?.last_event_at) {
        window.dispatchEvent(new CustomEvent('subagent-updated', { detail: current.id }));
      }
      if (parentOf(current.id)?.id !== previousOwner?.id || current.title !== previous?.title) {
        refreshSubtitle(current.id);
      }
    }
    updateTabBadge();
  } catch {/* server may be down briefly */}
}

export function renderSidebarSessions(allSessions) {
  if (!workspaceList) return;
  const roots = allSessions.filter(s => !s.is_subagent);
  tree = subagentTree(allSessions);
  const { children, unlinked } = tree;
  const active = tree.byId.get(currentDetailId);
  const reveal = active?.is_subagent && active.id !== activeChildID;
  activeChildID = active?.is_subagent ? active.id : null;
  if (reveal) {
    for (let owner = parentOf(active.id); owner; owner = parentOf(owner.id)) {
      subagentExpanded.add(owner.id);
    }
  }
  const visible = roots.filter(s => !s.archived);
  const needsReview = s => s.status === 'awaiting_permission' || pendingPermissionCount(s.id) > 0;
  const review = visible.filter(needsReview);
  const running = visible.filter(s => s.status === 'running' && !needsReview(s));
  const unread = visible.filter(isUnread);
  const pinned = visible.filter(s => s.pinned && !isUnread(s) && !needsReview(s) && s.status !== 'running');
  const labels = workspaceLabels(new Set(roots.map(s => s.cwd).filter(Boolean)));

  const renderRow = (s, depth, showWorkspace) => {
    const href = '#/s/' + encodeURIComponent(s.id);
    const permissions = pendingPermissionCount(s.id);
    const dot = permissions || s.status === 'awaiting_permission'
      ? `<span class="running-dot permission" title="${permissions ? permissions + ' pending' : 'Approval needed'}">●</span>`
      : isUnread(s)
        ? '<span class="running-dot unread" title="new response">●</span>'
        : statusDot(s.status);
    const auto = s.auto_approve
      ? '<span class="auto-dot" title="auto-approve enabled">ϟ</span>'
      : '';
    const title = s.title || (s.agent_name?.startsWith('agent-') ? '' : s.agent_name) || (s.is_subagent ? 'Subagent' : '(untitled)');
    const mark = backendMark(s.backend);
    const subs = children.get(s.id) || [];
    const expanded = subagentExpanded.has(s.id);
    const toggle = subs.length ? `<button type="button" class="subagent-toggle" data-id="${esc(s.id)}"
      aria-expanded="${expanded}" aria-label="${expanded ? 'Hide' : 'Show'} ${subs.length} subagents" title="Subagents">
      <span aria-hidden="true">›</span>${subs.length}</button>` : '';
    if (s.is_subagent) {
      return `<li class="sidebar-item subagent-row" style="--depth:${Math.min(depth, 5)}">
        ${toggle}<a href="${esc(href)}" data-route="s:${esc(s.id)}" title="${esc(title)}">
        ${mark}${dot}<span>${esc(title)}</span><small>${esc(shortAgentID(s.id))}</small></a>
      </li>`;
    }
    const liClass = s.archived ? 'sidebar-item archived-row' : 'sidebar-item';
    const workspace = labels.get(s.cwd) || 'Unknown workspace';
    const archAction = s.archived ? 'unarchive' : 'archive';
    const archTitle = s.archived ? 'unarchive' : 'archive';
    // Transcript-only backends (e.g. dsh) can't be deleted, so hide the
    // destructive quick-action rather than offer a request the server rejects.
    const quickDelete = s.read_only
      ? ''
      : `<button class="row-action-btn row-action-danger" type="button" data-quick="delete" data-id="${esc(s.id)}" title="delete" aria-label="delete">
          <svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4h12M6 4V2.5A.5.5 0 0 1 6.5 2h3a.5.5 0 0 1 .5.5V4M3.5 4l.7 9a1 1 0 0 0 1 .9h5.6a1 1 0 0 0 1-.9l.7-9"/></svg>
        </button>`;
    const link = showWorkspace
      ? `<a class="sidebar-workspace-link" href="${esc(href)}" data-route="s:${esc(s.id)}" title="${esc(title)}">
          <span>${mark}</span>
          <span>
            <span class="sidebar-session-title">${dot}${auto}${esc(title)}</span>
            <span class="sidebar-session-workspace" title="${esc(s.cwd || workspace)}">${esc(workspace)}</span>
          </span>
        </a>`
      : `<a href="${esc(href)}" data-route="s:${esc(s.id)}" title="${esc(title)}">${mark}${dot}${auto}${esc(title)}</a>`;
    return `<li class="${liClass}">
      ${toggle}${link}
      <span class="row-actions">
        <button class="row-action-btn" type="button" data-quick="${archAction}" data-id="${esc(s.id)}" title="${archTitle}" aria-label="${archTitle}">
          ${s.archived
            ? '<svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2 5l6-3 6 3v6l-6 3-6-3V5z"/><path d="M2 5l6 3 6-3M8 8v6" transform="rotate(180 8 8)"/></svg>'
            : '<svg width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M2 5l6-3 6 3v6l-6 3-6-3V5z"/><path d="M2 5l6 3 6-3M8 8v6"/></svg>'}
        </button>
        ${quickDelete}
      </span>
      <button class="kebab-btn" type="button"
        data-id="${esc(s.id)}" data-archived="${s.archived ? '1' : '0'}"
        data-pinned="${s.pinned ? '1' : '0'}"
        data-status="${esc(s.status || '')}"
        data-new-cwd="${esc(s.cwd || '')}"
        data-readonly="${s.read_only ? '1' : '0'}"
        aria-label="session actions" title="more">⋮</button>
    </li>`;
  };

  const renderItem = (s, showWorkspace = false, depth = 0) => {
    let html = renderRow(s, depth, showWorkspace);
    if (subagentExpanded.has(s.id)) {
      for (const sub of children.get(s.id) || []) html += renderItem(sub, false, depth + 1);
    }
    return html;
  };

  const paintSection = (id, title, rows, compare = byRecent) => {
    paintHTML(id, rows.length ? `<section aria-label="${title}">
      <div class="sidebar-heading"><span>${title}</span><span class="sidebar-group-count">${rows.length}</span></div>
      <ul class="sidebar-list">${rows.sort(compare).map(s => renderItem(s, true)).join('')}</ul>
    </section>` : '');
  };
  paintSection('sidebar-review', 'Needs attention', review);
  paintSection('sidebar-running', 'Running', running);
  paintSection('sidebar-unread', 'Unread', unread, (a, b) =>
    Date.parse(b.unread_at) - Date.parse(a.unread_at) || byRecent(a, b));
  paintSection('sidebar-pinned', 'Pinned', pinned);

  const wasOpen = document.querySelector('#sidebar-unlinked details')?.open;
  paintHTML('sidebar-unlinked', unlinked.length ? `<details>
    <summary class="sidebar-heading">Unlinked subagents <span>${unlinked.length}</span></summary>
    <ul class="sidebar-list">${unlinked.map(s => renderItem(s)).join('')}</ul>
    </details>` : '');
  if (wasOpen && unlinked.length) document.querySelector('#sidebar-unlinked details').open = true;
  renderWorkspaces(roots, labels, rows => rows.map(s => renderItem(s)).join(''));
  updateSidebarActive();
  if (reveal) {
    for (const link of document.querySelectorAll('#sidebar .subagent-row a[aria-current="page"]')) {
      for (let box = link.closest('details'); box; box = box.parentElement.closest('details')) box.open = true;
    }
  }
}

function renderWorkspaces(roots, labels, renderItems) {
  const groups = new Map();
  for (const session of roots.sort(byRecent)) {
    const cwd = session.cwd || '';
    if (!groups.has(cwd)) groups.set(cwd, {current: [], archived: []});
    const group = groups.get(cwd);
    (session.archived ? group.archived : group.current).push(session);
  }
  const order = new Map(workspaceOrder.map((cwd, index) => [cwd, index]));
  const sorted = [...groups].sort(([a, first], [b, second]) =>
    (order.get(a) ?? order.size) - (order.get(b) ?? order.size) ||
    Number(!first.current.length) - Number(!second.current.length) ||
    byRecent(first.current[0] ?? first.archived[0], second.current[0] ?? second.archived[0]));
  if (reorderWorkspaces) {
    reorderWorkspaces.disabled = sorted.length < 2 && !workspaceList.classList.contains('is-reordering');
  }

  const html = sorted.map(([cwd, {current, archived}], index) => {
    const label = labels.get(cwd) || 'Unknown workspace';
    const workspace = esc(cwd);
    const archive = archived.length ? `<details class="workspace-archive" data-disclosure="archive:${workspace}">
      <summary class="sidebar-archive-toggle">Archived <span>${archived.length}</span></summary>
      <ul class="sidebar-list">${renderItems(archived)}</ul>
    </details>` : '';
    const newSession = cwd ? `<a class="workspace-action workspace-new" href="#/new/${encodeURIComponent(cwd)}"
      title="New session here" aria-label="New session in ${esc(label)}">+</a>` : '';
    const currentList = current.length ? `<ul class="sidebar-list" aria-label="${esc(label)} sessions">${renderItems(current)}</ul>` : '';
    return `<li class="sidebar-workspace" data-workspace="${workspace}">
      <details data-disclosure="workspace:${workspace}" open>
        <summary class="workspace-toggle" title="${esc(cwd || label)}"><span>${esc(label)}</span></summary>
        ${currentList}${archive}
      </details>
      ${newSession}
      <div class="workspace-order-controls">
        <button class="workspace-action" type="button" data-move="-1" ${index === 0 ? 'disabled' : ''}
                title="Move up" aria-label="Move ${esc(label)} up">↑</button>
        <button class="workspace-action" type="button" data-move="1" ${index === sorted.length - 1 ? 'disabled' : ''}
                title="Move down" aria-label="Move ${esc(label)} down">↓</button>
      </div>
    </li>`;
  }).join('') || '<li class="sidebar-empty">No workspaces yet</li>';

  if (lastSessionSections.get(workspaceList.id) === html) return;
  const disclosures = new Map([...workspaceList.querySelectorAll('details[data-disclosure]')]
    .map(details => [details.dataset.disclosure, details.open]));
  paintHTML(workspaceList.id, html);
  for (const details of workspaceList.querySelectorAll('details[data-disclosure]')) {
    details.open = disclosures.get(details.dataset.disclosure) ?? details.open;
  }
}

if (workspaceList && reorderWorkspaces) {
  reorderWorkspaces.addEventListener('click', () => {
    const reordering = workspaceList.classList.toggle('is-reordering');
    reorderWorkspaces.setAttribute('aria-pressed', String(reordering));
    reorderWorkspaces.textContent = reordering ? 'Done' : 'Reorder';
    reorderWorkspaces.disabled = !reordering && workspaceList.querySelectorAll(':scope > [data-workspace]').length < 2;
  });
  workspaceList.addEventListener('click', event => {
    const button = event.target.closest('button[data-move]');
    if (!button) return;
    const groups = [...workspaceList.querySelectorAll(':scope > [data-workspace]')];
    const from = groups.indexOf(button.closest('[data-workspace]'));
    const to = from + Number(button.dataset.move);
    if (from < 0 || to < 0 || to >= groups.length) return;
    [groups[from], groups[to]] = [groups[to], groups[from]];
    workspaceOrder = groups.map(item => item.dataset.workspace);
    try {
      localStorage.setItem(WORKSPACE_ORDER_KEY, JSON.stringify(workspaceOrder));
    } catch {/* private mode */}
    renderSidebarSessions(getLastSessions());
    const moved = workspaceList.children[to];
    const next = moved.querySelector(`button[data-move="${button.dataset.move}"]:enabled`);
    (next || moved.querySelector('button[data-move]:enabled'))?.focus();
  });
}

export function updateSidebarActive() {
  const hash = location.hash || '#/';
  const home = document.getElementById('sidebar-home');
  const newSession = document.querySelector('.sidebar-newsession');
  if (hash === '#/sessions') home?.setAttribute('aria-current', 'page');
  else home?.removeAttribute('aria-current');
  if (hash === '#/new' || hash.startsWith('#/new/')) newSession?.setAttribute('aria-current', 'page');
  else newSession?.removeAttribute('aria-current');
  let sessionKey = '';
  if (hash.startsWith('#/s/')) {
    sessionKey = 's:' + decodeURIComponent(hash.slice(4));
  } else if (hash.startsWith('#/ui/')) {
    sessionKey = 'ui:' + decodeURIComponent(hash.slice(5));
  }
  document.querySelectorAll('#sidebar a[data-route]').forEach(a => {
    const active = a.dataset.route === sessionKey;
    a.classList.toggle('active', active);
    if (active) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  });
}

// Register renderSidebarSessions with state.js so markRead can call it
// without a circular import.
registerRenderSidebarSessions(renderSidebarSessions);

// Sidebar toggle. On mobile (<720px) the sidebar is a fixed slide-in drawer
// toggled by the hamburger button. On desktop, a collapse button hides the
// sidebar entirely; the hamburger then re-appears to restore it.
const mobileToggle = document.getElementById('mobile-toggle');
const sidebarEl = document.getElementById('sidebar');
const sidebarCollapse = document.getElementById('sidebar-collapse');
const sidebarBackdrop = document.getElementById('sidebar-backdrop');
const sidebarNarrow = matchMedia('(max-width: 720px)');
if (mobileToggle && sidebarEl && sidebarCollapse) {
  function syncSidebar() {
    const shown = sidebarNarrow.matches ? sidebarEl.classList.contains('open') :
      !document.body.classList.contains('sidebar-collapsed');
    sidebarEl.inert = !shown;
    mobileToggle.setAttribute('aria-expanded', String(shown));
    mobileToggle.setAttribute('aria-label', shown ? 'Close sidebar' : 'Open sidebar');
  }
  function closeDrawer(restoreFocus = false) {
    if (!sidebarEl.classList.contains('open')) return;
    sidebarEl.classList.remove('open');
    syncSidebar();
    if (restoreFocus) mobileToggle.focus({ preventScroll: true });
  }
  mobileToggle.addEventListener('click', () => {
    if (sidebarNarrow.matches) {
      if (sidebarEl.classList.contains('open')) closeDrawer(true);
      else {
        sidebarEl.classList.add('open');
        syncSidebar();
        sidebarCollapse.focus({ preventScroll: true });
      }
    } else {
      document.body.classList.remove('sidebar-collapsed');
      syncSidebar();
      sidebarCollapse.focus({ preventScroll: true });
    }
  });
  sidebarCollapse.addEventListener('click', () => {
    if (sidebarNarrow.matches) closeDrawer(true);
    else {
      document.body.classList.add('sidebar-collapsed');
      syncSidebar();
      mobileToggle.focus({ preventScroll: true });
    }
  });
  sidebarBackdrop?.addEventListener('click', () => closeDrawer(true));
  sidebarEl.addEventListener('keydown', e => {
    if (e.key === 'Escape' && !kebabOpenFor) closeDrawer(true);
  });
  sidebarEl.addEventListener('click', e => {
    if (!e.defaultPrevented && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey &&
        e.target.closest('a[href^="#/"]')) closeDrawer();
  });
  window.addEventListener('hashchange', () => closeDrawer());
  sidebarNarrow.addEventListener('change', () => {
    sidebarEl.classList.remove('open');
    syncSidebar();
  });
  syncSidebar();
}

// Sidebar width drag. The resizer is a 6px hit strip on the sidebar's right
// edge; dragging updates --sidebar-width live and persists to localStorage.
// Collapsing ignores the stored width until the sidebar is re-opened.
const resizer = document.getElementById('sidebar-resizer');
const SIDEBAR_W_KEY = 'usher.sidebarWidth';
const SIDEBAR_MIN = 180, SIDEBAR_MAX = 480;
function applySidebarWidth(px) {
  const w = Math.min(SIDEBAR_MAX, Math.max(SIDEBAR_MIN, px));
  document.documentElement.style.setProperty('--sidebar-width', w + 'px');
  return w;
}
try {
  const saved = parseInt(localStorage.getItem(SIDEBAR_W_KEY) || '', 10);
  if (saved) applySidebarWidth(saved);
} catch {/* private mode */}
if (resizer) {
  resizer.addEventListener('pointerdown', (e) => {
    if (window.innerWidth <= 720) return; // drawer mode: fixed width
    e.preventDefault();
    resizer.setPointerCapture(e.pointerId);
    document.body.classList.add('sidebar-resizing');
    const startX = e.clientX;
    const startW = sidebarEl.getBoundingClientRect().width;
    const onMove = (ev) => {
      applySidebarWidth(startW + (ev.clientX - startX));
    };
    const onUp = (ev) => {
      resizer.removeEventListener('pointermove', onMove);
      resizer.removeEventListener('pointerup', onUp);
      resizer.removeEventListener('pointercancel', onUp);
      document.body.classList.remove('sidebar-resizing');
      try {
        localStorage.setItem(SIDEBAR_W_KEY, String(parseInt(sidebarEl.getBoundingClientRect().width, 10)));
      } catch {/* private mode */}
    };
    resizer.addEventListener('pointermove', onMove);
    resizer.addEventListener('pointerup', onUp);
    resizer.addEventListener('pointercancel', onUp);
  });
}

// Kebab popover. A single floating element lives at document level and
// is repositioned on each open; closing on outside click, Esc, scroll,
// or resize keeps it tied to the source button without an observer.
const kebabPopover = document.getElementById('kebab-popover');
let kebabOpenFor = null; // session id currently anchored

let kebabOpenBtn = null; // the button element currently anchoring the popover

function closeKebabPopover() {
  if (!kebabPopover) return;
  kebabPopover.hidden = true;
  kebabPopover.innerHTML = '';
  if (kebabOpenBtn) {
    kebabOpenBtn.classList.remove('open');
    kebabOpenBtn.closest('.sidebar-item')?.classList.remove('kebab-active');
  }
  kebabOpenBtn = null;
  kebabOpenFor = null;
}

function openKebabPopover(btn) {
  if (!kebabPopover) return;
  // Switching kebab-to-kebab skips closeKebabPopover, so clear the old row here.
  closeKebabPopover();
  const id = btn.dataset.id;
  const archived = btn.dataset.archived === '1';
  const action = archived ? 'unarchive' : 'archive';
  const label = archived ? 'Unarchive' : 'Archive';
  const pinned = btn.dataset.pinned === '1';
  const pinAction = pinned ? 'unpin' : 'pin';
  const pinLabel = pinned ? 'Unpin' : 'Pin';
  // A transcript-only session (dsh) can be listed and read but not deleted —
  // the server rejects it, so don't offer the action. The detail header's
  // subtitle-menu doesn't carry the flag; its Delete is refused server-side.
  const readOnly = btn.dataset.readonly === '1';
  // Pause only applies to a session with a live window; an idle one has
  // nothing to tear down, so we hide it rather than offer a no-op.
  const status = btn.dataset.status;
  const pauseItem = (status === 'live' || status === 'running' || status === 'awaiting_permission')
    ? `<button type="button" class="kebab-item" data-action="pause" data-id="${esc(id)}">Pause</button>`
    : '';
  // Editor deep link — only when --editor-url is configured AND the button
  // carries a cwd (the title menu does; sidebar rows don't need it). A real
  // <a> so target="usher-editor" reuses one named tab across clicks — which
  // is also why there's no rel="noopener": it would sever the browsing
  // context group and name lookup with it, opening a fresh tab every click.
  // {cwd} is substituted verbatim: templates place it in a path
  // (vscode://file{cwd}) or query — encoding is the template author's call.
  const cwd = btn.dataset.cwd;
  const newItem = btn.dataset.newCwd
    ? `<a class="kebab-item" href="#/new/${encodeURIComponent(btn.dataset.newCwd)}">New session here</a>`
    : '';
  const editorItem = (editorUrl && cwd)
    ? `<a class="kebab-item" data-action="editor" target="usher-editor"
         href="${esc(editorUrl.split('{cwd}').join(cwd))}">Open in editor</a>`
    : '';
  const subCount = tree.children.get(id)?.length || 0;
  const subItem = subCount > 0
    ? `<button type="button" class="kebab-item" data-action="subagents" data-id="${esc(id)}">${
        subagentExpanded.has(id) ? 'Hide' : 'Show'} subagents</button>`
    : '';
  // Let standalone PWAs reload from the detail menu.
  const reloadItem = btn.classList.contains('subtitle-menu')
    ? `<button type="button" class="kebab-item" data-action="reload" data-id="${esc(id)}">Reload</button>`
    : '';
  const session = getLastSessions().find(s => s.id === id);
  const readItem = session && isUnread(session)
    ? `<button type="button" class="kebab-item" data-action="read" data-id="${esc(id)}" data-stamp="${esc(session.unread_at)}">Mark as read</button>`
    : '';
  kebabPopover.innerHTML =
    reloadItem + readItem +
    newItem +
    editorItem +
    subItem +
    `<button type="button" class="kebab-item" data-action="rename" data-id="${esc(id)}">Rename</button>` +
    `<button type="button" class="kebab-item" data-action="${pinAction}" data-id="${esc(id)}">${pinLabel}</button>` +
    `<button type="button" class="kebab-item" data-action="${action}" data-id="${esc(id)}">${label}</button>` +
    pauseItem +
    (readOnly ? '' : `<button type="button" class="kebab-item kebab-danger" data-action="delete" data-id="${esc(id)}">Delete</button>`);
  kebabPopover.hidden = false;
  // Position below the button — right-aligned for the edge-hugging kebabs,
  // left-aligned for the title menu (its anchor sits at the header's left).
  // Clamp to viewport edges so the menu stays fully visible on narrow screens.
  const r = btn.getBoundingClientRect();
  const popW = kebabPopover.offsetWidth;
  const popH = kebabPopover.offsetHeight;
  let left = btn.classList.contains('subtitle-menu') ? r.left : r.right - popW;
  if (left + popW > window.innerWidth - 4) left = window.innerWidth - popW - 4;
  let top = r.bottom + 4;
  if (left < 4) left = 4;
  if (top + popH > window.innerHeight - 4) {
    top = r.top - popH - 4;
  }
  kebabPopover.style.left = left + 'px';
  kebabPopover.style.top = top + 'px';
  kebabOpenFor = id;
  // .open keeps the kebab visible after the cursor leaves its row — the
  // user is now interacting with the popover, not the row.
  btn.classList.add('open');
  // Highlight the owning row — on touch the kebab itself stays invisible.
  btn.closest('.sidebar-item')?.classList.add('kebab-active');
  kebabOpenBtn = btn;
}

document.addEventListener('click', (e) => {
  const toggle = e.target.closest('.subagent-toggle');
  if (toggle) {
    handleKebabAction('subagents', toggle.dataset.id);
    return;
  }
  const quick = e.target.closest('.row-action-btn');
  if (quick) {
    e.preventDefault();
    e.stopPropagation();
    handleKebabAction(quick.dataset.quick, quick.dataset.id);
    return;
  }
  // .subtitle-menu (the detail header's title-as-menu button) shares the
  // popover and every action handler with the sidebar/list kebabs.
  const kebab = e.target.closest('.kebab-btn, .subtitle-menu');
  if (kebab) {
    e.preventDefault();
    e.stopPropagation();
    if (kebabOpenFor === kebab.dataset.id) {
      closeKebabPopover();
    } else {
      openKebabPopover(kebab);
    }
    return;
  }
  const item = e.target.closest('.kebab-item');
  if (item) {
    if (item instanceof HTMLAnchorElement) {
      // Let the link navigate natively and dismiss the menu.
      closeKebabPopover();
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    handleKebabAction(item.dataset.action, item.dataset.id, item.dataset.stamp);
    return;
  }
  if (kebabOpenFor && !e.target.closest('#kebab-popover')) {
    closeKebabPopover();
  }
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && kebabOpenFor) closeKebabPopover();
});
window.addEventListener('resize', closeKebabPopover);
// Listen on the sidebar's scroll container so a long sidebar scroll
// doesn't leave the popover floating mid-air.
if (sidebarEl) sidebarEl.addEventListener('scroll', closeKebabPopover, { passive: true });

// ---------- Mobile long-press → actions menu ----------
//
// Touch never reveals the hover-gated kebab (see style.css), so a long-press
// on the row stands in for it: hold ~480ms to open the same popover, anchored
// to the row's invisible kebab button.
const LONG_PRESS_MS = 480;
const MOVE_CANCEL_PX = 10;
let lpTimer = null;
let lpKebab = null;
let lpStartX = 0, lpStartY = 0;
let recentTouch = false;   // distinguishes touch long-press from desktop right-click
let suppressNextClick = false; // swallow the click the finger-lift synthesises

function cancelLongPress() {
  if (lpTimer) { clearTimeout(lpTimer); lpTimer = null; }
  lpKebab = null;
}

if (sidebarEl) {
  sidebarEl.addEventListener('touchstart', (e) => {
    if (e.touches.length !== 1 || e.target.closest('.subagent-toggle')) return;
    const li = e.target.closest('.sidebar-item');
    const kebab = li && li.querySelector('.kebab-btn');
    if (!kebab) return;
    recentTouch = true;
    lpKebab = kebab;
    lpStartX = e.touches[0].clientX;
    lpStartY = e.touches[0].clientY;
    lpTimer = setTimeout(() => {
      lpTimer = null;
      if (!lpKebab) return;
      suppressNextClick = true;
      openKebabPopover(lpKebab);
      lpKebab = null;
      if (navigator.vibrate) navigator.vibrate(10);
    }, LONG_PRESS_MS);
  }, { passive: true });

  // A scroll/drag past the threshold means the user is panning, not pressing.
  sidebarEl.addEventListener('touchmove', (e) => {
    if (!lpTimer) return;
    const t = e.touches[0];
    if (Math.abs(t.clientX - lpStartX) > MOVE_CANCEL_PX ||
        Math.abs(t.clientY - lpStartY) > MOVE_CANCEL_PX) {
      cancelLongPress();
    }
  }, { passive: true });

  sidebarEl.addEventListener('touchend', () => {
    cancelLongPress();
    setTimeout(() => { recentTouch = false; }, 800);
  }, { passive: true });
  sidebarEl.addEventListener('touchcancel', () => {
    cancelLongPress();
    setTimeout(() => { recentTouch = false; }, 800);
  }, { passive: true });

  // Kill the native menu (Android long-press, desktop right-click). Desktop has
  // no touch path so right-click also opens the popover; Android's timer already did.
  sidebarEl.addEventListener('contextmenu', (e) => {
    const li = e.target.closest('.sidebar-item');
    if (!li) return;
    e.preventDefault();
    const kebab = li.querySelector('.kebab-btn');
    // Read-only subagent rows intentionally have no actions. Suppress the
    // browser's native link/text menu without substituting an empty popover.
    if (!kebab) return;
    if (recentTouch) return;
    openKebabPopover(kebab);
  });
}

// Lifting the finger after a long-press synthesises a click on the <a>; swallow
// that one click (capture phase, before it navigates) so the row doesn't open too.
document.addEventListener('click', (e) => {
  if (!suppressNextClick) return;
  suppressNextClick = false;
  if (e.target.closest('.sidebar-item')) {
    e.preventDefault();
    e.stopPropagation();
  }
}, true);

const settingsBtn = document.getElementById('settings-btn');
const settingsMenu = document.getElementById('settings-menu');
if (settingsBtn && settingsMenu) {
  settingsBtn.addEventListener('click', () => {
    settingsMenu.hidden = !settingsMenu.hidden;
  });
  document.addEventListener('click', (e) => {
    if (!settingsMenu.hidden && !e.target.closest('.sidebar-footer')) {
      settingsMenu.hidden = true;
    }
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !settingsMenu.hidden) settingsMenu.hidden = true;
  });
}

async function handleKebabAction(action, id, stamp) {
  closeKebabPopover();
  if (action === 'reload') {
    location.reload();
    return;
  }
  if (action === 'read') {
    await markRead(id, stamp);
    loadList();
    return;
  }
  if (action === 'subagents') {
    activeChildID = currentDetailId; // A manual collapse wins over auto-reveal on the next poll.
    if (subagentExpanded.has(id)) subagentExpanded.delete(id);
    else subagentExpanded.add(id);
    renderSidebarSessions(getLastSessions());
    return;
  }
  if (action === 'rename') {
    renameSession(id);
    return;
  }
  if (action === 'delete') {
    deleteSession(id);
    return;
  }
  if (action === 'pause') {
    pauseSession(id);
    return;
  }
  if (action === 'pin' || action === 'unpin') {
    const method = action === 'pin' ? 'POST' : 'DELETE';
    try {
      const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/pin', { method });
      if (!res.ok) throw new Error('HTTP ' + res.status);
      loadSidebar();
      loadList();
      if (id === currentDetailId) refreshSubtitle(id); // re-sync the header kebab datasets
    } catch (e) {
      console.warn('pin/unpin failed', e);
    }
    return;
  }
  const method = action === 'archive' ? 'POST' : 'DELETE';
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/archive', { method });
    if (!res.ok) throw new Error('HTTP ' + res.status);
    loadSidebar();
    loadList(); // no-op unless the list view is open
    if (id === currentDetailId) refreshSubtitle(id); // re-sync the header kebab datasets
  } catch (e) {
    console.warn('archive/unarchive failed', e);
  }
}

// ---------- Lightweight app modal (replaces native confirm/prompt) ----------

// appModal shows a small dialog and resolves with the action name clicked.
// actions: [{name, label, kind: 'primary'|'danger'|'plain'}]. Esc/overlay
// click resolves null. An input field is included when opts.input is set:
// {label, value, placeholder} — the resolve value is then {action, text}.
export function appModal(opts) {
  return new Promise((resolve) => {
    const wrap = document.createElement('div');
    wrap.id = 'app-modal'; // NOT "modal" — interaction.js owns that id and
    // removes it on every poll when no questions are pending.
    const inputHtml = opts.input
      ? `<label class="app-modal-label">${esc(opts.input.label || '')}</label>` +
        `<input class="app-modal-input" type="text" value="${esc(opts.input.value || '')}" placeholder="${esc(opts.input.placeholder || '')}">`
      : '';
    const buttons = opts.actions.map(a =>
      `<button type="button" class="app-modal-btn app-modal-${a.kind || 'plain'}" data-action="${esc(a.name)}">${esc(a.label)}</button>`
    ).join('');
    wrap.innerHTML = `
      <div class="overlay"></div>
      <div class="dialog app-modal">
        <h3>${esc(opts.title || '')}</h3>
        ${opts.body ? `<div class="app-modal-body">${esc(opts.body)}</div>` : ''}
        ${inputHtml}
        <div class="app-modal-actions">${buttons}</div>
      </div>`;
    document.body.appendChild(wrap);
    const input = wrap.querySelector('.app-modal-input');
    if (input) { input.focus(); input.select(); }
    const done = (action) => {
      wrap.remove();
      document.removeEventListener('keydown', onKey, true);
      if (action && opts.input) resolve({ action, text: input.value });
      else resolve(action ? { action } : null);
    };
    const onKey = (e) => {
      if (imeKey(e)) return;
      if (e.key === 'Escape') { e.stopPropagation(); done(null); }
      if (e.key === 'Enter' && opts.input) { e.stopPropagation(); done(opts.actions[0].name); }
    };
    document.addEventListener('keydown', onKey, true);
    wrap.querySelector('.overlay').addEventListener('click', () => done(null));
    wrap.querySelectorAll('.app-modal-btn').forEach(b =>
      b.addEventListener('click', () => done(b.dataset.action)));
  });
}

// deleteSession permanently removes a session (and its transcript) after a
// confirm — irreversible, unlike archive. If the deleted session is the one on
// screen, route home so the detail view doesn't sit on a now-404 id.
async function deleteSession(id) {
  const res = await appModal({
    title: 'Delete session?',
    body: 'The conversation transcript will be removed permanently and cannot be recovered.',
    actions: [
      { name: 'delete', label: 'Delete', kind: 'danger' },
      { name: 'cancel', label: 'Cancel', kind: 'plain' },
    ],
  });
  if (!res || res.action !== 'delete') return;
  try {
    const res2 = await fetch('/api/sessions/' + encodeURIComponent(id), { method: 'DELETE' });
    if (!res2.ok) throw new Error('HTTP ' + res2.status);
    if (location.hash === '#/s/' + encodeURIComponent(id)) {
      location.hash = '#/';
    }
    loadSidebar();
    loadList(); // no-op unless the list view is open
  } catch (e) {
    console.warn('delete failed', e);
    appModal({ title: 'Delete failed', body: String(e.message || e), actions: [{ name: 'ok', label: 'OK', kind: 'primary' }] });
  }
}

// pauseSession tears down the session's live backend worker without deleting
// anything — the conversation stays on disk and resumes on the next send.
// Non-destructive, so no confirm. The session simply drops back to "idle".
async function pauseSession(id) {
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/pause', { method: 'POST' });
    if (!res.ok) throw new Error('HTTP ' + res.status);
    loadSidebar();
    loadList(); // no-op unless the list view is open
    if (id === currentDetailId) refreshSubtitle(id); // re-sync the header kebab datasets
  } catch (e) {
    console.warn('pause failed', e);
    alert('Failed to pause session.');
  }
}

async function renameSession(id) {
  const res = await appModal({
    title: 'Rename session',
    input: { label: 'title (empty resets to the derived title)', value: '', placeholder: 'session title' },
    actions: [
      { name: 'save', label: 'Save', kind: 'primary' },
      { name: 'cancel', label: 'Cancel', kind: 'plain' },
    ],
  });
  if (!res || res.action !== 'save') return;
  try {
    const res2 = await fetch('/api/sessions/' + encodeURIComponent(id) + '/rename', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ title: res.text || '' }),
    });
    if (!res2.ok) throw new Error('HTTP ' + res2.status);
    loadSidebar();
    loadList();
    if (id === currentDetailId) refreshSubtitle(id);
  } catch (e) {
    console.warn('rename failed', e);
  }
}
