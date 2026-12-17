// usher SPA: detail view + main chat + new session.

import {
  esc, root, subtitle, closeES, closeTerminalES,
  currentDetailId, setCurrentDetailId, setCurrentDraftKey,
  setSuppressAppendScroll,
  isNearBottom, markViewing, setCurrentES,
  restoreDraft, clearDraft, growPrompt,
  pushSendHistory, historyNavigate, resetHistoryNav,
  registerRefreshSubtitle, loadModelCatalogs, fetchSessions,
} from './state.js';
import {
  renderMarkdown, appendChatMessage, renderToolPart, renderThinkingPart,
  turnFooterHTML, updateMessageTs, turnCopyText, turnMetaHTML,
  backendMark, backendName, formatTokens, renderTranscriptBody, copyText,
} from './render.js';
import { readingPosition, restoreReadingPosition, updateTurnActivity, setupOutline } from './conversation.js';
import { openTerminalScreen, wireTerminalControls, measureCols } from './terminal.js';
import { setupFilesPanel, fileQuote } from './filesview.js';
import { render as renderTrajectory } from './trajectory.js';
import { loadSidebar } from './sidebar.js';
import { loadList } from './list.js';
import { makeDropdown } from './dropdown.js';

// --- detail-private state (not shared with other modules) ---

// Detail-view transcript sync. The live turn streams as server-grouped
// `part` SSE events (text and tool results alike, rendered into the live
// bubble as they happen). At turn end the bubble is promoted in place —
// its parts ARE the canonical server-rendered content, so no re-fetch is
// needed — unless the client knows it missed something (joined or
// reconnected mid-turn, steering prompt it didn't witness): then
// liveTurnDirty routes turn end through a full loadTranscript instead.
// Full fetches otherwise happen only on mount / reconnect-while-idle /
// load-earlier. Flags: detailStreaming (gate the reconnect re-fetch off a
// live turn), lastTranscriptSig (skip an unchanged rebuild), currentDetailId
// (ignore a re-fetch that resolves after the user navigated away).
let detailStreaming = false;
let lastTranscriptSig = '';

// The transcript turns the session status bar aggregates over: the last
// fetched window, extended live by noteLiveTurn as turns stream in (the next
// fetch replaces it wholesale, so live pushes never double-count).
let sessionTurns = [];
// innerHTML cache for the usage popover — rewriting identical HTML would
// restart CSS animations for no reason.
let lastBarDetailHTML = '';

// Bumped on every showDetail entry. showDetail awaits (session fetch, transcript)
// before opening its /events stream; a newer mount started during those awaits
// bumps this, so the superseded run bails instead of opening — and orphaning — a
// second EventSource that would write into the live view.
let detailEpoch = 0;

// The committed transcript turns currently in the DOM, as {key, node} in order.
// Lets loadTranscript reconcile incrementally (append only what's new) instead
// of wiping and re-rendering all ~100 turns on every turn-end — the latter is
// O(n) per turn and visibly janks long, tool-heavy sessions. Tracking the nodes
// explicitly (rather than re-querying by position) keeps the diff correct even
// when untracked client-only bubbles — errors, optimistic placeholders — sit in
// the same list.
let renderedTurns = [];

// The in-flight assistant turn, shared between the SSE part handler and the
// turn-end finalizer (module level on purpose — a closure-held node was the
// old detached-DOM trap when a reconcile removed it). parts accumulates the
// streamed TurnParts so the promote path can compute the turn's key; ts is
// the first part's server timestamp (display fallback when the exit payload
// carries none).
let liveTurn = null; // { node, parts: [TurnPart], ts }

// Set when the live bubble is known to be incomplete — the client joined or
// reconnected mid-turn, or a prompt it didn't send slipped in (steering /
// another frontend). A dirty turn finalizes via full loadTranscript; a clean
// one is promoted in place with zero fetches.
let liveTurnDirty = false;

// Transcript window: render the most recent `transcriptLimit` turns; "load
// earlier" grows it by a page and re-fetches. transcriptTotal is the server's
// full turn count (X-Transcript-Total), used to show/hide the button.
const TRANSCRIPT_PAGE = 50;
let transcriptLimit = TRANSCRIPT_PAGE;
let transcriptTotal = 0;

// --- trajectory view (dsh-style compact rows) ---
// Per-session view mode (chat | trajectory), in memory only. The trajectory
// is a projection of sessionTurns + the in-flight live turn — trajectory.js
// re-projects on a rAF throttle from the same update points the chat uses;
// it never fetches.
const detailViewModes = new Map();
let trajRAF = 0;
let viewToggleWired = false;
let hiddenChatPosition = null;
let refreshOutline;

function detailViewMode() {
  return detailViewModes.get(currentDetailId) || 'chat';
}

function setupViewToggle() {
  const pill = document.getElementById('view-pill');
  if (!pill) return;
  pill.hidden = false;
  if (!viewToggleWired) {
    viewToggleWired = true;
    document.getElementById('view-pill-chat').addEventListener('click', () => setViewMode('chat'));
    document.getElementById('view-pill-traj').addEventListener('click', () => setViewMode('trajectory'));
  }
  paintViewToggle();
}

function paintViewToggle() {
  const mode = detailViewMode();
  const chatBtn = document.getElementById('view-pill-chat');
  const trajBtn = document.getElementById('view-pill-traj');
  if (chatBtn) chatBtn.setAttribute('aria-pressed', mode === 'chat' ? 'true' : 'false');
  if (trajBtn) trajBtn.setAttribute('aria-pressed', mode === 'trajectory' ? 'true' : 'false');
}

function setViewMode(mode) {
  if (!currentDetailId) return;
  detailViewModes.set(currentDetailId, mode);
  paintViewToggle();
  applyViewMode();
}

// The two views share the composer below them. The hidden transcript keeps
// reconciling so switching back shows the latest conversation immediately.
function applyViewMode() {
  const mode = detailViewMode();
  const chat = document.getElementById('chat-scroll');
  const traj = document.getElementById('traj-root');
  if (!chat || !traj) return;
  if (mode === 'trajectory' && !chat.hidden) hiddenChatPosition = readingPosition(chat);
  chat.hidden = mode === 'trajectory';
  traj.hidden = mode !== 'trajectory';
  if (mode === 'chat') {
    restoreReadingPosition(chat, hiddenChatPosition);
    hiddenChatPosition = null;
    refreshOutline();
  } else renderTrajectoryNow();
}

function trajTurns() {
  if (liveTurn && liveTurn.parts.length) {
    return sessionTurns.concat([{ role: 'assistant', ts: liveTurn.ts, parts: liveTurn.parts }]);
  }
  return sessionTurns;
}

function renderTrajectoryNow() {
  const el = document.getElementById('traj-root');
  if (!el || el.hidden) return;
  const id = currentDetailId;
  renderTrajectory(el, trajTurns(), {
    turnOffset: Math.max(0, transcriptTotal - sessionTurns.length),
    more: transcriptTotal > renderedTurns.length,
    streaming: detailStreaming,
    onLoad: () => loadEarlier(id),
  });
}

// scheduleTrajRender re-projects on transcript/SSE updates. rAF-throttled:
// a streaming turn fires one part event per server group, and the full
// re-project is cheap — paint still only rewrites the visible window.
function scheduleTrajRender() {
  if (detailViewMode() !== 'trajectory' || trajRAF) return;
  trajRAF = requestAnimationFrame(() => {
    trajRAF = 0;
    renderTrajectoryNow();
  });
}

// The view pill is detail-route chrome (like the files toggle); hide it
// everywhere else. hashchange listeners run before app.js's route().
window.addEventListener('hashchange', () => {
  if (location.hash.startsWith('#/s/')) return;
  const pill = document.getElementById('view-pill');
  if (pill) pill.hidden = true;
});

function focusOnDesktop(el) {
  if (matchMedia('(min-width: 721px) and (pointer: fine)').matches) {
    el.focus({ preventScroll: true });
  }
}

const CHAT_WIDTH_KEY = 'usher.sessionChatWidth';
const CHAT_WIDTH_PROPERTY = '--session-chat-width';
const MIN_CHAT_WIDTH = 480;
const chatWidthStyle = document.documentElement.style;
try {
  const width = Number(localStorage.getItem(CHAT_WIDTH_KEY));
  if (Number.isFinite(width) && width >= MIN_CHAT_WIDTH) {
    chatWidthStyle.setProperty(CHAT_WIDTH_PROPERTY, width + 'px');
  }
} catch {/* private mode */}

function setupChatWidth(column) {
  const track = document.createElement('div');
  track.className = 'chat-width-track';
  track.innerHTML = `
    <div class="chat-width-frame">
      <div class="chat-width-handle" data-edge="left" role="separator" tabindex="0"
        aria-orientation="vertical" aria-controls="chat-scroll" aria-label="Resize chat from left"
        title="Drag to resize. Double-click to reset."></div>
      <div class="chat-width-handle" data-edge="right" role="separator" tabindex="0"
        aria-orientation="vertical" aria-controls="chat-scroll" aria-label="Resize chat from right"
        title="Drag to resize. Double-click to reset."></div>
    </div>`;
  column.appendChild(track);
  const frame = track.firstElementChild;
  const handles = frame.querySelectorAll('.chat-width-handle');

  const updateRanges = (width, max) => {
    for (const handle of handles) {
      handle.setAttribute('aria-valuemin', Math.min(MIN_CHAT_WIDTH, max));
      handle.setAttribute('aria-valuemax', max);
      handle.setAttribute('aria-valuenow', width);
    }
  };
  const measure = () => updateRanges(frame.clientWidth, track.clientWidth);
  const applyWidth = (requested) => {
    const max = track.clientWidth;
    const width = Math.min(max, Math.max(MIN_CHAT_WIDTH, Math.round(requested)));
    chatWidthStyle.setProperty(CHAT_WIDTH_PROPERTY, width + 'px');
    updateRanges(width, max);
    return width;
  };
  const saveWidth = (width) => {
    try { localStorage.setItem(CHAT_WIDTH_KEY, String(width)); } catch {/* private mode */}
  };
  const resetWidth = () => {
    chatWidthStyle.removeProperty(CHAT_WIDTH_PROPERTY);
    try { localStorage.removeItem(CHAT_WIDTH_KEY); } catch {/* private mode */}
    measure();
  };

  for (const handle of handles) {
    const direction = handle.dataset.edge === 'left' ? -1 : 1;
    handle.addEventListener('focus', measure);
    handle.addEventListener('dblclick', resetWidth);
    handle.addEventListener('keydown', event => {
      const step = event.shiftKey ? 96 : 32;
      const width = frame.clientWidth;
      const options = {
        ArrowLeft: width - direction * step, ArrowRight: width + direction * step,
        Home: MIN_CHAT_WIDTH, End: track.clientWidth,
      };
      if (event.key === 'Enter') {
        event.preventDefault();
        resetWidth();
      } else if (Object.hasOwn(options, event.key)) {
        event.preventDefault();
        saveWidth(applyWidth(options[event.key]));
      }
    });
    handle.addEventListener('pointerdown', event => {
      if (event.button !== 0 || !event.isPrimary || track.classList.contains('is-dragging')) return;
      event.preventDefault();
      handle.focus({ preventScroll: true });
      handle.setPointerCapture(event.pointerId);
      track.classList.add('is-dragging');
      const startX = event.clientX;
      const startWidth = frame.clientWidth;
      const original = chatWidthStyle.getPropertyValue(CHAT_WIDTH_PROPERTY);
      let width = startWidth;
      const move = next => {
        if (next.pointerId !== event.pointerId) return;
        // The column stays centered, so each edge moves by half the width change.
        width = applyWidth(startWidth + direction * 2 * (next.clientX - startX));
      };
      const finish = () => {
        handle.removeEventListener('pointermove', move);
        track.classList.remove('is-dragging');
        if (width !== startWidth) saveWidth(width);
        else chatWidthStyle.setProperty(CHAT_WIDTH_PROPERTY, original);
      };
      handle.addEventListener('pointermove', move);
      handle.addEventListener('lostpointercapture', finish, {once: true});
    });
  }
  measure();
}

// ---------- New session view ----------
//
// The dedicated route and the Vue home screen use the same composer.
export function showNewSession(prefillCwd) {
  setCurrentDetailId(null);
  setCurrentDraftKey(null);
  closeES();
  subtitle.textContent = '';

  const host = document.createElement('section');
  host.className = 'agent-home';
  host.setAttribute('aria-labelledby', 'agent-home-title');
  root.replaceChildren(host);
  mountSessionComposer(host, { prefillCwd, focus: true });
}

const folderIcon = '<svg width="17" height="17" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" aria-hidden="true"><path d="M2 5a1.5 1.5 0 0 1 1.5-1.5h4l2 2h7A1.5 1.5 0 0 1 18 7v8a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 2 15z"/></svg>';

