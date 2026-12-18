// usher SPA: shared mutable state, tiny utilities, and cross-module helpers.
//
// Only state that is read or written by MORE THAN ONE module lives here.
// Module-private state stays in its own file (detail.js, sidebar.js, etc.).

// Wrap fetch so any 401 from the API navigates to /login. SSE can't see
// HTTP status, so we rely on the polling fetches (session list, etc.) to
// trip this path within a few seconds of a cookie going bad.
const _origFetch = window.fetch.bind(window);
window.fetch = async (...args) => {
  const res = await _origFetch(...args);
  if (res.status === 401) {
    const next = encodeURIComponent(location.pathname + location.search + location.hash);
    location.href = '/login?next=' + next;
    // Return a never-resolving promise so callers don't proceed with the
    // 401 body. Navigation is about to take over the page anyway.
    return new Promise(() => {});
  }
  return res;
};

// --- DOM anchors (used by multiple views) ---
export const root = document.getElementById('root');
export const subtitle = document.getElementById('subtitle');
export const renderPillMd = document.getElementById('render-pill-md');
export const renderPillRaw = document.getElementById('render-pill-raw');

// --- cross-module mutable state ---

let sessionListRequest = null;
export function fetchSessions() {
  if (!sessionListRequest) {
    sessionListRequest = fetch('/api/sessions?include_archived=1&include_subagents=1')
      .then(async response => {
        if (!response.ok) throw new Error('HTTP ' + response.status);
        const sessions = await response.json();
        for (const s of sessions || []) s.title = displaySessionTitle(s.title);
        return sessions;
      })
      .finally(() => { sessionListRequest = null; });
  }
  return sessionListRequest;
}

export let currentES = null;
export function setCurrentES(v) { currentES = v; }

// Conversation and terminal streams can be open together.
export let currentTerminalES = null;
export function setCurrentTerminalES(v) { currentTerminalES = v; }

// detail.js owns all transcript/live-turn state but needs to expose
// currentDetailId for the fork delegate and refreshSubtitle guard, and
// detailStreaming / suppressAppendScroll which render.js reads.
export let currentDetailId = null;
export function setCurrentDetailId(v) { currentDetailId = v; }

export let suppressAppendScroll = false;
export function setSuppressAppendScroll(v) { suppressAppendScroll = v; }

// --editor-url template from GET /api/config ("" = no editor configured).
// Fetched once at boot by app.js; read by the kebab popover.
export let editorUrl = '';
export function setEditorUrl(v) { editorUrl = v; }

// --- model catalogs -------------------------------------------------------
// Share the initial catalog across views. Antigravity can return a limited
// roster on startup, so its picker can refresh just that backend in place.
let modelCatalogData = null;
let modelCatalogPromise = null;
let agyRefresh = null;
let agyCheckedAt = 0;
export async function refreshAgyModels(force = false) {
  if (!force && modelCatalogData && Date.now() - agyCheckedAt < 60000) return modelCatalogData;
  if (!agyRefresh) {
    agyRefresh = fetch('/api/models?refresh=agy', {cache: 'no-store'})
      .then(async response => {
        if (!response.ok) throw new Error('Model refresh failed');
        const data = await response.json();
        if (!data.models?.agy?.length) throw new Error('No models available');
        if (!modelCatalogData) return data;
        modelCatalogData.models.agy = data.models.agy;
        modelCatalogData.defaults.agy = data.defaults.agy;
        agyCheckedAt = Date.now();
        return modelCatalogData;
      })
      .finally(() => { agyRefresh = null; });
  }
  return agyRefresh;
}

export function loadModelCatalogs() {
  if (modelCatalogData) return Promise.resolve(modelCatalogData);
  if (!modelCatalogPromise) {
    modelCatalogPromise = fetch('/api/models')
      .then(r => {
        if (!r.ok) throw new Error('Model catalog unavailable');
        return r.json();
      })
      .then(d => {
        modelCatalogData = {
          backends: (d && d.backends) || [],
          models: (d && d.models) || {},
          defaults: (d && d.defaults) || {},
        };
        return modelCatalogData;
      })
      .catch(() => {
        modelCatalogPromise = null; // allow a later retry
        return { backends: [], models: {}, defaults: {}, unavailable: true };
      });
  }
  return modelCatalogPromise;
}

// --- constants used by multiple modules ---

// Auto-scroll to the bottom on new content only when the user is already near
// it, so scrolling up to read history isn't yanked back down.
export const BOTTOM_THRESHOLD = 64;
export function isNearBottom(el) { return el.scrollHeight - el.scrollTop - el.clientHeight < BOTTOM_THRESHOLD; }

