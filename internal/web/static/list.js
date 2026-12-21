// usher SPA: list view.

import {
  esc, fmt, root, subtitle, closeES,
  setCurrentDetailId, setCurrentDraftKey,
  fetchSessions, pendingPermissionCount, isUnread,
} from './state.js';
import { byRecent } from './workspaces.js';
import { statusDot, backendMark, backendName } from './render.js';
import { appModal, loadSidebar } from './sidebar.js';
import { loadComponentUI } from './component-ui.js';

// --- list-private state ---
let lastListRowsHtml = '';
let lastCwdSig = ''; // distinct-cwd set the folder filter was built from
let filter = 'recent';
let listEpoch = 0;
let componentList;
let showedComponentSessions = false;
const needsReview = s => s.status === 'awaiting_permission' || pendingPermissionCount(s.id) > 0;
const selected = new Set(); // ids checked for batch actions; survives polls

// ---------- List view ----------

export function leaveList() {
  listEpoch++;
  componentList?.dispose();
  componentList = null;
}

function sessionLabels(s) {
  const title = s.title || 'Untitled session';
  const backend = backendName(s.backend);
  return { title, backend, search: [title, s.cwd, backend, s.backend].filter(Boolean).join(' ').toLocaleLowerCase() };
}

export async function showList(mountComposer) {
  closeES();
  setCurrentDetailId(null);
  setCurrentDraftKey(null);
  selected.clear();
  filter = 'recent';
  subtitle.textContent = '';
  leaveList();
  const epoch = listEpoch;
  const ui = await loadComponentUI();
  if (epoch !== listEpoch) return;
  if (ui) {
    root.replaceChildren();
    showedComponentSessions = false;
    if (mountComposer) {
      componentList = ui.mountStart(root, { mountComposer });
      return;
    }
    componentList = ui.mountSessions(root, {
      loading: true,
      deleteSessions,
      backendIcon: backendMark,
      timeLabel: fmt,
    });
    await loadList();
    return;
  }
  root.innerHTML = `
    <div class="session-index">
      <div class="session-page-heading">
        <h1>Sessions</h1>
        <a class="new-session-link" href="#/new"><span aria-hidden="true">+</span> New session</a>
      </div>
      <div class="session-find">
        <label class="session-search">
          <input id="list-search" type="search" aria-label="Search sessions" placeholder="Search sessions…" autocomplete="off">
        </label>
        <select id="list-cwd" aria-label="Filter by folder"><option value="">All folders</option></select>
      </div>
      <div class="session-index-toolbar">
        <div class="session-filters" role="group" aria-label="Session filter">
          <button type="button" data-filter="recent" aria-pressed="true">Recent</button>
          <button type="button" data-filter="active" aria-pressed="false">Active <span id="list-active-count" hidden></span></button>
          <button type="button" data-filter="unread" aria-pressed="false">Unread <span id="list-unread-count" hidden></span></button>
          <button type="button" data-filter="review" aria-pressed="false">Review <span id="list-review-count" hidden></span></button>
          <button type="button" data-filter="automations" aria-pressed="false" hidden>Automations <span id="list-automation-count"></span></button>
          <button type="button" data-filter="archived" aria-pressed="false">Archived</button>
        </div>
        <button type="button" id="list-select" class="list-select" aria-pressed="false">Select</button>
      </div>
      <div class="session-selection" id="list-selection" hidden>
        <label><input type="checkbox" id="list-check-all" aria-label="Select all shown sessions"> Select all</label>
        <span id="list-sel-count"></span>
        <button id="list-sel-delete" class="list-sel-delete" type="button" disabled>Delete</button>
        <button id="list-sel-clear" class="list-sel-clear" type="button">Clear</button>
      </div>
      <ul class="session-results" id="list-rows" aria-label="Sessions"></ul>
      <p class="list-empty" id="list-empty" role="status">Loading sessions…</p>
    </div>`;
  lastListRowsHtml = '';
  lastCwdSig = '';

  document.getElementById('list-cwd').addEventListener('change', applyListFilter);
  document.getElementById('list-search').addEventListener('input', applyListFilter);
  document.querySelector('.session-filters').addEventListener('click', e => {
    const button = e.target.closest('[data-filter]');
    if (!button) return;
    filter = button.dataset.filter;
    document.querySelectorAll('.session-filters button').forEach(b =>
      b.setAttribute('aria-pressed', String(b === button)));
    applyListFilter();
  });
  const selectBtn = document.getElementById('list-select');
  const selectionBar = document.getElementById('list-selection');
  selectBtn.addEventListener('click', () => {
    const selecting = selectionBar.hidden;
    selectionBar.hidden = !selecting;
    selectBtn.setAttribute('aria-pressed', String(selecting));
    selectBtn.textContent = selecting ? 'Done' : 'Select';
    document.querySelector('.session-index').classList.toggle('selecting', selecting);
    if (!selecting) selected.clear();
    syncCheckboxes();
  });
  document.getElementById('list-check-all').addEventListener('change', toggleSelectAll);
  document.getElementById('list-sel-delete').addEventListener('click', deleteSelected);
  document.getElementById('list-sel-clear').addEventListener('click', () => {
    selected.clear();
    syncCheckboxes();
  });
  await loadList();
}