function setupStartFolders(host, cwd, prompt) {
  const recent = host.querySelector('.start-recent');
  const list = host.querySelector('datalist');
  fetchSessions().then(sessions => {
    if (!host.isConnected) return;
    const active = (sessions || []).filter(s => s.cwd && !s.archived && !s.is_subagent);
    const time = s => Date.parse(s.last_input_at || s.last_event_at) || 0;
    active.sort((a, b) => time(b) - time(a));
    const folders = [...new Set(active.map(s => s.cwd))];
    list.replaceChildren(...folders.map(folder => new Option(folder, folder)));
    if (!folders.length || cwd.value) return;

    for (const path of folders.slice(0, 3)) {
      const button = document.createElement('button');
      button.type = 'button';
      button.title = path;
      const name = path.split('/').filter(Boolean).pop() || path;
      button.innerHTML = `${folderIcon}<strong>${esc(name)}</strong><span dir="auto">${esc(path)}</span>
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.5 12.5l9-9m-7 0h7v7"/></svg>`;
      button.addEventListener('click', () => {
        cwd.value = path;
        cwd.dispatchEvent(new Event('input', {bubbles: true}));
        prompt.focus();
      });
      recent.append(button);
    }
    recent.hidden = false;
  }).catch(() => { /* Manual directory entry remains available. */ });
}

// "default" is a transport sentinel. A chosen effort needs the actual model
// ID, while Auto leaves the backend's normal default resolution untouched.
function defaultModelId(backend, models, defaults) {
  if (defaults[backend]) return defaults[backend];
  const first = models[0]?.id;
  return backend === 'codex' && first && first !== 'default' ? first : '';
}

export function mountSessionComposer(host, { prefillCwd, focus = false } = {}) {
  host.innerHTML = `
    <div class="start-panel">
      <h1 id="agent-home-title">What should we work on?</h1>
      <form class="start-composer" aria-label="New session">
        <label class="start-folder">
          ${folderIcon}
          <span>Workspace</span>
          <input id="new-cwd" type="text" list="new-cwd-list" autocomplete="off"
                 spellcheck="false" autocapitalize="off" aria-label="Folder"
                 placeholder="Choose a folder or enter a path" required>
          <datalist id="new-cwd-list"></datalist>
        </label>
        <textarea id="prompt" rows="2" aria-label="Initial message" required
                  placeholder="Describe a task, ask a question, or paste code…"></textarea>
        <div class="start-toolbar">
          <div class="start-pickers" inert>
            <div id="new-backend"></div>
            <div id="new-model"></div>
            <div id="new-effort" hidden></div>
          </div>
          <button id="send" class="start-submit" type="submit" aria-label="Start session" title="Start session (Enter)" disabled>
            <svg width="20" height="20" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 16V4m-6 6 6-6 6 6"/></svg>
          </button>
        </div>
      </form>
      <p id="new-session-err" class="start-error" role="alert" hidden></p>
      <section class="start-recent" aria-labelledby="start-recent-title" hidden>
        <h2 id="start-recent-title">Recent workspaces</h2>
      </section>
    </div>
  `;
  const form = host.querySelector('form');
  const promptEl = host.querySelector('#prompt');
  const sendBtn = host.querySelector('#send');
  const cwdEl = host.querySelector('#new-cwd');
  const errEl = host.querySelector('#new-session-err');
  const effortMount = host.querySelector('#new-effort');
  if (prefillCwd) cwdEl.value = prefillCwd;
  if (focus) focusOnDesktop(promptEl);
  setupStartFolders(host, cwdEl, promptEl);

  let catalog;
  let modelId = '';
  const saved = key => {
    try { return localStorage.getItem(key) || ''; } catch { return ''; }
  };
  const remember = (key, value) => {
    try { localStorage.setItem(key, value); } catch { /* Private mode */ }
  };
  const modelKey = () => 'usher.newModel.' + backendDD.getValue();
  const effortKey = () => 'usher.newEffort.' + backendDD.getValue() + '.' + modelId;
  const effortDD = makeDropdown({
    label: 'Thinking level',
    boundary: host,
    filterable: false,
    placeholder: 'Auto',
    onChange: value => remember(effortKey(), value),
  });
  effortMount.append(effortDD.el);

  function renderEffort() {
    const backend = backendDD.getValue();
    const models = catalog.models[backend] || [];
    const selected = modelDD.getValue();
    modelId = selected === 'default' ? defaultModelId(backend, models, catalog.defaults) : selected;
    const levels = models.find(m => m.id === modelId)?.thinking_levels || [];
    effortMount.hidden = !levels.length;
    effortDD.setOptions([
      { id: '', label: 'Auto' },
      ...levels.map(id => ({ id, label: id === 'xhigh' ? 'Extra high' : id.charAt(0).toUpperCase() + id.slice(1) })),
    ]);
    const preferred = saved(effortKey());
    effortDD.setValue(levels.includes(preferred) ? preferred : '');
  }

  const modelDD = makeDropdown({
    label: 'Model',
    boundary: host,
    placeholder: 'Model',
    allowCustom: true,
    onChange: id => {
      remember(modelKey(), id);
      renderEffort();
    },
  });
  host.querySelector('#new-model').append(modelDD.el);

  function renderModels() {
    const backend = backendDD.getValue();
    const models = catalog.models[backend] || [];
    const def = defaultModelId(backend, models, catalog.defaults);
    const options = [
      { id: 'default', label: models.find(m => m.id === def)?.display_name || def || 'Default' },
      ...models.filter(m => m.id !== 'default' && m.id !== def)
        .map(m => ({ id: m.id, label: m.display_name || m.id })),
    ];
    const preferred = saved(modelKey());
    modelDD.setOptions(options);
    modelDD.setValue(options.some(o => o.id === preferred) ? preferred : 'default');
    renderEffort();
  }

  const backendDD = makeDropdown({
    label: 'Agent',
    boundary: host,
    filterable: false,
    placeholder: 'Agent',
    icon: backendMark,
    onChange: name => {
      remember('usher.newBackend', name);
      renderModels();
    },
  });
  host.querySelector('#new-backend').append(backendDD.el);

  function updateSubmit() {
    sendBtn.disabled = !catalog || form.hasAttribute('aria-busy') || !cwdEl.value.trim() || !promptEl.value.trim();
  }
  form.addEventListener('input', updateSubmit);
  loadModelCatalogs().then(data => {
    if (!host.isConnected) return;
    catalog = data;
    const backends = data.backends.length ? data.backends : ['claude'];
    backendDD.setOptions(backends.map(name => ({
      id: name,
      label: backendName(name, name.charAt(0).toUpperCase() + name.slice(1)),
    })));
    const preferred = saved('usher.newBackend');
    if (backends.includes(preferred)) backendDD.setValue(preferred);
    renderModels();
    host.querySelector('.start-pickers').inert = false;
    updateSubmit();
  });

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (sendBtn.disabled) return;
    errEl.hidden = true;
    form.setAttribute('aria-busy', 'true');
    sendBtn.disabled = true;
    sendBtn.setAttribute('aria-label', 'Starting session…');
    const effort = effortDD.getValue();
    try {
      const res = await fetch('/api/sessions', {
        method: 'POST',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify({
          cwd: cwdEl.value.trim(),
          initial_message: promptEl.value,
          backend: backendDD.getValue(),
          model: effort ? modelId + '#' + effort : modelDD.getValue(),
        }),
      });
      const body = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(body.error || ('HTTP ' + res.status));
      loadSidebar();
      if (host.isConnected) location.hash = '#/s/' + encodeURIComponent(body.id);
    } catch (ex) {
      errEl.textContent = String(ex.message || ex);
      errEl.hidden = false;
      form.removeAttribute('aria-busy');
      sendBtn.setAttribute('aria-label', 'Start session');
      updateSubmit();
    }
  });
  promptEl.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      form.requestSubmit();
    }
  });
}

// composerMarkup renders the message composer, or — for a transcript-only
// session (`read_only`, e.g. dsh) — a subtle note in its place. Such a session
// is rendered from disk, so sending and interrupting belong to the agent's own
// embedded UI and the composer is never rendered.
function composerMarkup(sess, readOnly) {
  if (readOnly) {
    const notes = {
      dsh: 'Read-only: dsh sessions are rendered from disk; use the embedded DeepSeek Harness interface to interact.',
      'kiro-legacy': 'Read-only: a legacy kiro (v1/v2 engine) session rendered from disk; the v3 engine cannot resume it.',
    };
    return `<div class="read-only-note">${esc(notes[sess.backend] || `Read-only: ${sess.backend} sessions are rendered from disk.`)}</div>`;
  }
  return `
        <div class="composer">
          <div id="attach-chips" class="attach-chips" hidden></div>
          <textarea id="prompt" rows="1" aria-label="Message" placeholder="Message this session…"></textarea>
          <div class="composer-bar">
            <div class="composer-tools">
              <button id="upload-btn" class="upload-btn" type="button" title="Attach a file" aria-label="Attach a file">
                <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" aria-hidden="true"><path d="M8 3v10M3 8h10"/></svg>
              </button>
              <input id="upload-input" type="file" hidden>
              <button id="auto-approve-toggle" class="auto-approve-toggle" type="button"
                aria-pressed="${sess.auto_approve ? 'true' : 'false'}"
                aria-label="Auto-approve tool calls" title="Auto-approve tool calls">
                <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linejoin="round" aria-hidden="true"><path d="M8 1.7 13 4v4c0 2.5-2.5 4.5-5 6.1C5.5 12.5 3 10.5 3 8V4zM5.8 7.8l1.4 1.4 3-3"/></svg>
                <span class="toggle-val">${sess.auto_approve ? 'Auto' : 'Ask'}</span>
              </button>
              <button id="term-toggle" class="term-toggle" type="button" aria-pressed="${sess.terminal_open ? 'mixed' : 'false'}"
                ${sess.terminal_available ? '' : 'disabled'}
                aria-label="Terminal"
                title="${sess.terminal_available ? 'show or hide this session’s shell — hiding keeps it running; type exit in the shell to end it' : 'terminal unavailable: tmux is not installed'}">
                <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="1.6" y="2.8" width="12.8" height="10.4" rx="2"/><path d="m4.5 5.8 2 2-2 2M8.5 9.8H11"/></svg>
              </button>
            </div>
            <div class="composer-send">
              <div class="model-select-wrap">
                <button id="model-summary" class="model-summary" type="button" title="Model and effort settings" aria-expanded="false" hidden></button>
                <div id="settings-pop" class="settings-pop" hidden>
                  <div class="settings-row" id="settings-row-model"><span class="settings-label">model</span><span id="model-mount" class="model-mount"></span></div>
                  <div class="settings-row" id="settings-row-effort" hidden><span class="settings-label">effort</span><span id="effort-mount" class="model-mount"></span></div>
                </div>
              </div>
              <div class="session-usage-wrap">
                <button id="session-usage" class="session-usage" type="button" hidden
                  aria-expanded="false" aria-controls="session-usage-detail"></button>
                <div id="session-usage-detail" class="session-usage-detail" hidden></div>
              </div>
              <button id="send" class="send-circle" type="button" title="send"></button>
            </div>
          </div>
        </div>`;
}

// ---------- Detail view ----------

function setupTranscript(sess) {
  const chat = document.getElementById('chat-scroll');
  chat.dataset.cwd = sess.cwd || '';
  chat.tabIndex = -1;
  hiddenChatPosition = null;
  refreshOutline = setupOutline(chat);
  setupChatWidth(chat.parentElement);
  setupFilesPanel(sess.id, sess.cwd);
  setupViewToggle();
  applyViewMode();
}