// --- unread tracking ------------------------------------------------------
// A session goes "unread" on a running -> settled transition (a turn finished)
// while unviewed — keyed off the status change, not last_event_at, so a long
// multi-round turn never flickers mid-flight. In-memory, clean on every load;
// the app-away case is push's job.
let viewingId = null;          // session whose detail is open
let lastSessions = [];         // latest /api/sessions payload — written by sidebar
export function getLastSessions() { return lastSessions; }
export function setLastSessions(v) { lastSessions = v; }
let pendingPermissionCounts = new Map(); // session id -> unresolved permission count
export function pendingPermissionCount(id) { return pendingPermissionCounts.get(id) || 0; }
export function setPendingPermissionCounts(v) {
  pendingPermissionCounts = v;
  if (lastSessions.length && _renderSidebarSessionsFn) _renderSidebarSessionsFn(lastSessions);
  updateTabBadge();
}
const prevStatus = {};         // id -> status at the previous poll
const unreadIds = new Set();   // sessions with an unseen finished turn

export function isUnread(s) {
  return unreadIds.has(s.id) && s.id !== viewingId && !s.archived;
}

// Mark unread on running -> settled; viewing/running/archived clears it. First
// poll has no prior status, so nothing is marked (clean slate on load).
export function reconcileUnread(allSessions) {
  for (const s of allSessions) {
    const cur = s.status, prev = prevStatus[s.id];
    if (s.id === viewingId || cur === 'running' || s.archived) {
      unreadIds.delete(s.id);
    } else if (prev === 'running') {
      unreadIds.add(s.id);
    }
    prevStatus[s.id] = cur;
  }
}

// Opening a session clears its unread and excludes it until the user leaves.
// NOTE: markViewing references renderSidebarSessions which lives in sidebar.js.
// To avoid a circular import, we use a late-bound callback that sidebar.js registers.
let _renderSidebarSessionsFn = null;
export function registerRenderSidebarSessions(fn) { _renderSidebarSessionsFn = fn; }

let _refreshSubtitleFn = null;
export function registerRefreshSubtitle(fn) { _refreshSubtitleFn = fn; }
export function refreshSubtitle(id) { if (_refreshSubtitleFn) _refreshSubtitleFn(id); }

export function markViewing(id) {
  viewingId = id;
  unreadIds.delete(id);
  if (lastSessions.length && _renderSidebarSessionsFn) _renderSidebarSessionsFn(lastSessions);
  updateTabBadge();
}
export function clearViewing() {
  viewingId = null;
  updateTabBadge();
}

// Count unique sessions that are unread or awaiting permission.
export function updateTabBadge() {
  const attention = new Set(lastSessions.filter(isUnread).map(s => s.id));
  for (const id of pendingPermissionCounts.keys()) attention.add(id);
  const n = attention.size;
  document.title = n > 0 ? `(${n}) SR Code` : 'SR Code';
  if ('setAppBadge' in navigator) {
    if (n > 0) navigator.setAppBadge(n).catch(() => {});
    else if ('clearAppBadge' in navigator) navigator.clearAppBadge().catch(() => {});
  }
}

// --- render mode (shared between render.js writer and state reader) ---
export let renderMode = 'md';
try {
  if (localStorage.getItem('usher.renderMode') === 'raw') renderMode = 'raw';
} catch {/* private mode */}
export function setRenderModeValue(v) { renderMode = v; }

// --- drafts (shared between detail.js writer and state's input listener) ---

// growPrompt sizes the textarea to its content (CSS min/max-height clamp it to
// 1–3 lines). The delegated input listener covers every view; call it directly
// after a programmatic clear, which fires no input event.
export function growPrompt(el) {
  if (!el) return;
  el.style.height = 'auto';
  el.style.height = el.scrollHeight + 'px';
}

// Per-session prompt drafts. Routing swaps innerHTML, so unsent text in #prompt
// would vanish on switch — stash it here keyed by the mounted view, restore on
// re-mount. In-memory only (survives switching, not refresh). currentDraftKey is
// null on views with no managed draft (list/new) so their #prompt can't clobber.
const promptDrafts = new Map();
export let currentDraftKey = null;
export function setCurrentDraftKey(v) { currentDraftKey = v; }

export function restoreDraft(promptEl) {
  if (!promptEl || !currentDraftKey) return;
  const d = promptDrafts.get(currentDraftKey);
  if (d) { promptEl.value = d; growPrompt(promptEl); }
}

// Only serialize attachments at the agent boundary. The textarea always
// contains the user's own text, even during upload, retry and history recall.
const draftAttachments = new Map();

export function draftFiles(key) {
  return draftAttachments.get(key) || [];
}

export function setDraftFiles(key, files) {
  if (files.length) draftAttachments.set(key, files);
  else draftAttachments.delete(key);
  if (currentDraftKey === key) {
    document.getElementById('prompt')?.dispatchEvent(new Event('attachmentschange'));
  }
}