function applyListFilter() {
  const rows = document.getElementById('list-rows');
  if (!rows) return;
  const cwd = document.getElementById('list-cwd').value;
  const query = document.getElementById('list-search').value.trim().toLocaleLowerCase();
  const terms = query ? query.split(/\s+/) : [];
  let visible = 0;
  let active = 0;
  let review = 0;
  let unread = 0;
  let automations = 0;
  for (const row of rows.children) {
    const archived = row.dataset.archived === '1';
    const awaiting = !archived && needsReview(row.dataset);
    const automatic = row.dataset.automation === '1';
    if (automatic && !archived) automations++;
    const running = !archived && !automatic && (row.dataset.status === 'running' || awaiting);
    const unseen = !automatic && !running && !archived && row.dataset.unread === '1';
    if (unseen) unread++;
    if (running) active++;
    if (awaiting) review++;
    const inFilter = filter === 'archived' ? archived :
      filter === 'review' ? awaiting :
      filter === 'automations' ? automatic && !archived :
      !archived && (!automatic || (filter === 'recent' && (query || cwd))) &&
        (filter !== 'unread' || unseen) && (filter !== 'active' || running);
    row.hidden = !(inFilter && (!cwd || row.dataset.cwd === cwd) &&
      terms.every(term => row.dataset.search.includes(term)));
    if (!row.hidden) visible++;
  }
  const empty = document.getElementById('list-empty');
  document.querySelector('[data-filter="automations"]').hidden = !automations && filter !== 'automations';
  for (const [id, value] of [['list-automation-count', automations], ['list-active-count', active], ['list-unread-count', unread], ['list-review-count', review]]) {
    const count = document.getElementById(id);
    count.hidden = value === 0;
    if (count.textContent !== String(value)) count.textContent = value;
  }
  empty.hidden = visible > 0;
  if (!empty.hidden) {
    const message = query || cwd ? 'No sessions match these filters.' :
      filter === 'active' ? 'No sessions are active.' :
      filter === 'unread' ? 'No unread replies.' :
      filter === 'review' ? 'No sessions need attention.' :
      filter === 'archived' ? 'No archived sessions.' :
      filter === 'automations' ? 'No automation runs.' :
      automations ? 'Open Automations to see scheduled runs.' : 'No sessions yet.';
    if (empty.textContent !== message) empty.textContent = message;
  }
  syncSelectAllState();
}

// ---------- batch selection ----------

function visibleIds() {
  const rowsEl = document.getElementById('list-rows');
  if (!rowsEl) return [];
  return [...rowsEl.querySelectorAll('.session-result:not([hidden]) .row-check:not(:disabled)')]
    .map(cb => cb.dataset.id);
}

function toggleSelectAll() {
  const allEl = document.getElementById('list-check-all');
  const ids = visibleIds();
  if (allEl && allEl.checked) ids.forEach(id => selected.add(id));
  else ids.forEach(id => selected.delete(id));
  syncCheckboxes();
}

// syncCheckboxes repaints checkbox states from the Set and updates the bar.
function syncCheckboxes() {
  const rowsEl = document.getElementById('list-rows');
  if (rowsEl) {
    rowsEl.querySelectorAll('.row-check').forEach(cb => {
      cb.checked = selected.has(cb.dataset.id);
    });
  }
  syncSelectAllState();
  const count = document.getElementById('list-sel-count');
  const deleteBtn = document.getElementById('list-sel-delete');
  if (count) count.textContent = selected.size + ' selected';
  if (deleteBtn) deleteBtn.disabled = selected.size === 0;
}

function syncSelectAllState() {
  const allEl = document.getElementById('list-check-all');
  if (!allEl) return;
  const ids = visibleIds();
  const n = ids.filter(id => selected.has(id)).length;
  allEl.disabled = ids.length === 0;
  allEl.checked = ids.length > 0 && n === ids.length;
  allEl.indeterminate = n > 0 && n < ids.length;
}

async function deleteSelected() {
  if (await deleteSessions([...selected])) {
    selected.clear();
    syncCheckboxes();
  }
}

async function deleteSessions(ids) {
  const n = ids.length;
  if (!n) return false;
  const res = await appModal({
    title: `Delete ${n} session${n === 1 ? '' : 's'}?`,
    body: 'The conversation transcripts will be removed permanently and cannot be recovered.',
    actions: [
      { name: 'delete', label: `Delete ${n}`, kind: 'danger' },
      { name: 'cancel', label: 'Cancel', kind: 'plain' },
    ],
  });
  if (!res || res.action !== 'delete') return false;
  let failed = 0;
  for (const id of ids) {
    try {
      const res = await fetch('/api/sessions/' + encodeURIComponent(id), { method: 'DELETE' });
      if (!res.ok) failed++;
    } catch { failed++; }
  }
  loadList();
  loadSidebar();
  if (failed) {
    appModal({
      title: 'Some deletions failed',
      body: `${failed} of ${ids.length} sessions could not be deleted.`,
      actions: [{ name: 'ok', label: 'OK', kind: 'primary' }],
    });
  }
  return true;
}