export async function showDetail(id) {
  const epoch = ++detailEpoch;
  closeES();
  // Fresh view: reset sync state so a prior session's signature/stream flag
  // can't suppress this one's first render.
  setCurrentDetailId(id);
  markViewing(id); // clear unread + exclude while open
  setCurrentDraftKey('s:' + id);
  lastTranscriptSig = '';
  renderedTurns = [];
  stopThinkTimer();
  liveTurn = null;
  liveTurnDirty = false;
  sessionTurns = [];
  clearTimeout(usageRefreshTimer);
  lastBarDetailHTML = '';
  transcriptLimit = TRANSCRIPT_PAGE;
  transcriptTotal = 0;
  detailStreaming = false;
  subtitle.textContent = 'session detail';

  let sess;
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(id));
    if (!res.ok) {
      root.innerHTML = '<div class="err">session not found</div>';
      return;
    }
    sess = await res.json();
  } catch (e) {
    root.innerHTML = '<div class="err">' + esc(String(e)) + '</div>';
    return;
  }
  if (epoch !== detailEpoch || currentDetailId !== id) return;

  // Show title / cwd / short id in the page header subtitle so it stays
  // visible while transcript / response sections scroll. Mirrors how main
  // chat surfaces its focus block — the page header is the only sticky
  // band, no fragile second-tier sticky element.
  renderSessionSubtitle(sess);

  // Transcript-only backends (dsh): rendered from disk, never sent to.
  const readOnly = !!sess.read_only;

  if (sess.is_subagent) {
    root.innerHTML = `
      <div class="detail-row">
      <div class="detail-col"><div id="chat-scroll" class="chat-area session-transcript" data-backend="${esc(sess.backend || '')}"></div><div id="traj-root" class="traj-root" hidden></div></div>
      <aside id="files-panel" class="files-panel" hidden></aside>
      </div>
    `;
    setupTranscript(sess);
    openSubagentEventStream(id);
    await loadTranscript(id);
    return;
  }

  root.innerHTML = `
    <div class="detail-row">
    <div class="detail-col">
    <div id="chat-scroll" class="chat-area session-transcript" data-backend="${esc(sess.backend || '')}" tabindex="-1" role="region" aria-label="Conversation"></div>
    <div id="traj-root" class="traj-root" hidden></div>
      <section class="send-anchor session-dock">
        <button class="jump-latest" type="button" hidden>
          <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 3v9m-4-4 4 4 4-4"/></svg>
          Latest
        </button>
        <div class="composer-context">
          ${readOnly ? '' : `<div id="session-activity" class="session-activity" data-running="${sess.status === 'running' || sess.status === 'awaiting_permission'}">
            <span class="session-activity-running" role="status">Agent working</span>
            <span class="session-activity-review" role="status">Approval required</span>
          </div>`}
          <div id="session-bar" class="session-bar" hidden>
            <span id="session-bar-stats" class="session-bar-stats"></span>
            <div class="session-bar-usage-wrap">
              <button id="session-bar-usage" class="session-bar-usage" type="button"
                aria-expanded="false" aria-controls="session-bar-usage-detail"
                title="Session token usage and cache breakdown"></button>
              <div id="session-bar-usage-detail" class="session-bar-usage-detail" hidden></div>
            </div>
          </div>
        </div>
        ${composerMarkup(sess, readOnly)}
        <div id="term-panel" class="term-panel" hidden>
          <div class="term-head">
            <span class="term-head-title">terminal</span>
            <button id="term-expand" type="button" aria-expanded="false" title="expand / shrink terminal">
              <svg viewBox="0 0 10 6" width="10" height="6" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="M1 5l4-4 4 4"/></svg>
            </button>
            <button id="term-hide" type="button" title="hide terminal — the shell keeps running in the background">×</button>
          </div>
          <div class="term-screen"><pre id="term-grid" class="term-grid muted">connecting…</pre></div>
          <div class="term-input-row">
            <span class="term-prompt" aria-hidden="true">$</span>
            <textarea id="term-input" rows="1" placeholder="command…" aria-label="terminal command"></textarea>
            <button id="term-send" type="button">run</button>
          </div>
          <div class="term-keys" id="term-keys">
            <button type="button" id="term-ctrl-toggle" aria-expanded="false" title="show ctrl-key row">ctrl</button>
            <button type="button" data-control="escape">esc</button>
            <button type="button" data-control="tab">tab</button>
            <button type="button" data-control="up" aria-label="up">↑</button>
            <button type="button" data-control="down" aria-label="down">↓</button>
            <button type="button" data-control="left" aria-label="left">←</button>
            <button type="button" data-control="right" aria-label="right">→</button>
            <button type="button" data-control="enter">⏎</button>
          </div>
          <div class="term-ctrl-menu" id="term-ctrl-menu" hidden>
            <button type="button" data-control="ctrl-c">^C</button>
            <button type="button" data-control="ctrl-z">^Z</button>
            <button type="button" data-control="ctrl-d">^D</button>
            <button type="button" data-control="ctrl-x">^X</button>
            <button type="button" data-control="ctrl-o">^O</button>
            <button type="button" data-control="ctrl-w">^W</button>
            <button type="button" data-control="ctrl-k">^K</button>
            <button type="button" data-control="ctrl-u">^U</button>
          </div>
        </div>
      </section>
    </div>
    <aside id="files-panel" class="files-panel" hidden></aside>
    </div>
  `;

  setupTranscript(sess);

  await loadTranscript(id);
  if (epoch !== detailEpoch) return; // superseded before we wired the streams

  // Per-turn model override. Codex re-resumes its thread on a model change;
  // claude/opencode2 pass it per invocation. Choice persists per session.
  let sessionModel = null;
  let followSessionModel = null;
  let sessionEffort = null;
  let effectiveModelId = () => '';
  let effectiveEffort = () => '';
  if (sess.backend === 'claude' || sess.backend === 'opencode2' || sess.backend === 'codex' || sess.backend === 'kiro' || sess.backend === 'agy') {
    const mount = document.getElementById('model-mount');
    if (mount) {
      sessionModel = makeDropdown({
        placeholder: 'model',
        allowCustom: true,
        onChange: (v) => {
          try { localStorage.setItem('usher.sessionModel.' + id, v); } catch {/* private mode */}
          renderEffort();
          updateSummary();
        },
      });
      sessionModel.el.classList.add('model-dd');
      mount.appendChild(sessionModel.el);
      // Reasoning-effort row (ChatGPT-style settings popover) — only shown
      // when the effective model exposes variants; the choice rides the
      // model id as #variant.
      const effortMount = document.getElementById('effort-mount');
      const effortRow = document.getElementById('settings-row-effort');
      sessionEffort = makeDropdown({
        placeholder: 'effort',
        onChange: (v) => {
          try { localStorage.setItem('usher.sessionEffort.' + id, v); } catch {/* private mode */}
          updateSummary();
        },
      });
      sessionEffort.el.classList.add('model-dd', 'effort-dd');
      if (effortMount) effortMount.appendChild(sessionEffort.el);
      const summaryEl = document.getElementById('model-summary');
      const updateSummary = () => {
        if (!summaryEl) return;
        const label = sessionModel.getDisplayLabel ? sessionModel.getDisplayLabel() : '';
        const effort = effectiveEffort();
        const text = label + (effort ? ' · ' + effort : '');
        summaryEl.textContent = text || 'Model';
        summaryEl.hidden = false;
      };
      let catalogChoices = [];
      let restingName = (sess.runtime && sess.runtime.model) || '';
      let restingId = (sess.runtime && sess.runtime.model) || '';
      let restingEffort = (sess.runtime && sess.runtime.effort) || '';
      const baseOf = (m) => { const i = String(m || '').indexOf('#'); return i < 0 ? String(m || '') : String(m).slice(0, i); };
      const variantOf = (m) => { const i = String(m || '').indexOf('#'); return i < 0 ? '' : String(m).slice(i + 1); };
      const displayNameOf = (mid) => {
        const base = baseOf(mid);
        const hit = catalogChoices.find(m => m.id === base);
        return (hit && (hit.display_name || hit.id)) || '';
      };
      // The id the next send would run as: explicit override wins, else the
      // session's live/default model.
      effectiveModelId = () => {
        const override = sessionModel.getValue() || '';
        if (override) return override;
        return restingId;
      };
      // The effort the next send would use; hidden (empty) when the effective
      // model exposes no effort levels.
      effectiveEffort = () => (sessionEffort && effortRow && !effortRow.hidden)
        ? (sessionEffort.getValue() || '') : '';
      const renderEffort = () => {
        if (!sessionEffort) return;
        const base = baseOf(effectiveModelId());
        const entry = catalogChoices.find(m => m.id === base);
        const levels = (entry && entry.thinking_levels) || [];
        if (!levels.length) {
          if (effortRow) effortRow.hidden = true;
          return;
        }
        if (effortRow) effortRow.hidden = false;
        let saved = '';
        try { saved = localStorage.getItem('usher.sessionEffort.' + id) || ''; } catch {/* private mode */}
        const current = variantOf(effectiveModelId()) || saved || restingEffort;
        sessionEffort.setOptions([
          { id: '', label: 'auto' },
          ...levels.map(l => ({ id: l, label: l })),
        ]);
        sessionEffort.setValue(levels.includes(current) ? current : '');
      };
      const buildOpts = () => {
        const restingBase = baseOf(restingId);
        const opts = [
          { id: '', label: restingName || 'Default' },
          ...catalogChoices.filter(m => m.id !== 'default' && m.id !== restingBase)
            .map(m => ({ id: m.id, label: m.display_name || m.id })),
        ];
        let current = '';
        try { current = localStorage.getItem('usher.sessionModel.' + id) || ''; } catch {/* private mode */}
        if (current && current !== restingBase && !opts.some(o => o.id === current)) {
          opts.push({ id: current, label: displayNameOf(current) || current });
        }
        return opts;
      };
      // Live-follow the session's model/effort at resting state: after a turn
      // the runtime event names what actually ran.
      followSessionModel = (model, effort) => {
        if ((sessionModel.getValue() || '') !== '') return;
        if (effort) restingEffort = effort;
        if (model) {
          restingId = model;
          restingName = displayNameOf(model) || model;
        }
        if (!model && !effort) return;
        sessionModel.setOptions(buildOpts());
        sessionModel.setValue('');
        renderEffort();
        updateSummary();
      };
      loadModelCatalogs().then(data => {
        catalogChoices = (data.models || {})[sess.backend] || [];
        // The resting (non-override) state shows the model the session is
        // actually running — named by the catalog when known, falling back to
        // the backend's default — instead of a bare "Default".
        if (restingId) {
          restingName = displayNameOf(restingId) || restingName || restingId;
        } else if (!restingName) {
          restingId = defaultModelId(sess.backend, catalogChoices, data.defaults);
          restingName = displayNameOf(restingId) || restingId || '';
        }
        // The dropdown is an OVERRIDE control: its resting state follows the
        // session's live model (above); only an explicit user pick
        // (persisted) changes what's sent.
        let current = '';
        try { current = localStorage.getItem('usher.sessionModel.' + id) || ''; } catch {/* private mode */}
        if (current && current === baseOf(restingId)) current = '';
        sessionModel.setOptions(buildOpts());
        sessionModel.setValue(current);
        renderEffort();
        updateSummary();
      });
    }
  }

  // Model name doubles as the settings trigger: click it to open the
  // model/effort popover; closes on outside click.
  const summaryBtn = document.getElementById('model-summary');
  const settingsPop = document.getElementById('settings-pop');
  if (summaryBtn && settingsPop) {
    const onDocClick = (e) => {
      // Detached targets are this popover's own re-rendered controls (the
      // dropdowns swap trigger innerHTML on open), not outside clicks.
      if (!e.target.isConnected) return;
      if (!settingsPop.contains(e.target) && !summaryBtn.contains(e.target)) closePop();
    };
    const closePop = () => {
      settingsPop.hidden = true;
      summaryBtn.setAttribute('aria-expanded', 'false');
      document.removeEventListener('click', onDocClick);
    };
    summaryBtn.addEventListener('click', () => {
      if (!settingsPop.hidden) { closePop(); return; }
      settingsPop.hidden = false;
      summaryBtn.setAttribute('aria-expanded', 'true');
      document.addEventListener('click', onDocClick);
    });
  }

  const chatEl = document.getElementById('chat-scroll');
  const column = chatEl.parentElement;
  const latest = column.querySelector('.jump-latest');
  chatEl.addEventListener('scroll', () => {
    latest.hidden = chatEl.scrollHeight - chatEl.clientHeight - chatEl.scrollTop < 8;
  }, { passive: true });
  latest.addEventListener('click', () => {
    chatEl.scrollTop = chatEl.scrollHeight;
    chatEl.focus({ preventScroll: true });
  });
  const promptEl = document.getElementById('prompt');
  const sendBtn = document.getElementById('send');
  const usageBtn = document.getElementById('session-usage');
  const usageDetail = document.getElementById('session-usage-detail');
  if (usageBtn && usageDetail) {
    usageBtn.addEventListener('click', () => {
      usageDetail.hidden = !usageDetail.hidden;
      usageBtn.setAttribute('aria-expanded', usageDetail.hidden ? 'false' : 'true');
    });
    usageBtn.addEventListener('blur', () => {
      usageDetail.hidden = true;
      usageBtn.setAttribute('aria-expanded', 'false');
    });
  }
  // Status-bar usage pill: click opens the cache-breakdown popover; closes on
  // outside click (same pattern as the model settings popover above).
  const barUsageBtn = document.getElementById('session-bar-usage');
  const barUsageDetail = document.getElementById('session-bar-usage-detail');
  if (barUsageBtn && barUsageDetail) {
    const onDocClick = (e) => {
      if (!e.target.isConnected) return;
      if (!barUsageDetail.contains(e.target) && !barUsageBtn.contains(e.target)) closeBarPop();
    };
    const closeBarPop = () => {
      barUsageDetail.hidden = true;
      barUsageBtn.setAttribute('aria-expanded', 'false');
      document.removeEventListener('click', onDocClick);
    };
    barUsageBtn.addEventListener('click', () => {
      if (!barUsageDetail.hidden) { closeBarPop(); return; }
      barUsageDetail.hidden = false;
      barUsageBtn.setAttribute('aria-expanded', 'true');
      document.addEventListener('click', onDocClick);
    });
  }
  renderSessionRuntime(sess.runtime);
  if (promptEl) restoreDraft(promptEl); // absent for a read-only session

  const autoBtn = document.getElementById('auto-approve-toggle');
  if (autoBtn) {
    autoBtn.addEventListener('click', async () => {
      const next = autoBtn.getAttribute('aria-pressed') !== 'true';
      autoBtn.disabled = true;
      try {
        const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/auto-approve', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ enabled: next }),
        });
        if (!res.ok) throw new Error('HTTP ' + res.status);
        autoBtn.setAttribute('aria-pressed', next ? 'true' : 'false');
        autoBtn.querySelector('.toggle-val').textContent = next ? 'Auto' : 'Ask';
        loadSidebar(); // refresh sidebar marker immediately
      } catch (e) {
        appendChatMessage({ role: 'error', content: 'auto-approve toggle failed: ' + String(e), ts: new Date().toISOString() });
      } finally {
        autoBtn.disabled = false;
      }
    });
  }

  // Terminal states: off, on, or bg (shell alive with the panel hidden).
  const termToggle = document.getElementById('term-toggle');
  const termPanel = document.getElementById('term-panel');
  const termInput = document.getElementById('term-input');
  const termSend = document.getElementById('term-send');
  let shellAlive = !!sess.terminal_open;
  let panelShown = false;
  let termStream = null;
  let terminalControlsWired = false;
  const TERM_ROW_PX = 16.25; // .term-grid 13px × line-height 1.25 (keep in sync with CSS)
  // The screen takes a little under half the chat viewport; the command and
  // key rows bring the complete terminal panel to roughly half-height.
  const onRows = () => Math.max(4, Math.floor(column.clientHeight * 0.38 / TERM_ROW_PX));
  const paintTermToggle = () => {
    if (!termToggle) return;
    const state = panelShown ? 'on' : (shellAlive ? 'bg' : 'off');
    termToggle.setAttribute('aria-pressed', state === 'on' ? 'true' : (state === 'bg' ? 'mixed' : 'false'));
  };
  const renderTerminal = () => {
    const stick = isNearBottom(chatEl);
    paintTermToggle();
    if (!panelShown) {
      if (termPanel) termPanel.hidden = true;
      termStream = null;
      closeTerminalES();
      return;
    }
    const rows = onRows();
    if (termPanel) termPanel.hidden = false;
    if (!terminalControlsWired) {
      wireTerminalControls(id);
      // Close the ctrl-key menu after a selection or outside click.
      const ctrlToggle = document.getElementById('term-ctrl-toggle');
      const ctrlMenu = document.getElementById('term-ctrl-menu');
      if (ctrlToggle && ctrlMenu) {
        const closeMenu = () => {
          ctrlMenu.hidden = true;
          ctrlToggle.setAttribute('aria-expanded', 'false');
          document.removeEventListener('click', onDocClick);
        };
        const onDocClick = (e) => {
          if (!ctrlMenu.contains(e.target) && !ctrlToggle.contains(e.target)) closeMenu();
        };
        ctrlToggle.addEventListener('click', () => {
          if (!ctrlMenu.hidden) { closeMenu(); return; }
          ctrlMenu.hidden = false;
          ctrlToggle.setAttribute('aria-expanded', 'true');
          document.addEventListener('click', onDocClick);
        });
        ctrlMenu.addEventListener('click', (e) => {
          if (e.target.closest('button[data-control]')) closeMenu();
        });
      }
      terminalControlsWired = true;
    }
    const gridEl = document.getElementById('term-grid');
    if (gridEl) {
      const box = gridEl.parentElement;
      // A few pixels of slack avoid a rounding scrollbar.
      box.style.height = Math.ceil(rows * TERM_ROW_PX) + 4 + 'px';
      const stream = openTerminalScreen(id, gridEl, measureCols(box), rows, () => {
        // Leave the closed message visible until the panel is collapsed.
        if (termStream !== stream) return;
        shellAlive = false;
        termStream = null;
        paintTermToggle();
        closeTerminalES();
      });
      termStream = stream;
    }
    if (stick) chatEl.scrollTop = chatEl.scrollHeight;
  };
  if (termToggle && termPanel) {
    termToggle.addEventListener('click', async () => {
      if (panelShown) {
        // Hide only — the shell keeps running (label flips to bg).
        panelShown = false;
        renderTerminal();
        return;
      }
      termToggle.disabled = true;
      try {
        // Reveal before measuring its width.
        termPanel.hidden = false;
        const box = document.getElementById('term-grid').parentElement;
        const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/terminal', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ cols: measureCols(box), rows: onRows() }),
        });
        if (!res.ok) {
          const body = await res.json().catch(() => ({}));
          throw new Error(body.error || ('HTTP ' + res.status));
        }
        shellAlive = true;
        panelShown = true;
      } catch (e) {
        appendChatMessage({ role: 'error', content: 'terminal: ' + String(e.message || e), ts: new Date().toISOString() });
      } finally {
        termToggle.disabled = !sess.terminal_available;
        renderTerminal();
      }
    });
    // Drawer header: expand toggles a tall viewport; hide mirrors the toggle's
    // hide path (the shell keeps running in the background).
    const termExpand = document.getElementById('term-expand');
    if (termExpand) {
      termExpand.addEventListener('click', () => {
        const tall = termPanel.classList.toggle('term-panel--tall');
        termExpand.setAttribute('aria-expanded', tall ? 'true' : 'false');
      });
    }
    const termHide = document.getElementById('term-hide');
    if (termHide) {
      termHide.addEventListener('click', () => {
        panelShown = false;
        termPanel.classList.remove('term-panel--tall');
        if (termExpand) termExpand.setAttribute('aria-expanded', 'false');
        renderTerminal();
      });
    }
    // Direct shell typing: the screen is focusable and forwards keystrokes —
    // printable chars batched (~30ms) through /terminal/type, special keys
    // through /terminal/control. The input row below stays as the
    // mobile/no-keyboard fallback.
    const termScreen = termPanel.querySelector('.term-screen');
    if (termScreen) {
      termScreen.tabIndex = 0;
      if (!termScreen.dataset.keysWired) {
        termScreen.dataset.keysWired = '1';
        let typeQueue = Promise.resolve();
        let typeBuf = '';
        let typeTimer = 0;
        const flushType = () => {
          clearTimeout(typeTimer);
          if (!typeBuf) return typeQueue;
          const text = typeBuf;
          typeBuf = '';
          typeQueue = typeQueue.then(() =>
            fetch('/api/sessions/' + encodeURIComponent(id) + '/terminal/type', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ text }),
            }).catch(() => {}));
          return typeQueue;
        };
        const sendKey = (control) => {
          typeQueue = typeQueue.then(() =>
            fetch('/api/sessions/' + encodeURIComponent(id) + '/terminal/control', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ control }),
            }).catch(() => {}));
        };
        const special = {
          Enter: 'enter', Backspace: 'backspace', Tab: 'tab', Escape: 'escape',
          Delete: 'delete', Home: 'home', End: 'end',
          PageUp: 'pageup', PageDown: 'pagedown',
          ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right',
        };
        termScreen.addEventListener('keydown', (e) => {
          if (e.isComposing) return; // IME composition stays on the input row
          if ((e.ctrlKey || e.metaKey) && e.key.length === 1 && /^[a-z]$/i.test(e.key)) {
            e.preventDefault();
            flushType();
            sendKey('ctrl-' + e.key.toLowerCase());
            return;
          }
          if (e.ctrlKey || e.metaKey || e.altKey) return; // ctrl-v etc. → paste event
          const key = special[e.key];
          if (key) {
            e.preventDefault();
            flushType();
            sendKey(key);
            return;
          }
          if (e.key.length === 1) {
            e.preventDefault();
            typeBuf += e.key;
            clearTimeout(typeTimer);
            typeTimer = setTimeout(flushType, 30);
          }
        });
        termScreen.addEventListener('paste', (e) => {
          e.preventDefault();
          const text = (e.clipboardData || window.clipboardData).getData('text');
          if (text) {
            typeBuf += text;
            flushType();
          }
        });
      }
      termScreen.addEventListener('click', () => termScreen.focus());
    }
    // Drag the drawer head to resize freely (Codex-style); the two-step
    // expand button still works alongside. Buttons inside the head don't
    // start a drag.
    const termHead = termPanel.querySelector('.term-head');
    if (termHead) {
      termHead.addEventListener('pointerdown', (e) => {
        if (e.target.closest('button')) return;
        e.preventDefault();
        const screen = termPanel.querySelector('.term-screen');
        if (!screen) return;
        termPanel.classList.remove('term-panel--tall');
        if (termExpand) termExpand.setAttribute('aria-expanded', 'false');
        const startY = e.clientY;
        const startH = screen.getBoundingClientRect().height;
        const move = (ev) => {
          const h = Math.min(window.innerHeight * 0.75, Math.max(64, startH + (startY - ev.clientY)));
          screen.style.height = Math.round(h) + 'px';
        };
        const up = () => {
          document.removeEventListener('pointermove', move);
          document.removeEventListener('pointerup', up);
        };
        document.addEventListener('pointermove', move);
        document.addEventListener('pointerup', up);
      });
    }
  }
  if (termInput && termSend) {
    let terminalRequestID = null;
    const submitTerminal = async () => {
      const text = termInput.value;
      if (!text || termSend.disabled || !shellAlive) return;
      termSend.disabled = true;
      termInput.disabled = true;
      try {
        terminalRequestID = terminalRequestID || (globalThis.crypto && globalThis.crypto.randomUUID
          ? globalThis.crypto.randomUUID()
          : Date.now() + '-' + Math.random().toString(16).slice(2));
        const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/terminal/input', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            text,
            request_id: terminalRequestID,
          }),
        });
        if (!res.ok) {
          const body = await res.json().catch(() => ({}));
          throw new Error(body.error || ('HTTP ' + res.status));
        }
        termInput.value = '';
        terminalRequestID = null;
      } catch (e) {
        appendChatMessage({ role: 'error', content: 'terminal input: ' + String(e.message || e), ts: new Date().toISOString() });
      } finally {
        termSend.disabled = false;
        termInput.disabled = false;
        termInput.focus();
      }
    };
    termSend.addEventListener('click', submitTerminal);
    termInput.addEventListener('input', () => { terminalRequestID = null; });
    termInput.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        submitTerminal();
      }
    });
  }

  const uploadBtn = document.getElementById('upload-btn');
  const uploadInput = document.getElementById('upload-input');
  const attachChips = document.getElementById('attach-chips');
  if (uploadBtn && uploadInput) {
    uploadBtn.addEventListener('click', () => uploadInput.click());
    uploadInput.addEventListener('change', async () => {
      const file = uploadInput.files[0];
      if (!file) return;
      uploadBtn.disabled = true;
      const form = new FormData();
      form.append('file', file);
      try {
        const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/upload', {
          method: 'POST', body: form,
        });
        if (!res.ok) {
          const err = await res.json().catch(() => ({}));
          appendChatMessage({ role: 'error', content: 'upload failed: ' + (err.error || 'HTTP ' + res.status), ts: new Date().toISOString() });
          return;
        }
        const { path } = await res.json();
        const prefix = promptEl.value && !promptEl.value.endsWith('\n') ? '\n' : '';
        const token = '[file: ' + path + '] ';
        promptEl.value += prefix + token;
        promptEl.focus();
        growPrompt(promptEl);
        // ChatGPT-style attachment chip inside the composer; × withdraws the
        // reference from the draft instead of scrolling the transcript.
        if (attachChips) {
          const chip = document.createElement('span');
          chip.className = 'attach-chip';
          const name = document.createElement('span');
          name.className = 'attach-name';
          name.textContent = file.name;
          name.title = path;
          const remove = document.createElement('button');
          remove.type = 'button';
          remove.setAttribute('aria-label', 'remove attachment');
          remove.textContent = '×';
          remove.addEventListener('click', () => {
            promptEl.value = promptEl.value.replace(token, '').replace(token.trim(), '');
            chip.remove();
            if (!attachChips.children.length) attachChips.hidden = true;
          });
          chip.appendChild(name);
          chip.appendChild(remove);
          attachChips.appendChild(chip);
          attachChips.hidden = false;
        }
      } catch (e) {
        appendChatMessage({ role: 'error', content: 'upload failed: ' + String(e), ts: new Date().toISOString() });
      } finally {
        uploadBtn.disabled = false;
        uploadInput.value = '';
      }
    });
  }

  // Keep one circular action button: ↑ send, or ■ stop while a turn runs and
  // the input is empty. Text in the input during a turn keeps ↑ — agents
  // accept mid-turn steering (the router queues it).
  const SEND_ICON = '<svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M8 13V3M3.5 7.5 8 3l4.5 4.5"/></svg>';
  const STOP_ICON = '<svg viewBox="0 0 16 16" width="13" height="13" fill="currentColor" aria-hidden="true"><rect x="3" y="3" width="10" height="10" rx="2"/></svg>';
  let actionPending = null; // null | send | cancel
  let sendAccepted = false;
  let sendLifecycleObserved = false;
  const activity = document.getElementById('session-activity');
  const renderAction = () => {
    if (activity) activity.dataset.running = String(detailStreaming);
    if (!promptEl || !sendBtn) return; // read-only: no composer to paint
    const hasText = promptEl.value.trim() !== '';
    const stop = (detailStreaming || actionPending) && !hasText;
    const label = stop ? 'Stop the current turn' : 'Send';
    if (sendBtn.title !== label) {
      sendBtn.classList.toggle('stop', stop);
      sendBtn.innerHTML = stop ? STOP_ICON : SEND_ICON;
      sendBtn.title = label;
      sendBtn.setAttribute('aria-label', label);
    }
    sendBtn.disabled = actionPending !== null || (!hasText && !stop);
  };

  const confirmRunningAction = () => {
    sendLifecycleObserved = true;
    if (sendAccepted) actionPending = null;
    renderAction();
  };
  openEventStream(id, chatEl, renderAction, confirmRunningAction);

  const submit = async () => {
    const text = promptEl.value;
    if (!text.trim() || actionPending) return;
    pushSendHistory('s:' + id, text);
    resetHistoryNav();
    actionPending = 'send';
    sendAccepted = false;
    sendLifecycleObserved = false;
    renderAction();
    promptEl.value = '';
    clearDraft();
    growPrompt(promptEl); // shrink back; programmatic clear fires no input event
    // Optimistic: show the user message immediately. The live bubble is
    // created by openEventStream on subprocess.started. Marked .optimistic so
    // the turn.user event (or a truth-up fetch) replaces it with the
    // canonical turn — same text, server timestamp.
    const el = document.getElementById('chat-scroll');
    if (el) el.querySelectorAll(':scope > .chat-loading').forEach(n => n.remove());
    const userNode = appendChatMessage({ role: 'user', content: text });
    if (userNode) userNode.classList.add('optimistic');
    try {
      // Effort rides the model id as #variant; "auto" (or no variant support)
      // sends the bare id, resting state sends '' (CLI default).
      let modelParam = sessionModel ? sessionModel.getValue() : '';
      const effort = effectiveEffort();
      if (effort) {
        const base = effectiveModelId();
        if (base) modelParam = base.split('#')[0] + '#' + effort;
      }
      const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text, model: modelParam }),
      });
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        appendChatMessage({ role: 'error', content: 'send failed: ' + (err.error || ('HTTP ' + res.status)), ts: new Date().toISOString() });
        actionPending = null;
        renderAction();
        return;
      }
      sendAccepted = true;
      // Wait for the running lifecycle event; it may precede this response.
      if (sendLifecycleObserved) {
        actionPending = null;
        renderAction();
      }
    } catch (e) {
      appendChatMessage({ role: 'error', content: String(e), ts: new Date().toISOString() });
      actionPending = null;
      renderAction(); // an SSE start may already have made this cancel
    }
  };

  const cancel = async () => {
    if (!detailStreaming || actionPending) return;
    actionPending = 'cancel';
    renderAction();
    try {
      const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/send', { method: 'DELETE' });
      if (!res.ok) throw new Error('HTTP ' + res.status);
    } catch (e) {
      appendChatMessage({ role: 'error', content: 'cancel failed: ' + String(e), ts: new Date().toISOString() });
    } finally {
      actionPending = null;
      renderAction();
    }
  };

  // Composer wiring is skipped for a read-only session: its transcript is
  // rendered from disk and interaction happens in the agent's embedded UI.
  if (promptEl && sendBtn) {
    sendBtn.addEventListener('click', () => {
      // Stop only when the input is empty; with text, mid-turn steering wins.
      if (detailStreaming && !promptEl.value.trim()) cancel();
      else submit();
    });
    promptEl.addEventListener('input', renderAction);
    renderAction();
    promptEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
        e.preventDefault();
        submit();
        return;
      }
      if (e.key === 'ArrowUp' && !e.isComposing) {
        if (promptEl.selectionStart === 0 || promptEl.value.length === 0) {
          e.preventDefault();
          historyNavigate('s:' + id, promptEl, -1);
        }
        return;
      }
      if (e.key === 'ArrowDown' && !e.isComposing) {
        if (promptEl.selectionStart === promptEl.value.length) {
          e.preventDefault();
          historyNavigate('s:' + id, promptEl, 1);
        }
        return;
      }
    });
    setupPasteImage(promptEl, id);
    focusOnDesktop(promptEl);
  }
}