export function promptText(key, text) {
  const files = draftFiles(key);
  if (files.some(f => !f.path)) return '';
  return [text, ...files.map(f => '[file: ' + f.path + ']')].filter(Boolean).join('\n');
}

// Older drafts put a reference before the next words typed. New sends
// put each reference on its own line after the user's text.
export function splitPrompt(source) {
  const files = [];
  if (!source?.includes('[file: /')) return {text:source || '', files};
  const lines = source.split('\n');
  const body = [];
  for (const line of lines) {
    // Only turn references to managed uploads into chips. A user can
    // legitimately include other file paths in a prompt or code sample.
    const match = /^\[file: (\/(?:[^\r\n]*?\/)?attachments\/[^/\r\n]+\/[^/\r\n]+?)\](?: (.*))?\r?$/.exec(line);
    if (!match) {
      body.push(line);
      continue;
    }
    files.push({path:match[1]});
    if (match[2]) body.push(match[2]);
  }
  return {text:body.join('\n'), files};
}

export function promptSummary(source) {
  const {text, files} = splitPrompt(source);
  return [text, ...files.map(f => '📎 ' + f.path.split('/').pop())].filter(Boolean).join(' ');
}

// A session title derived from the first prompt can end mid-reference.
export function displaySessionTitle(title) {
  return title?.replace(/\[file: \/[^\n\]]*(?:\]|$)/gm, 'Attachment');
}

export function clearDraft() {
  if (!currentDraftKey) return;
  promptDrafts.delete(currentDraftKey);
  setDraftFiles(currentDraftKey, []);
}

// A request may finish after routing to a different conversation. Restore
// rejected sends and edited queue items only to their original draft.
export function appendDraft(key, source) {
  const {text, files} = splitPrompt(source);
  const input = key === currentDraftKey && document.getElementById('prompt');
  const before = input ? input.value : promptDrafts.get(key);
  const value = [before, text].filter(Boolean).join('\n\n');
  promptDrafts.set(key, value);
  if (files.length) setDraftFiles(key, [...draftFiles(key), ...files]);
  if (input) {
    input.value = value;
    input.dispatchEvent(new Event('input', {bubbles:true}));
  }
}

// --- send history (ArrowUp/ArrowDown in prompt) ---

const historyStore = new Map();
const maxHistory = 64;

export function pushSendHistory(key, text) {
  if (!key || !text) return;
  let h = historyStore.get(key);
  if (!h) { h = []; historyStore.set(key, h); }
  if (h.length && h[h.length - 1] === text) return;
  h.push(text);
  if (h.length > maxHistory) h.shift();
}

let histNavKey = null;
let histNavIdx = -1;
let histNavSaved = '';

export function historyNavigate(key, promptEl, direction) {
  if (!promptEl || !key || promptEl.dataset.uploading) return;
  const h = historyStore.get(key);
  if (!h || h.length === 0) return;
  if (histNavKey !== key) {
    histNavKey = key;
    histNavIdx = h.length;
    histNavSaved = promptText(key, promptEl.value);
  }
  const prev = histNavIdx;
  if (direction < 0) {
    histNavIdx = Math.max(0, histNavIdx - 1);
  } else {
    histNavIdx = Math.min(h.length, histNavIdx + 1);
  }
  if (histNavIdx === prev) return;
  const {text, files} = splitPrompt(histNavIdx < h.length ? h[histNavIdx] : histNavSaved);
  promptEl.value = text;
  promptDrafts.set(key, text);
  setDraftFiles(key, files);
  promptEl.selectionStart = promptEl.value.length;
  promptEl.selectionEnd = promptEl.value.length;
  growPrompt(promptEl);
}

export function resetHistoryNav() {
  histNavKey = null;
  histNavIdx = -1;
  histNavSaved = '';
}

document.addEventListener('input', (e) => {
  if (e.target && e.target.id === 'prompt') {
    growPrompt(e.target);
    if (currentDraftKey) promptDrafts.set(currentDraftKey, e.target.value);
  }
});

document.addEventListener('focusout', (e) => {
  if (e.target && e.target.id === 'prompt') {
    resetHistoryNav();
  }
});

// Kept for cached sidebar.js versions that expand archived sessions by folder.
export const cwdExpanded = new Set();

// --- utility functions ---

export function esc(s) {
  return String(s).replace(/[&<>"']/g, c => ({
    '&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'
  }[c]));
}

export function fmt(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d)) return '';
  return d.toLocaleString(undefined, {
    year: 'numeric', month: 'numeric', day: 'numeric',
    hour: 'numeric', minute: '2-digit',
  });
}

// --- teardown helpers (used by multiple views on route change) ---

export function closeES() {
  if (currentES) { currentES.close(); currentES = null; }
  closeTerminalES();
  clearViewing();
}
export function closeTerminalES() {
  if (currentTerminalES) { currentTerminalES.close(); currentTerminalES = null; }
}