// updateCwdOptions rebuilds the cwd <select> from the distinct cwds, but only
// when the set changed, so the 5s poll doesn't reset the user's selection.
function updateCwdOptions(cwds) {
  const sel = document.getElementById('list-cwd');
  if (!sel) return;
  const sig = cwds.join('\n');
  if (sig === lastCwdSig) return;
  lastCwdSig = sig;
  const cur = sel.value;
  sel.innerHTML = '<option value="">All folders</option>' +
    cwds.map(c => `<option value="${esc(c)}">${esc(c)}</option>`).join('');
  if (cwds.includes(cur)) sel.value = cur;
}

export async function loadList() {
  if (location.hash && location.hash !== '#/' && location.hash !== '#/sessions') return;
  if (root.querySelector('.agent-home')) return;
  const view = componentList;
  const rowsEl = document.getElementById('list-rows');
  if (!rowsEl && !view) return;
  try {
    const data = ((await fetchSessions()) || []).filter(s => !s.is_subagent);
    if (view !== componentList || rowsEl !== document.getElementById('list-rows')) return;
    const sorted = data.slice().sort((a, b) =>
      (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0) || byRecent(a, b));
    if (view) {
      const sessions = sorted.map(s => {
        const { title, backend, search } = sessionLabels(s);
        return { ...s, title, backendLabel: backend, search, review: needsReview(s), unread: isUnread(s) };
      });
      showedComponentSessions = true;
      view.update({ sessions, loading: false, error: '' });
      return;
    }
    const html = sorted.map(s => {
      const { title, backend, search } = sessionLabels(s);
      const status = needsReview(s) ? 'awaiting_permission' : s.status;
      const dot = statusDot(status);
      const state = status === 'awaiting_permission' ? 'Needs attention' :
        status === 'running' ? 'Running' : isUnread(s) ? 'Unread' : status === 'live' ? 'Ready' : '';
      const href = '#/s/' + encodeURIComponent(s.id);
      return `
        <li class="session-result" data-id="${esc(s.id)}" data-cwd="${esc(s.cwd || '')}"
            data-automation="${s.is_automation ? '1' : '0'}" data-unread="${isUnread(s) ? '1' : '0'}" data-search="${esc(search)}" data-status="${esc(s.status || '')}" data-archived="${s.archived ? '1' : '0'}">
          <label class="session-check"><input type="checkbox" class="row-check" data-id="${esc(s.id)}"
            aria-label="Select ${esc(title)}"${s.read_only ? ' disabled' : ''}></label>
          <a class="session-entry" href="${esc(href)}">
            <span class="session-agent-icon" title="${esc(backend)}">${backendMark(s.backend)}</span>
            <span class="session-entry-main">
              <strong class="session-entry-title">${esc(title)}</strong>
              <span class="session-entry-meta">
                <span>${esc(backend)}</span>${s.cwd ? `<span class="session-entry-path" title="${esc(s.cwd)}">${esc(s.cwd)}</span>` : ''}
              </span>
            </span>
            <span class="session-entry-tail">
              ${state ? `<span class="session-entry-state">${dot}${esc(state)}</span>` : ''}
              ${s.last_event_at ? `<time datetime="${esc(s.last_event_at)}">${esc(fmt(s.last_event_at))}</time>` : ''}
            </span>
          </a>
          <button class="kebab-btn" type="button" data-id="${esc(s.id)}" data-archived="${s.archived ? '1' : '0'}"
            data-pinned="${s.pinned ? '1' : '0'}" data-status="${esc(s.status || '')}" data-readonly="${s.read_only ? '1' : '0'}"
            aria-label="Actions for ${esc(title)}" title="Session actions">⋮</button>
        </li>`;
    }).join('');
    // Keep steady rows mounted across polls so focus and status animations survive.
    if (html !== lastListRowsHtml) {
      lastListRowsHtml = html;
      rowsEl.innerHTML = html;
      const selectable = new Set(sorted.filter(s => !s.read_only).map(s => s.id));
      for (const id of selected) {
        if (!selectable.has(id)) selected.delete(id);
      }
      rowsEl.querySelectorAll('.row-check').forEach(cb => {
        cb.addEventListener('change', () => {
          if (cb.checked) selected.add(cb.dataset.id);
          else selected.delete(cb.dataset.id);
          syncCheckboxes();
        });
      });
    }
    updateCwdOptions([...new Set(data.map(s => s.cwd).filter(Boolean))].sort());
    applyListFilter(); // keep the active filters applied across polls
    syncCheckboxes();
  } catch (e) {
    if (view) {
      if (view === componentList && !showedComponentSessions) {
        view.update({ loading: false, error: 'Could not load sessions.' });
      }
      return;
    }
    if (rowsEl !== document.getElementById('list-rows') || lastListRowsHtml) return;
    const empty = document.getElementById('list-empty');
    empty.textContent = 'Could not load sessions: ' + String(e);
    empty.hidden = false;
  }
}