// Subagents are read-only and intentionally do not stream partial output.
// Their lightweight server-side watcher emits subprocess.exit when a child
// turn completes; refetch the transcript then. turn.idle is the server's
// snapshot-on-connect event, so it also closes the subscribe/fetch race and
// reconciles completions that happened while the SSE connection was down.
function openSubagentEventStream(id) {
  const es = new EventSource('/api/sessions/' + encodeURIComponent(id) + '/events');
  setCurrentES(es);
  es.addEventListener('turn.idle', () => loadTranscript(id));
  es.addEventListener('subprocess.exit', () => loadTranscript(id));
  es.onerror = () => {/* SSE auto-reconnects; no user-visible noise */};
}

// openEventStream attaches SSE handlers to /api/sessions/{id}/events. The
// in-flight assistant turn renders inline at the bottom of the transcript:
// subprocess.started stands up the live bubble; each 'part' event (one
// server-grouped TurnPart — assistant text or a rendered tool result, the
// same shapes /transcript serves) appends into it as it happens; 'turn.user'
// adopts our optimistic echo as the canonical user turn; subprocess.exit
// promotes the live bubble in place (full fetch only when the turn is
// dirty — see finalizeTurn). Turn errors surface via the 'error' event.
function openEventStream(id, chatEl, renderAction, confirmRunningAction) {
  const es = new EventSource('/api/sessions/' + encodeURIComponent(id) + '/events');
  setCurrentES(es);

  let opened = false;
  // On reconnect (not the first connect) re-fetch to fill any gap. Mid-turn
  // the live stream owns the bubble, so just mark the turn dirty — events
  // during the outage are gone (the broker has no replay) and the turn-end
  // full fetch will reconcile.
  es.onopen = () => {
    if (opened) {
      if (detailStreaming) liveTurnDirty = true;
      else loadTranscript(id);
    }
    opened = true;
  };

  const setLoadEarlierDisabled = (v) => {
    const b = document.querySelector('#chat-scroll > .load-earlier');
    if (b) b.disabled = v;
    const other = document.querySelector('.outline-earlier');
    if (other) other.disabled = v;
  };
  const onIdle = () => {
    detailStreaming = false;
    stopThinkTimer();
    renderAction();
    setLoadEarlierDisabled(false);
  };
  const onRunning = () => {
    detailStreaming = true;
    // Confirm a successful send through the turn lifecycle.
    confirmRunningAction();
    setLoadEarlierDisabled(true);
  };
  // beginTurn stands up the live bubble + running-state UI for
  // a turn. It's the single idempotent entry point for every way a turn
  // surfaces: subprocess.started (live), turn.active (server snapshot on a
  // mid-turn connect), and the lazy first-part fallback. The guard makes it
  // safe when two of those race (e.g. connecting in the window between the
  // session flipping to running and subprocess.started being published).
  const beginTurn = () => {
    if (liveTurn) return; // already tracking a turn
    ensureLiveTurn();
    onRunning();
  };

  const handlers = {
    // Sent by the server on connect when the session is already mid-turn (the
    // started event predates this subscribe). beginTurn is idempotent, so if a
    // real subprocess.started also lands (connect raced the turn starting) it
    // won't double the bubble. Parts that flowed before this subscribe are
    // gone (no broker replay) — mark the turn dirty so its end reconciles via
    // a full fetch. The mount-time loadTranscript already shows the turn's
    // earlier parts as a committed partial turn; only the live bubble starts
    // from now.
    'turn.active': () => {
      beginTurn();
      liveTurnDirty = true;
    },
    // Counterpart to turn.active: the server says no turn is running. If we still
    // think one is — our subprocess.exit was dropped on a broken connection and
    // the turn ended before we reconnected — finalize now, else send stays
    // disabled and the preview streams on forever. No-op on a normal idle connect
    // (detailStreaming already false).
    'turn.idle': () => {
      if (!detailStreaming) return;
      liveTurn = null;
      liveTurnDirty = false; // the full fetch below reconciles everything
      onIdle();
      loadTranscript(id);
      refreshSubtitle(id); // recover metadata when subprocess.exit was missed
    },
    'subprocess.started': () => beginTurn(),
    // One server-grouped TurnPart (assistant text or a rendered tool result)
    // appended to the in-progress turn. subprocess.started / turn.active
    // normally create the bubble, but if both were missed stand it up now —
    // via beginTurn so running-state UI is wired too, not just a bubble.
    'part': (d) => {
      if (!liveTurn) beginTurn();
      appendLivePart(d);
    },
    'part.delta': (d) => {
      if (!liveTurn) beginTurn();
      appendLiveDelta(d);
    },
    'turn.status': (d) => {
      if (!liveTurn) beginTurn();
      if (liveTurn && d && d.status === 'thinking') showThinking(liveTurn.node);
    },
    // The canonical user prompt hit the jsonl. Adopt our optimistic echo
    // (stamp the persisted ts, commit it). No echo means the prompt came
    // from another frontend: render it immediately, ahead of the live
    // assistant bubble that subprocess.started may already have created.
    // Keep the turn dirty as well: for mid-turn steering the prompt closed
    // assistant output this client may not have witnessed, so the turn-end
    // fetch still reconciles the complete canonical order.
    'turn.user': (d) => {
      if (!d || !d.content) return;
      const el = document.getElementById('chat-scroll');
      if (!el) return;
      const t = { role: 'user', content: d.content, ts: d.ts };
      const echo = [...el.querySelectorAll(':scope > .chat-message.user.optimistic')]
        .reverse()
        .find(n => {
          const c = n.querySelector('.content');
          return c && c.dataset.raw === d.content;
        });
      if (echo) {
        updateMessageTs(echo, d.ts);
        echo.classList.remove('optimistic');
        renderedTurns.push({ key: turnKey(t), node: echo });
        transcriptTotal++;
        noteLiveTurn(t);
        return;
      }
      const node = appendChatMessage(t);
      if (node) {
        if (liveTurn && liveTurn.node && liveTurn.node.parentNode === el) {
          el.insertBefore(node, liveTurn.node);
        }
        renderedTurns.push({ key: turnKey(t), node });
        transcriptTotal++;
        noteLiveTurn(t);
      }
      liveTurnDirty = true;
    },
    'session.runtime': (d) => {
      renderSessionRuntime(d);
      if (followSessionModel && d) followSessionModel(d.model, d.effort);
    },
    'subprocess.exit': (d) => {
      // Failed/unconfirmed exits follow an explicit error event. Keep that
      // error bubble visible instead of reconciling it away as a successful turn.
      if (d && d.reason && d.reason !== 'local_command') {
        onIdle();
        return;
      }
      // Promote the live bubble in place (its parts are already the
      // canonical server-rendered content), or — when this client missed
      // part of the turn — reconcile via a full fetch. See finalizeTurn.
      finalizeTurn(id, d);
      onIdle();
      // A just-created session opened as "(untitled)"; by now the server has
      // its real title/cwd, so refresh the header too.
      refreshSubtitle(id);
    },
    'error': (d) => {
      const msg = d.message || JSON.stringify(d);
      if (liveTurn) {
        updateMessageTs(liveTurn.node, new Date().toISOString());
        // Keep .optimistic: an error isn't a canonical transcript turn, so a
        // full fetch should clear it. Streamed parts stay visible above the
        // error text until then (they're canonical in the jsonl anyway).
        liveTurn.node.className = 'chat-message error optimistic';
        stopThinking(liveTurn.node);
        liveTurn.node.querySelector('.role-label').textContent = 'Error';
        const div = document.createElement('div');
        div.className = 'content';
        div.dataset.raw = msg;
        div.innerHTML = renderMarkdown(msg);
        liveTurn.node.appendChild(div);
        liveTurn = null;
      } else {
        const n = appendChatMessage({ role: 'error', content: msg, ts: new Date().toISOString() });
        if (n) n.classList.add('optimistic');
      }
      // The promote path never removes stale optimistic nodes; route the next
      // turn end through a full fetch so this error bubble gets cleaned up.
      liveTurnDirty = true;
      onIdle();
    },
  };

  Object.entries(handlers).forEach(([name, fn]) => {
    es.addEventListener(name, (ev) => {
      // addEventListener('error', …) also catches EventSource's native
      // connection-error event (a plain Event on every disconnect/reconnect),
      // which has no .data. Server-sent events always carry data:, so a
      // missing payload means a native error — ignore it (es.onerror handles
      // reconnect) instead of rendering a spurious "{}" error bubble.
      if (ev.data == null) return;
      let data;
      try { data = JSON.parse(ev.data); } catch { data = { raw: ev.data }; }
      try { fn(data); } catch (e) { console.error('handler error', name, e); }
    });
  });

  es.onerror = () => {/* SSE auto-reconnects; no user-visible noise */};
}

// ---------- Main chat view ----------

export async function showMainChat(id) {
  setCurrentDetailId(null);
  setCurrentDraftKey('c:' + id);
  closeES();
  subtitle.innerHTML = `<span class="subtitle-left"><strong class="session-title">Router</strong></span>`;

  root.innerHTML = `
    <div id="chat-scroll" class="chat-area">
      <section class="send-anchor">
        <div class="composer">
          <textarea id="prompt" rows="1" placeholder="message… (try /help)"></textarea>
          <div class="composer-bar">
            <div class="composer-send"><button id="send">send</button></div>
          </div>
        </div>
      </section>
    </div>
  `;

  const promptEl = document.getElementById('prompt');
  const sendBtn = document.getElementById('send');
  restoreDraft(promptEl);

  // The "thinking…" placeholder lives until this turn's `turn.done` (or an
  // error); one placeholder even across queued sends.
  let placeholder = null;
  const clearPlaceholder = () => { if (placeholder) { placeholder.remove(); placeholder = null; } };

  // Delivery contract: no replay, but the server registers the subscription
  // before the SSE headers flush. So: open the stream FIRST, refetch history
  // on EVERY open — anything after the fetch snapshot is guaranteed to
  // arrive on the stream. Messages streaming in mid-refetch are queued and
  // re-applied after it renders; chatMsgKeys dedups the overlap.
  let chatLoading = false;
  const pendingWhileLoading = [];

  const applyChatMessage = (data) => {
    const m = data.message || {};
    if (chatSeenKey(m)) return; // already rendered (refetch overlap)
    if (m.role === 'user') {
      // Adopt our optimistic echo (canonical ts, drop the optimistic mark);
      // no matching echo means another client sent it — render it.
      const list = document.getElementById('chat-scroll');
      const echo = list && [...list.querySelectorAll(':scope > .chat-message.user.optimistic')]
        .find(n => { const c = n.querySelector('.content'); return c && c.dataset.raw === m.content; });
      if (echo) {
        updateMessageTs(echo, m.ts);
        echo.classList.remove('optimistic');
        markChatSeen(m);
      } else {
        appendChatMessage(m);
        markChatSeen(m);
      }
    } else {
      clearPlaceholder();
      appendChatMessage(m);
      markChatSeen(m);
    }
    if (data.focus) renderFocus(data.focus);
  };

  const refetchChat = async () => {
    chatLoading = true;
    try {
      await loadMainChatInfo(id);
      await loadChatMessages(id);
    } finally {
      chatLoading = false;
      // Re-apply anything that streamed in mid-fetch; chatSeenKey skips what
      // the fetched snapshot already contained.
      while (pendingWhileLoading.length) applyChatMessage(pendingWhileLoading.shift());
    }
  };

  const es = new EventSource('/api/mainchats/' + encodeURIComponent(id) + '/events');
  setCurrentES(es);
  es.onopen = () => { refetchChat(); };
  es.onerror = () => {/* auto-reconnect; onopen refetches */};
  es.addEventListener('message', (ev) => {
    if (ev.data == null) return;
    let data;
    try { data = JSON.parse(ev.data); } catch { return; }
    if (chatLoading) { pendingWhileLoading.push(data); return; }
    applyChatMessage(data);
  });
  es.addEventListener('turn.done', () => { clearPlaceholder(); });

  const submit = async () => {
    const text = promptEl.value;
    if (!text.trim() || sendBtn.disabled) return;
    pushSendHistory('c:' + id, text);
    resetHistoryNav();
    sendBtn.disabled = true;
    promptEl.value = '';
    clearDraft();
    growPrompt(promptEl); // shrink back; programmatic clear fires no input event
    const userNode = appendChatMessage({ role: 'user', content: text });
    if (userNode) userNode.classList.add('optimistic');
    if (!placeholder) placeholder = appendChatMessage({ role: 'agent', content: 'thinking…', _placeholder: true });
    try {
      const res = await fetch('/api/mainchats/' + encodeURIComponent(id) + '/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text }),
      });
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        clearPlaceholder();
        // Rejected (429 queue full / 500 persist failure): the message was
        // NOT accepted — drop the echo and restore the draft for a retry.
        if (userNode) userNode.remove();
        promptEl.value = text;
        growPrompt(promptEl);
        appendChatMessage({ role: 'error', content: err.error || 'send failed', ts: new Date().toISOString() });
      }
      // 202 accepted: everything else arrives over SSE.
    } catch (e) {
      clearPlaceholder();
      if (userNode) userNode.remove();
      promptEl.value = text;
      growPrompt(promptEl);
      appendChatMessage({ role: 'error', content: String(e), ts: new Date().toISOString() });
    } finally {
      sendBtn.disabled = false;
      promptEl.focus();
    }
  };

  sendBtn.addEventListener('click', submit);
  promptEl.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      submit();
      return;
    }
    if (e.key === 'ArrowUp' && !e.isComposing) {
      if (promptEl.selectionStart === 0 || promptEl.value.length === 0) {
        e.preventDefault();
        historyNavigate('c:' + id, promptEl, -1);
      }
      return;
    }
    if (e.key === 'ArrowDown' && !e.isComposing) {
      if (promptEl.selectionStart === promptEl.value.length) {
        e.preventDefault();
        historyNavigate('c:' + id, promptEl, 1);
      }
      return;
    }
  });
  setupPasteImage(promptEl, id);
  focusOnDesktop(promptEl);
}

function renderSessionSubtitle(sess) {
  // The title is the session-actions menu trigger ("title as menu"): the
  // popover + handlers are the sidebar kebab's, reading everything off the
  // button's datasets. Both showDetail and refreshSubtitle come through
  // here, so the datasets track every action applied to the on-screen
  // session. The chevron sits OUTSIDE the truncating title span so a long
  // title can't ellipsize it away.
  if (sess.is_subagent) {
    subtitle.innerHTML =
      backendMark(sess.backend) +
      `<span class="subtitle-left">` +
        `<strong class="session-title">${esc(sess.title || sess.agent_name || '(subagent)')}</strong>` +
        `<span class="session-id">${esc(sess.id.slice(0, 8))}</span>` +
        `<span class="session-cwd">${esc(sess.cwd || '')}</span>` +
      `</span>`;
    return;
  }
  subtitle.innerHTML =
    backendMark(sess.backend) +
    `<span class="subtitle-left">` +
      `<button type="button" class="subtitle-menu"` +
        ` data-id="${esc(sess.id)}" data-archived="${sess.archived ? '1' : '0'}"` +
        ` data-pinned="${sess.pinned ? '1' : '0'}" data-status="${esc(sess.status || '')}"` +
        ` data-cwd="${esc(sess.cwd || '')}" aria-label="session actions" aria-haspopup="menu">` +
        `<strong class="session-title">${esc(sess.title || '(untitled)')}</strong>` +
        `<svg class="subtitle-chevron" viewBox="0 0 10 6" width="10" height="6" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="M1 1l4 4 4-4"/></svg>` +
      `</button>` +
      `<span class="session-id">${esc(sess.id.slice(0, 8))}</span>` +
      `<span class="session-cwd">${esc(sess.cwd || '')}</span>` +
    `</span>`;
}

// refreshSubtitle re-reads the session so the header picks up a title/cwd that
// filled in after the view opened (a brand-new session opens as "(untitled)";
// the server has the real values once the first turn lands). Guarded by
// currentDetailId so a late fetch can't write into a view already left.
async function refreshSubtitle(id) {
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(id));
    if (!res.ok) return;
    const sess = await res.json();
    if (id !== currentDetailId) return;
    renderSessionSubtitle(sess);
    renderSessionRuntime(sess.runtime);
  } catch {/* ignore */}
}
registerRefreshSubtitle(refreshSubtitle);

// ----- live turn (streamed parts) -----

let thinkTimer = null;
function showThinking(node) {
  const role = node.querySelector('.role');
  if (role.querySelector('.turn-progress')) return;
  const progress = document.createElement('span');
  progress.className = 'turn-progress';
  progress.textContent = 'Thinking';
  role.append(progress);
  stopThinkTimer();
  const t0 = Date.now();
  thinkTimer = setInterval(() => {
    if (!progress.isConnected) {
      stopThinkTimer();
      return;
    }
    progress.textContent = `Thinking · ${Math.floor((Date.now() - t0) / 1000)}s`;
  }, 1000);
}
function stopThinkTimer() {
  if (thinkTimer) { clearInterval(thinkTimer); thinkTimer = null; }
}
function stopThinking(node) {
  node.querySelector('.turn-progress')?.remove();
  stopThinkTimer();
}

// ensureLiveTurn stands up the optimistic assistant bubble the streamed parts
// render into. Parts-shaped from birth (empty parts array → role header only)
// so it matches the structure of a committed turn.
function ensureLiveTurn() {
  if (liveTurn) return liveTurn;
  const node = appendChatMessage({ role: 'assistant', parts: [], _live: true });
  if (!node) return null;
  node.classList.add('optimistic');
  liveTurn = { node, parts: [], partNodes: [], ts: '', preview: null, previewText: '', previewRAF: 0, acceptDeltas: true };
  showThinking(node);
  return liveTurn;
}

// appendLiveDelta grows one ephemeral text block from protocol deltas. It is
// deliberately not added to lt.parts: the complete JSONL-derived part remains
// canonical and replaces this preview when it arrives.
function appendLiveDelta(d) {
  if (!d || !d.delta) return;
  const lt = ensureLiveTurn();
  if (!lt) return;
  if (!lt.acceptDeltas) return;
  stopThinking(lt.node);
  if (!lt.preview) {
    lt.preview = document.createElement('div');
    lt.preview.className = 'content stream-preview';
    lt.node.appendChild(lt.preview);
  }
  lt.previewText += d.delta;
  if (lt.previewRAF) return;
  lt.previewRAF = requestAnimationFrame(() => {
    lt.previewRAF = 0;
    if (!lt.preview) return;
    const chat = document.getElementById('chat-scroll');
    const stick = chat && isNearBottom(chat);
    lt.preview.dataset.raw = lt.previewText;
    lt.preview.innerHTML = renderMarkdown(lt.previewText);
    if (stick) chat.scrollTop = chat.scrollHeight;
  });
}

// appendLivePart renders one streamed "part" SSE event into the live bubble,
// using the same renderers committed turns use (renderToolPart / markdown) —
// the server grouped and rendered the content, so live and canonical views
// can't diverge. The part is also accumulated on liveTurn for the turn-end
// promote (finalizeTurn).
function appendLivePart(d) {
  const p = d && d.part;
  if (!p) return;
  const lt = ensureLiveTurn();
  if (!lt) return;
  // Pi emits pending tool cards before results; enrich the matching card even
  // when parallel calls finish out of order instead of rendering a duplicate.
  let enrichIndex = -1;
  if (p.type === 'tool' && (p.content || p.failed)) {
    for (let i = lt.parts.length - 1; i >= 0; i--) {
      const prev = lt.parts[i];
      if (prev.type === 'tool' && !prev.content && !prev.failed &&
          prev.toolName === p.toolName && prev.toolTarget === p.toolTarget) {
        enrichIndex = i;
        break;
      }
    }
  }
  const enrichTool = enrichIndex >= 0;
  if (enrichTool) lt.parts[enrichIndex] = p;
  else lt.parts.push(p);
  scheduleTrajRender();
  if (!lt.ts && d.ts) lt.ts = d.ts;
  const chat = document.getElementById('chat-scroll');
  const stick = chat && isNearBottom(chat);
  if (d.model) {
    const roleEl = lt.node.querySelector('.role');
    if (roleEl) roleEl.title = d.model;
  }
  stopThinking(lt.node);
  if (p.type === 'thinking' && lt.preview) {
    cancelAnimationFrame(lt.previewRAF);
    lt.previewRAF = 0;
    lt.preview.remove();
    lt.preview = null;
    lt.previewText = '';
  }
  if (p.type !== 'tool' && lt.preview) {
    if (lt.previewRAF) cancelAnimationFrame(lt.previewRAF);
    lt.previewRAF = 0;
    lt.preview.classList.remove('stream-preview');
    lt.preview.dataset.raw = p.content || '';
    lt.preview.innerHTML = renderMarkdown(p.content || '');
    lt.partNodes.push(lt.preview);
    lt.preview = null;
    lt.previewText = '';
    lt.acceptDeltas = false; // discard this item's protocol tail after JSONL lands
    if (stick) chat.scrollTop = chat.scrollHeight;
    return;
  }
  if (p.type === 'tool') {
    if (lt.preview) liveTurnDirty = true;
    lt.acceptDeltas = true; // a later assistant item starts a new preview phase
  } else {
    lt.acceptDeltas = false;
  }
  const tmpl = document.createElement('template');
  tmpl.innerHTML = p.type === 'tool'
    ? renderToolPart(p, true)
    : p.type === 'thinking'
      ? renderThinkingPart(p, true)
      : renderTranscriptBody(p.content);
  const partNode = tmpl.content.firstElementChild;
  if (enrichTool && lt.partNodes.length) {
    const oldNode = lt.partNodes[enrichIndex];
    if (oldNode.open && partNode.matches('details')) partNode.open = true;
    oldNode.replaceWith(partNode);
    lt.partNodes[enrichIndex] = partNode;
  } else {
    lt.node.appendChild(partNode);
    lt.partNodes.push(partNode);
  }
  if (p.type === 'tool' || p.type === 'thinking') updateTurnActivity(lt.node, lt.parts, chat, true);
  if (stick && chat) chat.scrollTop = chat.scrollHeight;
}

// finalizeTurn settles the live bubble at turn end. Clean path (the common
// case): promote it in place — its parts are the canonical server-rendered
// content, so committing the node needs no fetch at all. Dirty path (the
// client knows it missed something: joined or reconnected mid-turn, an
// unwitnessed steering prompt): fall back to a full loadTranscript, which
// drops the optimistic nodes and renders canonical turns.
//
// The promoted key is computed from the streamed parts; if it ever diverges
// from the canonical key (e.g. a thinking-only first message shifts the
// turn's timestamp), the next full fetch's reconcile replaces that one node
// — promotion only has to be good enough to self-heal, not perfect.
function finalizeTurn(id, d) {
  if (liveTurn && liveTurn.preview) liveTurnDirty = true;
  if (liveTurnDirty) {
    liveTurnDirty = false;
    liveTurn = null; // loadTranscript removes the optimistic node
    loadTranscript(id);
    return;
  }
  if (!liveTurn) return;
  const lt = liveTurn;
  liveTurn = null;
  if (!lt.parts.length) {
    // Nothing canonical to commit (interrupted before output, or an input
    // that produced no assistant turn) — drop the empty shell.
    lt.node.remove();
    return;
  }
  // Prefer the canonical turn timestamp from the exit payload (it is read
  // from the jsonl, so the key matches a later transcript fetch exactly);
  // fall back to the first part's ts.
  const ts = (d && d.assistant_ts) || lt.ts;
  const chat = lt.node.parentElement;
  const stick = chat && isNearBottom(chat);
  stopThinking(lt.node);
  updateMessageTs(lt.node, ts);
  lt.node.classList.remove('optimistic');
  updateTurnActivity(lt.node, lt.parts, chat);
  lt.node.insertAdjacentHTML('beforeend', turnFooterHTML({ uuid: d && d.assistant_uuid }));
  if (stick) chat.scrollTop = chat.scrollHeight;
  renderedTurns.push({ key: turnKey({ role: 'assistant', ts, parts: lt.parts }), node: lt.node });
  transcriptTotal++;
  // The exit payload carries no usage, so the pill picks this turn's tokens
  // up on the next fetch; counts and duration update now. The debounced
  // tail refresh below backfills this turn's usage/footer shortly after.
  noteLiveTurn({ role: 'assistant', ts, parts: lt.parts });
  scheduleUsageRefresh(id);
  updateLoadEarlier(id);
}

// A promoted live turn is committed before the jsonl carries its usage, so
// its tok/duration footer (stamped only by appendChatMessage) and its share
// of the status bar are missing until an unrelated full refetch — and even
// then the reconcile keeps the promoted node when the key matches, so the
// footer never appears. refreshTailUsage re-fetches just the transcript
// tail (the smallest window covering the trailing usage-less turns) and
// merges positionally, guarded by the same turnKey the reconcile uses (or
// its parts fingerprint when the promoted ts diverged from the jsonl):
// no duplicates, no wholesale sessionTurns replacement. Debounced so rapid
// consecutive turns coalesce into one fetch.
let usageRefreshTimer = 0;

function scheduleUsageRefresh(id) {
  clearTimeout(usageRefreshTimer);
  usageRefreshTimer = setTimeout(() => { refreshTailUsage(id); }, 500);
}

async function refreshTailUsage(id) {
  try {
    // Trailing run of turns still missing usage (the promoted ones plus any
    // steering echoes after them); canonical history ends the run.
    let need = 0;
    for (let i = sessionTurns.length - 1; i >= 0 && need < TRANSCRIPT_PAGE; i--) {
      const t = sessionTurns[i];
      if (t.role === 'assistant' && t.usage) break;
      need++;
    }
    if (!need) return;
    // Alignment anchor: transcripts are append-only, so fetched turn j pairs
    // with sessionTurns[baseLen - tail.length + j]. Turns appended after this
    // point are past the window; a wholesale refetch is caught by the
    // usage/fingerprint guards below.
    const baseLen = sessionTurns.length;
    const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/transcript?limit=' + Math.min(need + 2, TRANSCRIPT_PAGE));
    if (!res.ok) return;
    const tail = (await res.json()) || [];
    // A late response must not merge into a view the user already left.
    if (id !== currentDetailId) return;
    let changed = false;
    for (let j = 0; j < tail.length; j++) {
      const ft = tail[j];
      if (!ft.usage) continue;
      const idx = baseLen - tail.length + j;
      if (idx < 0 || idx >= sessionTurns.length) continue;
      const st = sessionTurns[idx];
      if (st.usage || st.role !== ft.role) continue;
      // Same identity as the reconcile (turnKey) when it holds; the promoted
      // key's ts comes from the exit payload, which can diverge by ms from a
      // re-read of the jsonl — then the parts fingerprint decides.
      if (turnKey(st) !== turnKey(ft) && turnFingerprint(st) !== turnFingerprint(ft)) continue;
      const nodeKey = turnKey(st); // the key renderedTurns tracked at promotion
      sessionTurns[idx] = ft;
      stampTurnMeta(nodeKey, ft);
      changed = true;
    }
    if (changed) {
      updateSessionBar();
      scheduleTrajRender();
    }
  } catch { /* ignore — the next promotion or full refetch retries */ }
}

// turnFingerprint is turnKey minus the timestamp: role plus the parts
// fingerprint. Used to recognize a promoted turn whose ts (from the exit
// payload) diverged from the canonical jsonl ts.
function turnFingerprint(t) {
  return turnKey({role: t.role, parts: t.parts, content: t.content});
}

// stampTurnMeta adds the tok/duration footer segment to an already-rendered
// assistant turn once its usage arrives. No-op when the node is gone or the
// footer is already there.
function stampTurnMeta(key, t) {
  const r = renderedTurns.find(rt => rt.key === key);
  if (!r || !r.node.isConnected) return;
  const footer = r.node.querySelector('.turn-footer');
  if (!footer || footer.querySelector('.turn-meta')) return;
  const meta = turnMetaHTML(t);
  if (meta) footer.insertAdjacentHTML('beforeend', meta);
}

async function loadTranscript(id) {
  const epoch = detailEpoch;
  const limit = transcriptLimit;
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/transcript?limit=' + transcriptLimit);
    if (!res.ok) return;
    const turns = (await res.json()) || [];
    // A late re-fetch must not render into a view the user already left.
    if (id !== currentDetailId || epoch !== detailEpoch || limit !== transcriptLimit || detailStreaming) return;
    const total = parseInt(res.headers.get('X-Transcript-Total') || '', 10);
    transcriptTotal = Number.isFinite(total) ? total : turns.length;
    // Transcripts are append-only, so a change shows up as a longer list or a
    // mutated last turn. Skip the rebuild when nothing changed (no flicker /
    // scroll yank when there's nothing new).
    const last = turns[turns.length - 1];
    const sig = turns.length + ':' + (last ? JSON.stringify(last) : '');
    if (sig === lastTranscriptSig) { updateLoadEarlier(id); return; }
    const el = document.getElementById('chat-scroll');
    // Can't render now (view mid-transition): leave lastTranscriptSig untouched
    // so the next call retries this state instead of skipping it forever.
    if (!el) return;
    // Capture stick-to-bottom intent before any mutation changes the geometry.
    const position = readingPosition(el);
    // Drop the loading stub and any optimistic bubbles (the in-flight turn's
    // user/assistant placeholders) — they're about to be represented by their
    // canonical turns from this fetch.
    const hadOptimistic = !!el.querySelector(':scope > .chat-message.optimistic');
    el.querySelectorAll(':scope > .chat-loading, :scope > .chat-message.optimistic').forEach(n => n.remove());
    const committed = () => el.querySelectorAll(':scope > .chat-message:not(.optimistic)');
    // Self-heal: if our tracked turns drifted from what's actually in the DOM
    // (an earlier early-return, a caught exception, or a race), rebuild from
    // scratch. The old loadTranscript was stateless and so always matched the
    // server; this keeps the incremental path from silently losing an update.
    if (renderedTurns.length !== committed().length) {
      committed().forEach(n => n.remove());
      renderedTurns = [];
    }
    if (!turns.length) {
      if (hadOptimistic) return;
      renderedTurns.forEach(r => r.node.remove());
      renderedTurns = [];
      const empty = document.createElement('div');
      empty.className = 'chat-loading muted';
      empty.style.padding = '0.5rem';
      empty.textContent = 'No messages yet';
      el.appendChild(empty);
      lastTranscriptSig = sig;
      sessionTurns = turns;
      updateSessionBar();
      updateLoadEarlier(id);
      scheduleTrajRender();
      return;
    }
    // Reuse a message even when its index shifts after loading history.
    // Duplicate texts/timestamps occur in imports, so consume matches in order.
    const existing = new Map();
    for (const item of renderedTurns) {
      if (!existing.has(item.key)) existing.set(item.key, []);
      existing.get(item.key).push(item);
    }
    let cursor = el.querySelector(':scope > .chat-message');
    setSuppressAppendScroll(true);
    try {
      renderedTurns = turns.map(turn => {
        const key = turnKey(turn);
        const entry = existing.get(key)?.shift() || {key, node: appendChatMessage(turn)};
        if (entry.node === cursor) cursor = cursor.nextElementSibling;
        else if (cursor) el.insertBefore(entry.node, cursor);
        return entry;
      });
      for (const remaining of existing.values()) {
        for (const item of remaining) item.node.remove();
      }
    } finally {
      setSuppressAppendScroll(false);
    }
    // Update the dock before measuring the remaining transcript viewport.
    lastTranscriptSig = sig;
    sessionTurns = turns;
    updateSessionBar();
    updateLoadEarlier(id);
    restoreReadingPosition(el, position);
    scheduleTrajRender();
  } catch {/* ignore — lastTranscriptSig stays put, so the next call retries */}
}

function renderSessionRuntime(u) {
  const el = document.getElementById('session-usage');
  const detail = document.getElementById('session-usage-detail');
  if (!el || !detail) return;
  const context = Number(u && u.context_tokens) || 0;
  el.hidden = context <= 0;
  if (context <= 0) return;
  const max = Number(u.context_window) || 0;
  const pct = max > 0 ? Math.min(100, Math.max(0, context / max * 100)) : 0;
  el.classList.toggle('unknown', max <= 0);
  el.style.setProperty('--usage-pct', pct.toFixed(1) + '%');
  el.setAttribute('aria-label', max > 0
    ? 'Context ' + Math.round(pct) + '% used; show usage details'
    : 'Context limit unavailable; show usage details');
  el.title = max > 0 ? 'Context ' + Math.round(pct) + '% used' : 'Context limit unavailable';

  const rows = [];
  if (u.model) rows.push(`<div><strong>Model</strong><span>${esc(u.model)}</span></div>`);
  if (u.effort) rows.push(`<div><strong>Effort</strong><span>${esc(u.effort)}</span></div>`);
  rows.push(`<div><strong>Context</strong><span>${max > 0 ? esc(formatTokenCount(context) + ' / ' + formatTokenCount(max) + ' · ' + Math.round(pct) + '%') : esc(formatTokenCount(context) + ' / unavailable')}</span></div>`);
  detail.innerHTML = rows.join('');
}

function formatTokenCount(n) {
  n = Number(n) || 0;
  if (n < 1000) return String(n);
  if (n < 1000000) return (n / 1000).toFixed(n < 10000 ? 1 : 0).replace(/\.0$/, '') + 'k';
  return (n / 1000000).toFixed(n < 10000000 ? 1 : 0).replace(/\.0$/, '') + 'm';
}

// noteLiveTurn folds a turn that arrived over the live stream (user echo
// adopted, assistant bubble promoted) into the status bar's aggregate without
// waiting for the next transcript fetch.
function noteLiveTurn(t) {
  sessionTurns.push(t);
  if (t.role === 'user') refreshOutline();
  updateSessionBar();
  scheduleTrajRender();
}

// turnActiveMs is one assistant turn's active span in milliseconds: turn start
// to the last part's timestamp (same derivation as the per-turn footer in
// render.js). 0 when not derivable — such turns simply don't feed tok/s.
function turnActiveMs(t) {
  if (!t.ts || !t.parts || !t.parts.length) return 0;
  const start = Date.parse(t.ts);
  let last = 0;
  for (const p of t.parts) {
    const x = p.ts ? Date.parse(p.ts) : 0;
    if (x > last) last = x;
  }
  if (!start || !last || last <= start) return 0;
  return last - start;
}

// updateSessionBar re-aggregates the loaded transcript turns into the status
// strip above the composer: user-turn / assistant-step counts, output rate,
// and the usage pill with its cache-breakdown popover. Purely client-side.
// A session whose turns carry no usage at all (old transcripts, paginated
// codex windows) renders no strip — nothing new appears.
function updateSessionBar() {
  const bar = document.getElementById('session-bar');
  if (!bar) return;
  let turns = 0, steps = 0, activeMs = 0;
  let input = 0, output = 0, cacheRead = 0, cacheWrite = 0;
  for (const t of sessionTurns) {
    if (t.role === 'user') { turns++; continue; }
    if (t.role !== 'assistant') continue;
    steps += (t.parts || []).length;
    const u = t.usage;
    if (u) {
      input += u.input || 0;
      output += u.output || 0;
      cacheRead += u.cache_read || 0;
      cacheWrite += u.cache_write || 0;
    }
    activeMs += turnActiveMs(t);
  }
  const total = input + output + cacheRead + cacheWrite;
  if (total <= 0) { bar.hidden = true; return; }
  bar.hidden = false;
  let stats = `${turns} ${turns === 1 ? 'turn' : 'turns'} · ${steps} ${steps === 1 ? 'step' : 'steps'}`;
  const secs = activeMs / 1000;
  if (secs > 0 && output > 0) stats += ' · ' + formatTokens(Math.round(output / secs)) + ' tok/s';
  document.getElementById('session-bar-stats').textContent = stats;
  let label = formatTokens(total) + ' tok';
  if (cacheRead > 0 && input + cacheRead > 0) {
    label += ' · cache ' + Math.round(cacheRead / (input + cacheRead) * 100) + '%';
  }
  document.getElementById('session-bar-usage').textContent = label;
  const rows = [
    ['Uncached input', input],
    ['Cache read', cacheRead],
  ];
  if (cacheWrite > 0) rows.push(['Cache write', cacheWrite]); // codex never writes
  rows.push(['Output', output]);
  const html = rows.map(r => `<div><strong>${r[0]}</strong><span>${formatTokens(r[1])}</span></div>`).join('');
  if (html !== lastBarDetailHTML) {
    lastBarDetailHTML = html;
    document.getElementById('session-bar-usage-detail').innerHTML = html;
  }
}

// updateLoadEarlier shows a "load earlier" control at the top of the transcript
// when the server holds older turns beyond the current window, and removes it
// once the whole history is loaded. Disabled mid-turn (the window is shifting).
function updateLoadEarlier(id) {
  scheduleTrajRender();
  const el = document.getElementById('chat-scroll');
  if (!el) return;
  let btn = el.querySelector(':scope > .load-earlier');
  const more = transcriptTotal > renderedTurns.length;
  if (!more) {
    btn?.remove();
    refreshOutline();
    return;
  }
  if (!btn) {
    btn = document.createElement('button');
    btn.className = 'load-earlier';
    btn.type = 'button';
    btn.addEventListener('click', () => loadEarlier(id));
    el.insertBefore(btn, el.firstChild);
  } else if (el.firstChild !== btn) {
    el.insertBefore(btn, el.firstChild);
  }
  btn.disabled = detailStreaming;
  btn.textContent = '↑ load earlier (' + renderedTurns.length + '/' + transcriptTotal + ')';
  refreshOutline();
}

// loadEarlier grows the window by a page and re-fetches, anchoring the scroll so
// the prepended history doesn't yank the reader. No-op while a turn streams.
async function loadEarlier(id) {
  if (detailStreaming) return;
  const el = document.getElementById('chat-scroll');
  if (!el) return;
  transcriptLimit += TRANSCRIPT_PAGE;
  lastTranscriptSig = ''; // window changed — force the reconcile past the gate
  await loadTranscript(id);
}

// turnKey identifies a transcript turn for incremental reconcile. For user turns
// it uses content; for assistant turns it fingerprints the parts array.
function turnKey(t) {
  if (t.parts && t.parts.length) {
    return JSON.stringify([t.role, t.ts, t.parts.map(p => [
      p.type || '', p.toolName || '', p.toolTarget || '', p.content || '', !!p.failed,
      p.toolEdits?.map(edit => edit.path),
    ])]);
  }
  return JSON.stringify([t.role, t.ts, t.content || '']);
}

// chatMsgKeys tracks which persisted messages are rendered, across the two
// arrival paths (history refetch + SSE stream), so their overlap renders once.
// Reset by loadChatMessages, whose snapshot becomes the new ground truth.
let chatMsgKeys = new Set();
function chatKey(m) { return (m.role || '') + '\x00' + (m.ts || '') + '\x00' + (m.content || ''); }
function chatSeenKey(m) { return chatMsgKeys.has(chatKey(m)); }
function markChatSeen(m) { chatMsgKeys.add(chatKey(m)); }

async function loadChatMessages(id) {
  try {
    const res = await fetch('/api/mainchats/' + encodeURIComponent(id) + '/messages');
    if (!res.ok) return;
    const data = (await res.json()) || [];
    const list = document.getElementById('chat-scroll');
    if (!list) return;
    list.querySelectorAll(':scope > .chat-loading, :scope > .chat-message').forEach(n => n.remove());
    chatMsgKeys = new Set();
    setSuppressAppendScroll(true);
    try {
      for (const m of data) { appendChatMessage(m); markChatSeen(m); }
    } finally {
      setSuppressAppendScroll(false);
    }
    list.scrollTop = list.scrollHeight; // fresh main-chat load lands at the bottom
  } catch { /* ignore */ }
}

async function loadMainChatInfo(id) {
  try {
    const res = await fetch('/api/mainchats/' + encodeURIComponent(id));
    if (!res.ok) return;
    const info = await res.json();
    renderFocus(info.focus);
  } catch {}
}

function renderFocus(focus) {
  const left = `<span class="subtitle-left"><strong class="session-title">Router</strong></span>`;
  if (!focus || !focus.session_id) {
    subtitle.innerHTML = left;
    return;
  }
  const sid = esc(focus.session_id.slice(0, 8));
  subtitle.innerHTML =
    left +
    `<a href="#/s/${esc(focus.session_id)}" class="subtitle-focus">focus: ${sid}</a>`;
}

// Preserve the reader's place across resize / orientation change.
let _anchorEl = null;
let _anchorOff = 0;
document.addEventListener('scroll', (e) => {
  if (e.target.id !== 'chat-scroll') return;
  const r = e.target.getBoundingClientRect();
  const hit = document.elementFromPoint(r.left + r.width / 2, r.top + 1);
  const msg = hit && hit.closest('#chat-scroll > .chat-message');
  if (msg) { _anchorEl = msg; _anchorOff = msg.offsetTop - e.target.scrollTop; }
}, true);
window.addEventListener('resize', () => {
  const el = document.getElementById('chat-scroll');
  if (!el) return;
  if (_anchorEl && _anchorEl.isConnected) el.scrollTop = _anchorEl.offsetTop - _anchorOff;
});

// Fork click delegate. No confirmation: the fork is a pure server-side file
// copy (the source session is untouched) — success navigates into the branch.
document.addEventListener('click', async (e) => {
  const btn = e.target.closest('.turn-fork');
  if (!btn || !currentDetailId) return;
  btn.disabled = true;
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(currentDetailId) + '/fork', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ after_uuid: btn.dataset.uuid }),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      appendChatMessage({ role: 'error', content: 'fork failed: ' + (err.error || ('HTTP ' + res.status)), ts: new Date().toISOString() });
      return;
    }
    const data = await res.json();
    location.hash = '#/s/' + data.id;
  } catch (e2) {
    appendChatMessage({ role: 'error', content: 'fork failed: ' + String(e2), ts: new Date().toISOString() });
  } finally {
    btn.disabled = false;
  }
});

// Selection is local to one reply block or one read-only preview. Quotes
// become editable Markdown in the existing draft and never auto-submit.
const quoteButton = document.createElement('button');
quoteButton.type = 'button';
quoteButton.className = 'quote-selection';
quoteButton.textContent = 'Quote';
quoteButton.addEventListener('mousedown', e => e.preventDefault());
function dismissQuote() {
  quoteButton.onclick = null;
  quoteButton.remove();
}
function updateQuote() {
  const prompt = document.querySelector('.session-dock #prompt');
  const selection = window.getSelection();
  if (!prompt || !selection?.rangeCount || selection.isCollapsed) return dismissQuote();
  const range = selection.getRangeAt(0);
  const parent = range.commonAncestorContainer;
  const block = (parent.nodeType === Node.ELEMENT_NODE ? parent : parent.parentElement)
    ?.closest('.session-transcript > .assistant > .content');
  const quote = block ? {text: selection.toString()} : fileQuote(range);
  if (!quote?.text.trim()) return dismissQuote();
  const rect = range.getBoundingClientRect();
  const row = prompt.closest('.detail-row');
  if (quoteButton.parentElement !== row) row.append(quoteButton);
  quoteButton.style.left = Math.max(8, Math.min(innerWidth - quoteButton.offsetWidth - 8,
    rect.left + (rect.width - quoteButton.offsetWidth) / 2)) + 'px';
  quoteButton.style.top = Math.max(8, rect.top - quoteButton.offsetHeight - 6) + 'px';
  quoteButton.onclick = () => {
    const quoted = quote.text.replace(/\r\n?/g, '\n').replace(/^/gm, '> ');
    const start = prompt.value.length;
    prompt.setRangeText((start ? '\n\n' : '') + quoted + '\n\n', start, start, 'end');
    prompt.dispatchEvent(new Event('input', {bubbles: true}));
    quote.onQuote?.();
    selection.removeAllRanges();
    dismissQuote();
    prompt.focus({preventScroll: true});
    prompt.scrollTop = prompt.scrollHeight;
  };
}
document.addEventListener('selectionchange', updateQuote);
document.addEventListener('scroll', dismissQuote, true);
window.addEventListener('hashchange', dismissQuote);

// The reply and process outputs have independent copy actions.
document.addEventListener('click', (e) => {
  const btn = e.target.closest('.turn-copy');
  if (!btn) return;
  const turn = btn.closest('.chat-message');
  const text = turnCopyText(turn);
  if (!text) return;
  copyText(text).then((ok) => {
    if (!ok) return;
    btn.classList.add('copied');
    setTimeout(() => btn.classList.remove('copied'), 1200);
  });
});

// Copy button on tool block headers: copies the .tool-target text (path,
// command, or pattern) verbatim. Document-level delegate for the same reason
// as .turn-fork: transcript nodes get re-rendered.
document.addEventListener('click', (e) => {
  const btn = e.target.closest('.tool-copy');
  if (!btn) return;
  e.preventDefault(); // a click inside <summary> would otherwise toggle it
  const t = btn.closest('summary')?.querySelector('.tool-target');
  if (!t) return;
  copyText(t.textContent).then((ok) => {
    if (!ok) return;
    btn.classList.add('copied');
    setTimeout(() => btn.classList.remove('copied'), 1200);
  });
});

function setupPasteImage(el, sessionId) {
  if (!el || !sessionId) return;
  el.addEventListener('paste', async (e) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    for (let i = 0; i < items.length; i++) {
      if (!items[i].type.startsWith('image/')) continue;
      e.preventDefault();
      const file = items[i].getAsFile();
      if (!file) continue;
      const placeholder = '[uploading image…]';
      const start = el.selectionStart;
      el.setRangeText(placeholder, start, el.selectionEnd, 'end');
      el.selectionStart = start + placeholder.length;
      el.selectionEnd = start + placeholder.length;
      try {
        const fd = new FormData();
        fd.append('file', file, 'paste-' + Date.now() + '.' + (file.type.split('/')[1] || 'png'));
        const res = await fetch('/api/sessions/' + encodeURIComponent(sessionId) + '/upload', {
          method: 'POST',
          body: fd,
        });
        if (!res.ok) {
          const err = await res.json().catch(() => ({}));
          throw new Error(err.error || 'HTTP ' + res.status);
        }
        const data = await res.json();
        el.value = el.value.replace(placeholder, data.path);
      } catch (err) {
        el.value = el.value.replace(placeholder, '');
        el.value += '\n[upload failed: ' + String(err.message || err) + ']';
      } finally {
        growPrompt(el);
      }
      return;
    }
  });
}
