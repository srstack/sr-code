// usher SPA: detail view + main chat + new session.

import {
  imeKey, esc, root, subtitle, closeES,
  currentDetailId, setCurrentDetailId, setCurrentDraftKey,
  setSuppressAppendScroll,
  isNearBottom, markRead, currentES, setCurrentES,
  restoreDraft, clearDraft, growPrompt, appendDraft,
  draftFiles, setDraftFiles, promptText, displaySessionTitle,
  pushSendHistory, historyNavigate, resetHistoryNav,
  getLastSessions, registerRefreshSubtitle, loadModelCatalogs, refreshAgyModels, fetchSessions,
} from './state.js';
import {
  renderMarkdown, appendChatMessage, renderToolPart, renderThinkingPart,
  turnFooterHTML, updateMessageTs, turnCopyText, turnMetaHTML,
  backendMark, backendName, formatTokens, renderTextPart, uploadPreview, copyText,
} from './render.js';
import { readingPosition, restoreReadingPosition, updateTurnActivity, setupOutline } from './conversation.js';
import { byRecent } from './workspaces.js';
import { setupTerminal } from './terminal.js';
import { missingAnswer } from './activity.js';
import { setupSendQueue } from './sendqueue.js';
import { setupFilesPanel, fileQuote } from './filesview.js';
import { render as renderTrajectory } from './trajectory.js';
import { loadSidebar, parentOf, renderSidebarSessions } from './sidebar.js';
import { shortAgentID } from './subagents.js';
import { loadList } from './list.js';
import { makeDropdown } from './dropdown.js';
import { groupModelOptions } from './model-options.js';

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
let transcriptRequest = 0;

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
    readVisibleReply(chat);
    hiddenChatPosition = null;
    refreshOutline();
  } else renderTrajectoryNow();
}

function trajTurns() {
  if (liveTurn && (liveTurn.parts.length || liveTurn.previewText)) {
    const { parts, previewText, ts } = liveTurn;
    return sessionTurns.concat([{ role: 'assistant', ts, live: true,
      parts: previewText ? [...parts, { type: 'text', content: previewText }] : parts }]);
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
  const form = cwd.form;
  const toggle = host.querySelector('.folder-toggle');
  const menu = host.querySelector('.folder-menu');
  const list = host.querySelector('#new-cwd-list');
  const title = menu.querySelector('.folder-menu-title');
  const nameOf = path => path.split('/').filter(Boolean).pop() || path;
  const check = '<svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 8.5l3.5 3.5L13 4.5"/></svg>';
  let folders = [], matches = [], active = -1;

  function close() {
    menu.hidden = true;
    cwd.setAttribute('aria-expanded', 'false');
    cwd.removeAttribute('aria-activedescendant');
    active = -1;
  }
  function choose(path) {
    cwd.value = path;
    close();
    prompt.focus();
    cwd.dispatchEvent(new Event('input', {bubbles: true}));
  }
  function highlight(index) {
    list.children[active]?.classList.remove('highlight');
    active = index;
    const option = list.children[index];
    if (!option) {
      cwd.removeAttribute('aria-activedescendant');
      return;
    }
    option.classList.add('highlight');
    cwd.setAttribute('aria-activedescendant', option.id);
    option.scrollIntoView({block: 'nearest'});
  }
  function open(filter = false) {
    const query = filter ? cwd.value.trim().toLowerCase() : '';
    matches = query ? folders.filter(path => path.toLowerCase().includes(query)) : folders;
    if (!matches.length) return close();
    title.textContent = query ? 'Matching workspaces' : 'Recent workspaces';
    list.replaceChildren(...matches.map((path, i) => {
      const option = document.createElement('div');
      const selected = path === cwd.value;
      option.id = 'cwd-option-' + i;
      option.title = path;
      option.setAttribute('role', 'option');
      option.setAttribute('aria-selected', String(selected));
      option.innerHTML = `${folderIcon}<strong>${esc(nameOf(path))}</strong>
        <span dir="ltr">${esc(path)}</span>${selected ? check : ''}`;
      option.onclick = () => choose(path);
      return option;
    }));
    menu.hidden = false;
    cwd.setAttribute('aria-expanded', 'true');
    list.scrollTop = 0;
    highlight(matches.indexOf(cwd.value));
  }
  cwd.addEventListener('focus', () => open());
  cwd.addEventListener('click', () => { if (menu.hidden) open(); });
  cwd.addEventListener('input', () => { if (document.activeElement === cwd) open(true); });
  cwd.addEventListener('blur', close);
  // Collapsing on mousedown moves the toolbar away before click fires.
  // Wait until the button has received its click to transfer focus.
  menu.addEventListener('mousedown', e => e.preventDefault());
  form.addEventListener('mousedown', e => {
    if (!menu.hidden && e.target.closest('button')) e.preventDefault();
  });
  form.addEventListener('click', e => {
    const button = e.target.closest('button');
    if (!menu.hidden && button && button !== toggle) button.focus({preventScroll: true});
  }, true);
  toggle.onclick = () => {
    if (!menu.hidden) close();
    else if (document.activeElement === cwd) open();
    else cwd.focus();
  };
  cwd.addEventListener('keydown', e => {
    if (imeKey(e)) return;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (menu.hidden) open();
      if (menu.hidden) return;
      const last = matches.length - 1;
      highlight(e.key === 'ArrowDown' ? Math.min(last, active + 1) : active < 0 ? last : Math.max(0, active - 1));
    } else if (e.key === 'Escape' && !menu.hidden) {
      e.preventDefault();
      close();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (active >= 0) choose(matches[active]);
      else if (cwd.value.trim().startsWith('/') || cwd.value.trim().startsWith('~')) prompt.focus();
      else if (!menu.hidden) choose(matches[0]);
    }
  });

  fetchSessions().then(sessions => {
    if (!host.isConnected) return;
    const eligible = (sessions || []).filter(s => s.cwd && !s.archived && !s.is_subagent && !s.is_automation);
    eligible.sort(byRecent);
    folders = [...new Set(eligible.map(s => s.cwd))];
    toggle.hidden = !folders.length;
    if (document.activeElement === cwd) open(!folders.includes(cwd.value));
    if (!folders.length || cwd.value) return;

    for (const path of folders.slice(0, 3)) {
      const button = document.createElement('button');
      button.type = 'button';
      button.title = path;
      button.innerHTML = `${folderIcon}<strong>${esc(nameOf(path))}</strong><span dir="auto">${esc(path)}</span>
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.5 12.5l9-9m-7 0h7v7"/></svg>`;
      button.addEventListener('click', () => choose(path));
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

// Only the two CLI backends accept free-form model identifiers. Other
// runtimes require an exact ID and capability set from their catalog.
const acceptsCustomModel = backend => backend === 'codex' || backend === 'claude';
const effortLabel = id => id === 'xhigh' ? 'Extra high' : id.charAt(0).toUpperCase() + id.slice(1);

// Present Orchestrator as a model with a nested planner selector but
// expose just the selected native model ID to the rest of the composer.
function makeModelDropdown(opts, plannerRow) {
  let planners = [];
  const planner = makeDropdown({
    label: 'Planner', boundary: opts.boundary, filterable: false,
    onChange: opts.onChange,
  });
  (plannerRow.querySelector('.model-mount') || plannerRow).append(planner.el);
  const model = makeDropdown({...opts, onChange() {
    update();
    opts.onChange(value());
  }});
  const active = () => planners.length > 0 && model.getValue() === planners[0].id;
  const value = () => active() ? planner.getValue() : model.getValue();
  function update() {
    plannerRow.hidden = !active();
    if (plannerRow.hidden) planner.close();
  }
  return {
    el: model.el,
    getValue: value,
    getDisplayLabel: () => active() ? 'Orchestrator · ' + planner.getDisplayLabel() : model.getDisplayLabel(),
    setOptions(options, backend) {
      const grouped = groupModelOptions(backend, options);
      planners = grouped.planners;
      planner.setOptions(planners);
      model.setOptions(grouped.rows);
    },
    setValue(id) {
      const isPlanner = planners.some(p => p.id === id);
      if (isPlanner) planner.setValue(id);
      model.setValue(isPlanner ? planners[0].id : id);
      update();
    },
  };
}

function setEffortOptions(dropdown, mount, entry, preferred, current = '') {
  const levels = entry?.thinking_levels || [];
  mount.hidden = !levels.length;
  const persistent = levels.includes('persistent');
  const label = mount.querySelector('.settings-label');
  if (label) label.textContent = persistent ? 'variant' : 'effort';
  mount.title = persistent ? 'Persistent keeps working until the task is verified and may use more quota.' : '';
  const options = levels.map(id => ({id, label: effortLabel(id)}));
  if (persistent || !levels.includes(current)) options.unshift({id: '', label: 'Auto'});
  dropdown.setOptions(options);
  dropdown.setValue([preferred, current].find(id => levels.includes(id)) || '');
}

function autoApproveButton(id, enabled) {
  return `<button id="${id}" class="auto-approve-toggle" type="button"
  aria-pressed="${enabled ? 'true' : 'false'}"
  aria-label="Auto-approve tool calls" title="Automatically allow tool calls in this session, including commands and file edits">
  <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linejoin="round" aria-hidden="true"><path d="M8 1.7 13 4v4c0 2.5-2.5 4.5-5 6.1C5.5 12.5 3 10.5 3 8V4zM5.8 7.8l1.4 1.4 3-3"/></svg>
  <span class="toggle-val">${enabled ? 'Auto' : 'Ask'}</span>
</button>`;
}

function setAutoApproveButton(button, enabled, review = false, agy = false) {
  button.setAttribute('aria-pressed', review ? 'mixed' : String(enabled));
  const label = review ? 'Review' : enabled ? (agy ? 'Allow all' : 'Auto') : 'Ask';
  button.querySelector('.toggle-val').textContent = label;
  button.title = agy ? 'Ask, let Antigravity review actions, or allow all tools. Native mode applies on the next prompt.' :
    'Automatically allow tool calls, including commands and file edits';
  button.setAttribute('aria-label', label + '. ' + button.title);
}

function nextPolicy(button, agy) {
  const current = button.getAttribute('aria-pressed');
  return {enabled: agy ? current === 'mixed' : current !== 'true', auto_review: agy && current === 'false'};
}

export function mountSessionComposer(host, { prefillCwd, focus = false } = {}) {
  host.innerHTML = `
    <div class="start-panel">
      <h1 id="agent-home-title">What should we work on?</h1>
      <form class="start-composer" aria-label="New session">
        <div class="start-folder">
          <label for="new-cwd">${folderIcon}<span>Workspace</span></label>
          <input id="new-cwd" type="text" role="combobox" autocomplete="off"
                 aria-expanded="false" aria-controls="new-cwd-list" aria-autocomplete="list"
                 spellcheck="false" autocapitalize="off" aria-label="Workspace"
                 placeholder="Search workspaces or enter a path" required>
          <button type="button" class="folder-toggle" tabindex="-1" aria-label="Toggle workspaces" hidden>
            <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m3.5 6 4.5 4.5L12.5 6"/></svg>
          </button>
        </div>
        <div class="folder-menu" hidden>
          <div class="folder-menu-title" id="cwd-list-title">Recent workspaces</div>
          <div id="new-cwd-list" role="listbox" aria-labelledby="cwd-list-title"></div>
        </div>
        <div class="attach-chips" hidden></div>
        <textarea id="prompt" rows="2" aria-label="Initial message"
                  placeholder="Describe a task, ask a question, or paste code…"></textarea>
        <div class="start-toolbar">
          <div class="start-pickers" inert>
            <div id="new-backend"></div>
            <div id="new-model"></div>
            <div id="new-planner" hidden></div>
            <div id="new-effort" hidden></div>
          </div>
          <div class="start-actions">
            ${autoApproveButton('new-auto-approve', true)}
            <button id="send" class="start-submit" type="submit" aria-label="Start session" title="Start session (Enter)" disabled>
              <svg width="20" height="20" viewBox="0 0 20 20" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10 16V4m-6 6 6-6 6 6"/></svg>
            </button>
          </div>
        </div>
        <p class="planner-note">Antigravity manages the executor and thinking levels.</p>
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
  const autoBtn = host.querySelector('#new-auto-approve');
  autoBtn.addEventListener('click', () => {
    const agy = backendDD.getValue() === 'agy';
    const next = nextPolicy(autoBtn, agy);
    setAutoApproveButton(autoBtn, next.enabled, next.auto_review, agy);
  });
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
    setEffortOptions(effortDD, effortMount, models.find(m => m.id === modelId), saved(effortKey()));
  }

  const modelDD = makeModelDropdown({
    label: 'Model',
    boundary: host,
    placeholder: 'Model',
    allowCustom: () => acceptsCustomModel(backendDD.getValue()),
    canRefresh: () => backendDD.getValue() === 'agy',
    refresh: async force => {
      const previous = catalog.models.agy;
      catalog = await refreshAgyModels(force);
      if (host.isConnected && backendDD.getValue() === 'agy' && previous !== catalog.models.agy) renderModels();
    },
    onChange: id => {
      remember(modelKey(), id);
      renderEffort();
    },
  }, host.querySelector('#new-planner'));
  host.querySelector('#new-model').append(modelDD.el);

  function renderModels() {
    const backend = backendDD.getValue();
    const models = catalog.models[backend] || [];
    const agy = backend === 'agy';
    setAutoApproveButton(autoBtn, autoBtn.getAttribute('aria-pressed') === 'true',
      agy && autoBtn.getAttribute('aria-pressed') === 'mixed', agy);
    const def = defaultModelId(backend, models, catalog.defaults);
    const options = [
      { id: backend === 'agy' && def ? def : 'default', label: models.find(m => m.id === def)?.display_name || def || 'Default' },
      ...models.filter(m => m.id !== 'default' && m.id !== def && !m.current_only)
        .map(m => ({ id: m.id, label: m.display_name || m.id })),
    ];
    const preferred = saved(modelKey());
    modelDD.setOptions(options, backend);
    modelDD.setValue(options.some(o => o.id === preferred) ? preferred : options[0].id);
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

  const files = new Set();
  const chips = host.querySelector('.attach-chips');
  onPasteImages(promptEl, file => {
    if (form.hasAttribute('aria-busy')) return;
    files.add(file);
    attachmentChip(chips, file, () => {
      files.delete(file);
      updateSubmit();
    });
    updateSubmit();
  });
  function updateSubmit() {
    sendBtn.disabled = !catalog || form.hasAttribute('aria-busy') || !cwdEl.value.trim() || (!promptEl.value.trim() && !files.size);
  }
  form.addEventListener('input', updateSubmit);
  loadModelCatalogs().then(data => {
    if (!host.isConnected) return;
    const {backends} = data;
    if (!backends.length) {
      errEl.textContent = data.unavailable
        ? 'Could not load agents. Refresh the page to retry.'
        : 'No agents are available to start a session. Check the service PATH and session directories.';
      errEl.hidden = false;
      return;
    }
    catalog = data;
    backendDD.setOptions(backends.map(name => ({
      id: name,
      label: backendName(name, name.charAt(0).toUpperCase() + name.slice(1)),
      shortLabel: name === 'dsh' ? 'DSH' : undefined,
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
    autoBtn.disabled = true;
    sendBtn.setAttribute('aria-label', 'Starting session…');
    const effort = effortDD.getValue();
    const backend = backendDD.getValue();
    const model = effort ? modelId + '#' + effort : modelDD.getValue();
    try {
      const session = JSON.stringify({
        cwd: cwdEl.value.trim(), initial_message: promptEl.value, backend, model,
        auto_review: autoBtn.getAttribute('aria-pressed') === 'mixed',
        auto_approve: autoBtn.getAttribute('aria-pressed') === 'true',
      });
      const request = {method:'POST', body:session};
      if (files.size) {
        request.body = new FormData();
        request.body.append('session', session);
        files.forEach(file => request.body.append('file', file));
      } else {
        request.headers = {'Content-Type':'application/json'};
      }
      const res = await fetch('/api/sessions', request);
      const body = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(body.error || ('HTTP ' + res.status));
      // Claude's transcript records the resolved model, but not the CLI
      // alias or --effort. Keep both for a cold resume in this browser.
      if (backend === 'claude' && model !== 'default') {
        remember('usher.sessionModel.' + body.id, model.split('#')[0]);
        if (effort) remember('usher.sessionEffort.' + body.id + '.' + model.split('#')[0], effort);
      }
      loadSidebar();
      if (host.isConnected) location.hash = '#/s/' + encodeURIComponent(body.id);
    } catch (ex) {
      errEl.textContent = String(ex.message || ex);
      errEl.hidden = false;
      form.removeAttribute('aria-busy');
      autoBtn.disabled = false;
      sendBtn.setAttribute('aria-label', 'Start session');
      updateSubmit();
    }
  });
  promptEl.addEventListener('keydown', e => {
    if (e.key === 'Enter' && !e.shiftKey && !imeKey(e)) {
      e.preventDefault();
      form.requestSubmit();
    }
  });
}

function composerMarkup(sess, readOnly) {
  if (readOnly) {
    return `<div class="read-only-note">This ${esc(backendName(sess.backend))} session is available as read-only history.</div>`;
  }
  return `
        <section id="send-queue" class="send-queue" aria-label="Queued messages" hidden></section>
        <div id="send-notice" class="send-notice" role="alert" hidden></div>
        <div class="composer">
          <div id="attach-chips" class="attach-chips" hidden></div>
          <textarea id="prompt" rows="1" aria-label="Message" placeholder="Message this session…"></textarea>
          <div class="composer-bar">
            <div class="composer-tools">
              <button id="upload-btn" class="upload-btn" type="button" title="Attach a file" aria-label="Attach a file">
                <svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" aria-hidden="true"><path d="M8 3v10M3 8h10"/></svg>
              </button>
              <input id="upload-input" type="file" hidden>
              ${autoApproveButton('auto-approve-toggle', sess.auto_approve)}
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
                  <div class="settings-row" id="settings-row-planner" hidden><span class="settings-label">planner</span><span class="model-mount"></span></div>
                  <div class="settings-row" id="settings-row-effort" hidden><span class="settings-label">effort</span><span id="effort-mount" class="model-mount"></span></div>
                  <p class="planner-note">Antigravity manages the executor and thinking levels.</p>
                </div>
              </div>
              <div class="session-usage-wrap">
                <button id="session-usage" class="session-usage" type="button" hidden
                  aria-expanded="false" aria-controls="session-usage-detail"></button>
                <div id="session-usage-detail" class="session-usage-detail" hidden></div>
              </div>
              <button id="send" class="send-circle" type="button" title="send"></button>
              <button id="stop-turn" class="send-circle stop" type="button" title="Stop this turn" hidden>
                <svg viewBox="0 0 16 16" width="15" height="15" fill="currentColor" aria-hidden="true"><rect x="3" y="3" width="10" height="10" rx="2"/></svg>
              </button>
            </div>
          </div>
        </div>`;
}

// ---------- Detail view ----------

// A route change alone doesn't mean the answer was seen. Only acknowledge
// the version rendered in a visible transcript when the reader reaches its end.
const sidebarDrawer = document.getElementById('sidebar');
function readVisibleReply(chat, stamp) {
  if (!chat?.dataset.sessionId || chat.dataset.sessionId !== currentDetailId) return;
  if (stamp) chat.dataset.unreadAt = stamp;
  if (!chat.dataset.unreadAt || document.hidden || sidebarDrawer?.classList.contains('open') ||
      !chat.getClientRects().length || !isNearBottom(chat)) return;
  markRead(chat.dataset.sessionId, chat.dataset.unreadAt);
}
function checkVisibleReply() {
  readVisibleReply(document.getElementById('chat-scroll'));
}
document.addEventListener('visibilitychange', checkVisibleReply);
window.addEventListener('online', checkVisibleReply);
if (sidebarDrawer) {
  // Closing the drawer may also navigate away from the covered conversation.
  new MutationObserver(() => requestAnimationFrame(checkVisibleReply))
    .observe(sidebarDrawer, { attributes: true, attributeFilter: ['class'] });
}

function setupTranscript(sess) {
  const chat = document.getElementById('chat-scroll');
  chat.dataset.sessionId = sess.id;
  chat.dataset.cwd = sess.cwd || '';
  chat.tabIndex = -1;
  hiddenChatPosition = null;
  refreshOutline = setupOutline(chat, async (scope, term) => {
    const {reviewSession} = await import('./review.js');
    if (!chat.isConnected || currentDetailId !== sess.id) return;
    reviewSession(sess.id, scope, term, {
      quote: appendQuote,
      reuse(text) {
        appendDraft('s:' + sess.id, text);
        document.getElementById('prompt')?.focus({preventScroll:true});
      },
    });
  });
  setupChatWidth(chat.parentElement);
  setupFilesPanel(sess.id, sess.cwd, appendQuote);
  setupViewToggle();
  applyViewMode();
}

export async function showDetail(id) {
  const epoch = ++detailEpoch;
  closeES();
  // Fresh view: reset sync state so a prior session's signature/stream flag
  // can't suppress this one's first render.
  setCurrentDetailId(id);
  // Keep the old draft associated with its input until the new DOM mounts.
  const oldDock = root.querySelector('.session-dock');
  if (oldDock) oldDock.inert = true;
  lastTranscriptSig = '';
  renderedTurns = [];
  if (liveTurn?.previewRAF) cancelAnimationFrame(liveTurn.previewRAF);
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
    const res = await fetch('/api/sessions/' + encodeURIComponent(id), {cache:'no-store'});
    if (epoch !== detailEpoch || currentDetailId !== id) return;
    if (!res.ok) {
      root.innerHTML = '<div class="err">session not found</div>';
      return;
    }
    sess = await res.json();
  } catch (e) {
    if (epoch !== detailEpoch || currentDetailId !== id) return;
    root.innerHTML = '<div class="err">' + esc(String(e)) + '</div>';
    return;
  }
  if (epoch !== detailEpoch || currentDetailId !== id) return;

  setCurrentDraftKey('s:' + id);
  // Show title / cwd / short id in the page header subtitle so it stays
  // visible while transcript / response sections scroll. Mirrors how main
  // chat surfaces its focus block — the page header is the only sticky
  // band, no fragile second-tier sticky element.
  renderSessionSubtitle(sess);

  // Some agents can run in transcript-only mode.
  const readOnly = !!sess.read_only;

  if (sess.is_subagent) {
    renderSidebarSessions(getLastSessions());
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
            <span class="session-activity-running" role="status">Waiting for agent</span>
            <span class="session-activity-review" role="status">Approval required</span>
          </div>`}
          <button id="steer" type="button" class="insert-turn" title="Insert into the running turn with its current model (Ctrl/⌘ + Enter)" hidden>Insert now</button>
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
            <span class="term-head-title">Terminal</span>
            <span class="term-status" role="status"></span>
            <button id="term-keyboard" type="button" aria-label="On-screen keyboard" aria-pressed="false"
                    title="Show or hide the command box and shortcut keys">
              <svg viewBox="0 0 20 16" width="18" height="15" fill="none" stroke="currentColor" stroke-width="1.4" aria-hidden="true">
                <rect x="1" y="2" width="18" height="12" rx="2"/>
                <path stroke-dasharray="1.5 1.5" d="M3.3 5.5h14M3.3 8h14"/><path d="M6 11h8"/>
              </svg>
            </button>
            <button id="term-expand" type="button" aria-expanded="false" title="expand / shrink terminal">
              <svg viewBox="0 0 10 6" width="10" height="6" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="M1 5l4-4 4 4"/></svg>
            </button>
            <button id="term-hide" type="button" title="hide terminal — the shell keeps running in the background">×</button>
          </div>
          <div class="term-screen">
            <pre class="term-grid term-history"></pre>
            <div class="term-viewport">
              <pre id="term-grid" class="term-grid muted">Connecting…</pre>
              <div class="term-cursor">
                <textarea id="term-direct" rows="1" aria-label="Type directly in terminal" spellcheck="false"
                          autocomplete="off" autocorrect="off" autocapitalize="off"></textarea>
              </div>
            </div>
          </div>
          <div class="term-input-row">
            <span class="term-prompt" aria-hidden="true">$</span>
            <textarea id="term-input" rows="1" placeholder="Command…" aria-label="Terminal command" autocomplete="off" autocorrect="off" autocapitalize="off" spellcheck="false"></textarea>
            <button id="term-send" type="button">Run</button>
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

  let followSessionModel = null;
  let sendModel = () => '';
  if (!readOnly) {
    const summaryEl = document.getElementById('model-summary');
    const effortRow = document.getElementById('settings-row-effort');
    const backend = sess.backend;
    const persist = acceptsCustomModel(backend);
    // For sessions that persist their own configuration, only override it
    // until a runtime event confirms this pick. Older queued turns may still
    // report the previous model in the meantime.
    let pending = false;
    let choices = [];
    let [restingId, variant] = (sess.runtime?.model || '').split('#');
    let restingEffort = variant || sess.runtime?.effort || '';
    const saved = key => {
      if (!persist) return '';
      try { return localStorage.getItem(key) || ''; } catch { return ''; }
    };
    const save = (key, value) => {
      if (!persist) return;
      try { localStorage.setItem(key, value); } catch { /* Private mode */ }
    };
    const modelKey = 'usher.sessionModel.' + id;
    const effortKey = base => 'usher.sessionEffort.' + id + '.' + base;
    const modelDD = makeModelDropdown({
      label: 'Model',
      placeholder: 'Model',
      allowCustom: acceptsCustomModel(backend),
      refresh: backend === 'agy' ? async force => {
        const data = await refreshAgyModels(force);
        if (!summaryEl.isConnected || choices === data.models.agy) return;
        choices = data.models.agy;
        restingId ||= data.defaults.agy;
        renderModels();
      } : null,
      onChange: value => {
        pending = true;
        save(modelKey, value);
        renderEffort();
        updateSummary();
      },
    }, document.getElementById('settings-row-planner'));
    const effortDD = makeDropdown({
      label: 'Thinking level',
      placeholder: 'Auto',
      filterable: false,
      onChange: value => {
        pending = true;
        save(effortKey(baseId()), value);
        updateSummary();
      },
    });
    modelDD.el.classList.add('model-dd');
    effortDD.el.classList.add('model-dd', 'effort-dd');
    document.getElementById('model-mount').appendChild(modelDD.el);
    document.getElementById('effort-mount').appendChild(effortDD.el);

    const baseId = () => modelDD.getValue() || restingId;
    const effort = () => effortRow.hidden ? '' : effortDD.getValue();
    function updateSummary() {
      const label = modelDD.getDisplayLabel();
      const shortName = backend === 'dsh' ? label.replace(/^DeepSeek-/i, '') : label;
      summaryEl.textContent = [shortName || 'Model', effort()].filter(Boolean).join(' · ');
      summaryEl.title = [label, effort(), 'Model and effort settings'].filter(Boolean).join(' · ');
      summaryEl.hidden = !choices.length && backend !== 'agy' && !acceptsCustomModel(backend);
    }
    function renderEffort(preferred = '') {
      const base = baseId();
      const entry = choices.find(m => m.id === base);
      const current = base === restingId ? restingEffort : '';
      setEffortOptions(effortDD, effortRow, entry, preferred || saved(effortKey(base)), current || entry?.default_effort);
    }
    function renderModels() {
      const label = choices.find(m => m.id === restingId)?.display_name || restingId || 'Default';
      const options = [
        {id: '', label},
        ...choices.filter(m => m.id !== 'default' && m.id !== restingId && !m.current_only)
          .map(m => ({id: m.id, label: m.display_name || m.id})),
      ];
      const keepSelection = backend === 'agy' && pending;
      const override = keepSelection ? modelDD.getValue() : saved(modelKey);
      const pendingEffort = keepSelection ? effort() : '';
      if (override && override !== restingId && !options.some(o => o.id === override)) {
        options.push({id: override, label: choices.find(m => m.id === override)?.display_name || override});
      }
      modelDD.setOptions(options, backend);
      modelDD.setValue(override === restingId ? '' : override);
      renderEffort(pendingEffort);
      updateSummary();
    }
    followSessionModel = (model, level) => {
      if (!model && !level) return;
      const [base, variant] = (model || restingId).split('#');
      level = variant || level || '';
      if (pending && (base !== baseId() || (effort() && effort() !== level))) return;
      pending = false;
      if (restingId === base && ((!level && backend !== 'opencode2') || restingEffort === level) && !modelDD.getValue()) return;
      restingEffort = level || (backend !== 'opencode2' && base === restingId ? restingEffort : '');
      restingId = base;
      renderModels();
    };
    loadModelCatalogs().then(data => {
      if (!summaryEl.isConnected) return;
      choices = data.models[backend] || [];
      restingId ||= defaultModelId(backend, choices, data.defaults);
      renderModels();
    });
    sendModel = () => {
      if (!persist && !pending) return '';
      const base = baseId();
      // Re-selecting the current planner while a different one is queued
      // must send its ID explicitly, even though its dropdown ID is empty.
      if ((backend === 'agy' || backend === 'opencode2') && pending && base && !effort()) return base;
      return effort() && base ? base + '#' + effort() : modelDD.getValue() || '';
    };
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
    readVisibleReply(chatEl);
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
    const agy = sess.backend === 'agy';
    setAutoApproveButton(autoBtn, sess.auto_approve, sess.auto_review, agy);
    autoBtn.addEventListener('click', async () => {
      const next = nextPolicy(autoBtn, agy);
      autoBtn.disabled = true;
      try {
        const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/auto-approve', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(next),
        });
        if (!res.ok) throw new Error('HTTP ' + res.status);
        const result = await res.json();
        setAutoApproveButton(autoBtn, result.enabled, result.auto_review, agy);
        loadSidebar(); // refresh sidebar marker immediately
      } catch (e) {
        appendChatMessage({ role: 'error', content: 'auto-approve toggle failed: ' + String(e), ts: new Date().toISOString() });
      } finally {
        autoBtn.disabled = false;
      }
    });
  }

  setupTerminal(id, sess, chatEl);

  if (promptEl) setupAttachments(promptEl, id);
  // Make pending messages visible immediately, even on a slow transcript.
  const queue = setupSendQueue(id, chatEl, sendModel, sess.send_state);
  if (promptEl && sendBtn) {
    promptEl.addEventListener('keydown', (e) => {
      if (e.key === 'ArrowUp' && !imeKey(e)) {
        if (promptEl.selectionStart === 0 || promptEl.value.length === 0) {
          e.preventDefault();
          historyNavigate('s:' + id, promptEl, -1);
          queue.render();
        }
        return;
      }
      if (e.key === 'ArrowDown' && !imeKey(e)) {
        if (promptEl.selectionStart === promptEl.value.length) {
          e.preventDefault();
          historyNavigate('s:' + id, promptEl, 1);
          queue.render();
        }
        return;
      }
    });
    focusOnDesktop(promptEl);
  }
  await loadTranscript(id);
  if (epoch !== detailEpoch || id !== currentDetailId || !chatEl.isConnected) return;
  openEventStream(id, chatEl, queue, followSessionModel);
}

window.addEventListener('subagent-updated', ({ detail: id }) => {
  if (id === currentDetailId && document.getElementById('chat-scroll')?.dataset.sessionId === id) {
    loadTranscript(id);
  }
});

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
// subprocess.started sets the running status; each 'part' event (one
// server-grouped TurnPart — assistant text or a rendered tool result, the
// same shapes /transcript serves) appends into it as it happens; 'turn.user'
// adopts our optimistic echo as the canonical user turn; subprocess.exit
// promotes the live bubble in place (full fetch only when the turn is
// dirty — see finalizeTurn). Turn errors surface via the 'error' event.
function openEventStream(id, chatEl, queue, followSessionModel) {
  const es = new EventSource('/api/sessions/' + encodeURIComponent(id) + '/events');
  setCurrentES(es);

  // A promoted prompt may not be on disk yet. The broker does not replay
  // turn.user, so restore its echo until the next transcript refresh.
  function recoverPrompt(state) {
    const text = state?.active_prompt;
    if (!text || sessionTurns.findLast(t => t.role === 'user')?.content === text) return;
    const echoes = chatEl.querySelectorAll(':scope > .chat-message.user.optimistic .content');
    if ([...echoes].some(n => n.dataset.raw === text)) return;
    chatEl.querySelector(':scope > .chat-loading')?.remove();
    const node = appendChatMessage({role:'user', content:text});
    node.classList.add('optimistic');
    if (liveTurn?.node.parentElement === chatEl) chatEl.insertBefore(node, liveTurn.node);
    liveTurnDirty = true;
  }
  recoverPrompt(queue.current());
  let opened = false, reconnecting = false;
  // On reconnect (not the first connect) re-fetch to fill any gap. Mid-turn
  // the live stream owns the bubble, so just mark the turn dirty — events
  // during the outage are gone (the broker has no replay) and the turn-end
  // full fetch will reconcile.
  es.onopen = () => {
    clearTimeout(fallback);
    fallback = null;
    reconnecting = opened;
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
    queue.render(false);
    setLoadEarlierDisabled(false);
  };
  const onRunning = () => {
    detailStreaming = true;
    queue.render(true);
    setLoadEarlierDisabled(true);
  };
  // Status belongs in the dock. Wait for actual content to create an
  // assistant row, especially when a partial answer is already on screen.
  const beginTurn = () => {
    if (detailStreaming) return;
    // An older request must not overwrite the next turn after it finishes.
    transcriptRequest++;
    // These agents persist additional parts or timing in their native log.
    // Also reconcile promoted prompts with no local echo.
    if (['agy', 'dsh', 'kimi', 'kiro', 'kiro-legacy'].includes(chatEl.dataset.backend) ||
        chatEl.querySelector(':scope > .chat-message.assistant.optimistic') ||
        !chatEl.querySelector(':scope > .chat-message.user.optimistic')) liveTurnDirty = true;
    onRunning();
  };

  function reconcileIdle(refresh = true) {
    if (liveTurn?.preview) finishPreview(liveTurn, true);
    liveTurn = null;
    liveTurnDirty = false;
    lastTranscriptSig = '';
    onIdle();
    if (refresh) refreshSubtitle(id);
    return loadTranscript(id, 2);
  }

  const handlers = {
    // On reconnect the snapshot contains the active turn's public text.
    // The transcript may already contain some of it, split differently.
    'turn.active': d => {
      const previous = queue.current();
      if (!queue.update(d, reconnecting)) return;
      if (liveTurn && previous?.active && previous.active !== d.active) {
        if (liveTurn.preview) finishPreview(liveTurn, true);
        liveTurn = null;
      }
      recoverPrompt(d);
      beginTurn();
      liveTurnDirty = true;
      // Continue the current response under its existing heading.
      if (!liveTurn && previous?.active === d.active &&
          sessionTurns.at(-1)?.role === 'assistant' && sessionTurns.at(-1).parts?.length &&
          !chatEl.querySelector(':scope > .optimistic')) {
        const partial = sessionTurns.pop();
        const {node} = renderedTurns.pop();
        transcriptTotal--;
        node.querySelectorAll(':scope > .turn-footer, :scope > .related-files').forEach(n => n.remove());
        ensureLiveTurn(node, partial);
      }
      const shown = liveTurn?.parts.filter(p => p.type === 'text').map(p => p.content).join('') || '';
      const missing = missingAnswer(shown, d.answer_parts, d.preview);
      if (missing && (d.preview || d.answer_parts?.length)) {
        if (liveTurn?.preview) finishPreview(liveTurn, false);
        if (missing.text) appendLivePart({part: {type: 'text', content: missing.text}});
        if (missing.preview) appendLiveDelta({delta: missing.preview});
      }
      if (d.activity) queue.activity(d.activity);
    },
    // Counterpart to turn.active: the server says no turn is running. If we still
    // think one is — our subprocess.exit was dropped on a broken connection and
    // the turn ended before we reconnected — finalize now, else send stays
    // disabled and the preview streams on forever. No-op on a normal idle connect
    // (detailStreaming already false).
    'turn.idle': d => {
      const previous = queue.current();
      if (!queue.update(d, reconnecting)) return;
      if (detailStreaming || previous?.active || (previous && d.revision > previous.revision)) reconcileIdle();
    },
    'send.state': d => {
      const previous = queue.current();
      if (!queue.update(d)) return;
      if (d.active && d.active !== previous?.active) recoverPrompt(d);
      if (!d.active && detailStreaming) reconcileIdle();
    },
    'subprocess.started': () => beginTurn(),
    // A part can be the first event after connecting mid-turn.
    'part': (d) => {
      beginTurn();
      appendLivePart(d);
      if (d?.part?.type === 'tool') {
        const tools = liveTurn?.node.querySelectorAll('.tool-details.running');
        const active = tools?.[0]?.querySelector('.tool-label')?.textContent.trim();
        queue.setPhase(tools?.length > 1 ? `Running ${tools.length} tools` :
          active ? 'Running · ' + active : 'Waiting for agent');
      } else if (!liveTurn?.preview) {
        queue.setPhase('Waiting for agent');
      }
    },
    'part.delta': (d) => {
      beginTurn();
      if (d?.delta) queue.setPhase('Responding');
      appendLiveDelta(d);
    },
    'turn.activity': d => {
      if (d.active === queue.current()?.active) queue.activity(d.activity);
    },
    'turn.status': (d) => {
      beginTurn();
      if (d?.status === 'warning' && d.message) {
        queue.setPhase('Warning · ' + d.message);
        return;
      }
      const label = { thinking: 'Thinking', retrying: 'Retrying', compacting: 'Compacting context' }[d?.status];
      queue.setPhase(label || 'Waiting for agent');
    },
    // The canonical user prompt hit the jsonl. Adopt our optimistic echo
    // (stamp the persisted ts, commit it). No echo means the prompt came
    // from another frontend: render it immediately, ahead of the live
    // assistant bubble that subprocess.started may already have created.
    // Keep the turn dirty as well: for mid-turn steering the prompt closed
    // assistant output this client may not have witnessed, so the turn-end
    // fetch still reconciles the complete canonical order.
    'turn.user': (d) => {
      if (d?.steered) {
        if (liveTurn?.preview) finishPreview(liveTurn, true);
        liveTurn = null;
        liveTurnDirty = true;
      }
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
      // A steering answer belongs after the question. Leave the earlier
      // bubble in place until transcript reconciliation and start a fresh
      // bubble for the agent's continuation.
      if (liveTurn?.parts.some(p => p.questions?.length &&
          d.content.startsWith('Question: ' + p.questions[0].title + '\nAnswer: '))) {
        if (liveTurn.preview) finishPreview(liveTurn, true);
        updateTurnActivity(liveTurn.node, liveTurn.parts, el);
        liveTurn = null;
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
        if (detailStreaming) reconcileIdle();
        else onIdle();
        return;
      }
      // Promote the live bubble in place (its parts are already the
      // canonical server-rendered content), or — when this client missed
      // part of the turn — reconcile via a full fetch. See finalizeTurn.
      if (!liveTurn && (detailStreaming || d?.assistant_ts)) liveTurnDirty = true;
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
        updateTurnActivity(liveTurn.node, liveTurn.parts, chatEl);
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
      if (ev.data == null || !chatEl.isConnected) return;
      let data;
      try { data = JSON.parse(ev.data); } catch { data = { raw: ev.data }; }
      try { fn(data); } catch (e) { console.error('handler error', name, e); }
    });
  });

  // Some proxies allow ordinary HTTP but drop the event stream. Follow
  // promotions with the session snapshot only while SSE is unavailable.
  const disconnected = () => currentES === es && id === currentDetailId &&
    chatEl.isConnected && es.readyState !== EventSource.OPEN;
  let fallback = setTimeout(syncQueue, 3000);
  es.onerror = ev => {
    if (ev.data == null && !fallback && disconnected()) fallback = setTimeout(syncQueue, 3000);
  };
  async function syncQueue() {
    if (!disconnected()) return;
    try {
      const res = await fetch('/api/sessions/' + encodeURIComponent(id), {cache:'no-store'});
      if (!res.ok) return;
      const {send_state: state} = await res.json();
      const previous = queue.current();
      if (!disconnected() || !queue.update(state)) return;
      // Polling an unchanged running turn must not clear text that has
      // streamed to the browser but has not reached the log yet.
      if (previous?.active !== state.active || (detailStreaming && !liveTurn?.previewText)) await reconcileIdle(false);
      if (disconnected()) recoverPrompt(queue.current());
    } catch { /* retry after a network outage */ }
    finally {
      if (disconnected()) {
        clearTimeout(fallback);
        fallback = setTimeout(syncQueue, 3000);
      }
    }
  }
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
          <div id="attach-chips" class="attach-chips" hidden></div>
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
    const text = promptText('c:' + id, promptEl.value);
    if (!text.trim() || sendBtn.disabled || promptEl.dataset.uploading) return;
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
        appendDraft('c:' + id, text);
        appendChatMessage({ role: 'error', content: err.error || 'send failed', ts: new Date().toISOString() });
      }
      // 202 accepted: everything else arrives over SSE.
    } catch (e) {
      clearPlaceholder();
      if (userNode) userNode.remove();
      appendDraft('c:' + id, text);
      appendChatMessage({ role: 'error', content: String(e), ts: new Date().toISOString() });
    } finally {
      sendBtn.disabled = false;
      promptEl.focus();
    }
  };

  sendBtn.addEventListener('click', submit);
  promptEl.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !imeKey(e)) {
      e.preventDefault();
      submit();
      return;
    }
    if (e.key === 'ArrowUp' && !imeKey(e)) {
      if (promptEl.selectionStart === 0 || promptEl.value.length === 0) {
        e.preventDefault();
        historyNavigate('c:' + id, promptEl, -1);
      }
      return;
    }
    if (e.key === 'ArrowDown' && !imeKey(e)) {
      if (promptEl.selectionStart === promptEl.value.length) {
        e.preventDefault();
        historyNavigate('c:' + id, promptEl, 1);
      }
      return;
    }
  });
  setupAttachments(promptEl, id, true);
  focusOnDesktop(promptEl);
}

function renderSessionSubtitle(sess) {
  // The title is the session-actions menu trigger ("title as menu"): the
  // popover + handlers are the sidebar kebab's, reading everything off the
  // button's datasets. Both showDetail and refreshSubtitle come through
  // here, so the datasets track every action applied to the on-screen
  // session. The chevron sits OUTSIDE the truncating title span so a long
  // title can't ellipsize it away.
  const parent = parentOf(sess.id);
  const back = parent ? `<a class="subagent-parent" href="#/s/${encodeURIComponent(parent.id)}" title="${esc(parent.title || parent.id)}">‹ Parent</a>` : '';
  if (sess.is_subagent) {
    subtitle.innerHTML =
      backendMark(sess.backend) +
      `<span class="subtitle-left">` +
        back + `<strong class="session-title">${esc(displaySessionTitle(sess.title) || sess.agent_name || 'Subagent')}</strong>` +
        `<span class="session-id">${esc(shortAgentID(sess.id))}</span>` +
        `<span class="session-cwd">${esc(sess.cwd || '')}</span>` +
      `</span>`;
    return;
  }
  subtitle.innerHTML =
    backendMark(sess.backend) +
    `<span class="subtitle-left">` +
      back + `<button type="button" class="subtitle-menu"` +
        ` data-id="${esc(sess.id)}" data-archived="${sess.archived ? '1' : '0'}"` +
        ` data-pinned="${sess.pinned ? '1' : '0'}" data-status="${esc(sess.status || '')}"` +
        ` data-cwd="${esc(sess.cwd || '')}" aria-label="session actions" aria-haspopup="menu">` +
        `<strong class="session-title">${esc(displaySessionTitle(sess.title) || '(untitled)')}</strong>` +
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

// Continue a partial transcript or create a row on the first visible part.
function ensureLiveTurn(node, partial) {
  if (liveTurn) return liveTurn;
  node ||= appendChatMessage({ role: 'assistant', parts: [], _live: true });
  if (!node) return null;
  node.classList.add('optimistic');
  const partNodes = partial ? [...node.children].slice(1) : [];
  liveTurn = { node, parts: partial?.parts || [], partNodes, toolIDs: new Map(),
    ts: partial?.ts || '', preview: null, previewText: '', previewRAF: 0 };
  return liveTurn;
}

function paintPreview(lt) {
  lt.preview.dataset.raw = lt.previewText;
  lt.preview.innerHTML = renderMarkdown(lt.previewText);
}

// Only answer deltas enter this block. A completed reasoning item can arrive
// from the transcript while the next answer is already streaming.
function appendLiveDelta(d) {
  if (!d?.delta) return;
  const lt = ensureLiveTurn();
  if (!lt) return;
  if (!lt.preview) {
    lt.preview = document.createElement('div');
    lt.preview.className = 'content stream-preview';
    lt.node.appendChild(lt.preview);
  }
  lt.previewText += d.delta;
  if (lt.previewRAF) return;
  lt.previewRAF = requestAnimationFrame(() => {
    lt.previewRAF = 0;
    const chat = document.getElementById('chat-scroll');
    const stick = chat && isNearBottom(chat);
    paintPreview(lt);
    scheduleTrajRender();
    if (stick) chat.scrollTop = chat.scrollHeight;
  });
}

// Keep a preview that never got a matching part, then reconcile at turn end.
function finishPreview(lt, keep) {
  if (lt.previewRAF) cancelAnimationFrame(lt.previewRAF);
  if (keep) {
    if (lt.previewRAF) paintPreview(lt);
    lt.preview.classList.remove('stream-preview');
    lt.parts.push({ type: 'text', content: lt.previewText });
    lt.partNodes.push(lt.preview);
    liveTurnDirty = true;
  } else {
    lt.preview.remove();
  }
  lt.preview = null;
  lt.previewText = '';
  lt.previewRAF = 0;
}

function appendLivePart(d) {
  const p = d?.part;
  if (!p) return;
  const lt = ensureLiveTurn();
  if (!lt) return;
  const chat = document.getElementById('chat-scroll');
  const stick = chat && isNearBottom(chat);
  if (!lt.ts && d.ts) lt.ts = d.ts;
  if (d.model) lt.node.querySelector('.role').title = d.model;

  // Parallel invocations may share the same command and finish out of order.
  // Fall back to the label only for streams without a call identifier.
  let index = -1;
  if (p.type === 'tool') {
    if (d.tool_id) index = lt.toolIDs.get(d.tool_id) ?? -1;
    else if (p.content || p.failed) {
      index = lt.parts.findIndex(prev => prev.type === 'tool' && !prev.content && !prev.failed &&
        prev.toolName === p.toolName && prev.toolTarget === p.toolTarget);
    }
  }
  let tail = '';
  if (lt.preview && p.type === 'text') {
    // JSONL can trail the protocol by more than one text block.
    if (p.content && lt.previewText.startsWith(p.content)) tail = lt.previewText.slice(p.content.length);
    finishPreview(lt, false);
  } else if (lt.preview && p.type === 'tool' && index < 0) {
    finishPreview(lt, true);
  }
  const tmpl = document.createElement('template');
  tmpl.innerHTML = p.type === 'tool'
    ? renderToolPart(p, true)
    : p.type === 'thinking'
      ? renderThinkingPart(p)
      : renderTextPart(p);
  const partNode = tmpl.content.firstElementChild;
  if (index >= 0) {
    const old = lt.partNodes[index];
    if (old.open && partNode.matches('details')) partNode.open = true;
    old.replaceWith(partNode);
    lt.partNodes[index] = partNode;
    lt.parts[index] = p;
  } else {
    if (p.type === 'tool' && d.tool_id) lt.toolIDs.set(d.tool_id, lt.parts.length);
    lt.node.insertBefore(partNode, lt.preview);
    lt.partNodes.push(partNode);
    lt.parts.push(p);
  }
  if (tail) appendLiveDelta({ delta: tail });
  if (p.type === 'tool' || p.type === 'thinking') updateTurnActivity(lt.node, lt.parts, chat, true);
  scheduleTrajRender();
  if (stick) chat.scrollTop = chat.scrollHeight;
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
  if (liveTurn?.preview) finishPreview(liveTurn, true);
  if (liveTurnDirty) {
    if (liveTurn) updateTurnActivity(liveTurn.node, liveTurn.parts, liveTurn.node.parentElement);
    liveTurnDirty = false;
    lastTranscriptSig = '';
    liveTurn = null; // loadTranscript removes the optimistic node
    loadTranscript(id, 2);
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
  readVisibleReply(chat, d?.unread_at);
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
  const epoch = detailEpoch;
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
    if (id !== currentDetailId || epoch !== detailEpoch) return;
    // A slow SSE subscriber may miss a part even when it receives the
    // exit event. The tail already fetched for usage also carries the
    // canonical answer. Repair missing text even for models without usage.
    const last = tail.at(-1);
    const shown = sessionTurns.at(-1);
    const total = Number(res.headers.get('X-Transcript-Total'));
    if (!detailStreaming && baseLen === sessionTurns.length && (!total || total >= transcriptTotal) &&
        last?.role === 'assistant' && shown?.role === 'assistant' &&
        last.parts?.some(p => p.type === 'text' && p.content) &&
        turnFingerprint(last) !== turnFingerprint(shown) &&
        !document.querySelector('#chat-scroll > .optimistic')) {
      lastTranscriptSig = '';
      return loadTranscript(id, 2);
    }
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

async function loadTranscript(id, retries = 0) {
  const epoch = detailEpoch;
  const limit = transcriptLimit;
  const request = ++transcriptRequest;
  const current = () => id === currentDetailId && epoch === detailEpoch &&
    limit === transcriptLimit && request === transcriptRequest;
  const retry = () => {
    if (retries > 0 && current()) setTimeout(() => {
      if (current()) loadTranscript(id, retries - 1);
    }, 600);
  };
  try {
    const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/transcript?limit=' + transcriptLimit);
    if (!res.ok) return retry();
    const turns = (await res.json()) || [];
    // A late re-fetch must not render into a view the user already left.
    if (!current()) return;
    if (detailStreaming) {
      // A queued turn may already own the live bubble. Reconcile both turns
      // together at its end instead of losing this interrupted refresh.
      liveTurnDirty = true;
      return;
    }
    // Native storage can trail the exit event. Keep the visible answer
    // while the log still ends at the prompt or a prefix of the reply.
    const pending = [...document.querySelectorAll('#chat-scroll > .assistant.optimistic')].at(-1);
    if (pending) {
      const visible = [...pending.querySelectorAll(':scope > .content')]
        .map(n => n.dataset.raw || n.textContent).join('').trim();
      const tail = turns.findLast(t => t.role === 'user' || t.role === 'assistant');
      const recorded = tail?.parts?.filter(p => p.type === 'text').map(p => p.content).join('').trim() || '';
      if (!turns.length || (visible && visible !== recorded && visible.startsWith(recorded))) return retry();
    }
    const total = parseInt(res.headers.get('X-Transcript-Total') || '', 10);
    transcriptTotal = Number.isFinite(total) ? total : turns.length;
    // Transcripts are append-only, so a change shows up as a longer list or a
    // mutated last turn. Skip the rebuild when nothing changed (no flicker /
    // scroll yank when there's nothing new).
    const last = turns[turns.length - 1];
    const sig = turns.length + ':' + (last ? JSON.stringify(last) : '');
    const unreadAt = res.headers.get('X-Transcript-Unread');
    if (sig === lastTranscriptSig && !liveTurnDirty) {
      updateLoadEarlier(id);
      readVisibleReply(document.getElementById('chat-scroll'), unreadAt);
      return;
    }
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
    readVisibleReply(el, unreadAt);
    scheduleTrajRender();
  } catch { retry(); }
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
      p.toolEdits, p.toolDetail, p.toolCommand, p.toolFenced, p.duration_ms, p.question_id, p.questions,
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
  quoteButton.onclick = () => appendQuote(quote.text, quote.onQuote);
}
function appendQuote(text, onQuote) {
  const prompt = document.querySelector('.session-dock #prompt');
  if (!prompt || prompt.disabled || prompt.readOnly) return;
  const quoted = text.replace(/\r\n?/g, '\n').replace(/^/gm, '> ');
  const start = prompt.value.length;
  const gap = !start || prompt.value.endsWith('\n\n') ? '' : prompt.value.endsWith('\n') ? '\n' : '\n\n';
  prompt.setRangeText(gap + quoted + '\n\n', start, start, 'end');
  prompt.dispatchEvent(new Event('input', {bubbles: true}));
  onQuote?.();
  window.getSelection()?.removeAllRanges();
  dismissQuote();
  prompt.focus({preventScroll: true});
  prompt.scrollTop = prompt.scrollHeight;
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

function onPasteImages(input, attach) {
  input.addEventListener('paste', event => {
    const data = event.clipboardData;
    if (!data) return;
    // Read all files synchronously while the browser exposes the clipboard.
    const files = [...(data.files || [])].filter(f => f.type.startsWith('image/'));
    if (!files.length) {
      for (const item of data.items || []) {
        if (!item.type.startsWith('image/')) continue;
        const file = item.getAsFile();
        if (file) files.push(file);
      }
    }
    if (!files.length) return;
    event.preventDefault();
    files.forEach(attach);
  });
}

function attachmentChip(chips, file, remove, preview) {
  const chip = document.createElement('span');
  chip.className = 'attach-chip';
  chip.innerHTML = '<span class="attach-name"></span><button type="button" aria-label="Remove attachment">×</button>';
  chip.firstChild.textContent = file.name;
  if (preview || file.type?.startsWith('image/')) {
    const img = new Image(36,36);
    img.alt = '';
    if (!preview) img.onload = () => URL.revokeObjectURL(img.src);
    img.onerror = () => {
      if (!preview) URL.revokeObjectURL(img.src);
      img.remove();
    };
    img.src = preview || URL.createObjectURL(file);
    chip.prepend(img);
  }
  chip.querySelector('button').onclick = () => {
    chip.remove();
    chips.hidden = !chips.children.length;
    remove();
  };
  chips.append(chip);
  chips.hidden = false;
  return chip;
}

function setupAttachments(input, id, mainChat = false) {
  const chips = document.getElementById('attach-chips');
  const picker = document.getElementById('upload-input');
  const base = (mainChat ? '/api/mainchats/' : '/api/sessions/') + encodeURIComponent(id);
  const key = (mainChat ? 'c:' : 's:') + id;

  function renderFiles() {
    const files = draftFiles(key);
    if (files.some(f => !f.path)) input.dataset.uploading = 'true';
    else delete input.dataset.uploading;
    chips.replaceChildren();
    chips.hidden = !files.length;
    for (const item of files) {
      const file = item.file || {name:item.path.split('/').pop()};
      const preview = !item.file ? uploadPreview(base, item.path) : '';
      const chip = attachmentChip(chips, file, () => {
        item.controller?.abort();
        setDraftFiles(key, draftFiles(key).filter(other => other !== item));
      }, preview);
      if (!item.path) chip.setAttribute('aria-busy','true');
    }
  }
  input.addEventListener('attachmentschange', renderFiles);
  renderFiles();

  async function attach(file) {
    const controller = new AbortController();
    const item = {file, controller};
    setDraftFiles(key, [...draftFiles(key), item]);
    try {
      const form = new FormData();
      form.append('file', file);
      const res = await fetch(base + '/upload', {method:'POST', body:form, signal:controller.signal});
      const data = await res.json().catch(() => ({}));
      if (!res.ok || !data.path) throw new Error(data.error || 'HTTP ' + res.status);
      if (controller.signal.aborted) return;
      setDraftFiles(key, draftFiles(key).map(f => f === item ? {file, path:data.path} : f));
    } catch (err) {
      if (controller.signal.aborted) return;
      setDraftFiles(key, draftFiles(key).filter(other => other !== item));
      if (input.isConnected) {
        appendChatMessage({role:'error',content:'Upload failed: ' + err.message,ts:new Date().toISOString()});
      }
    }
  }

  onPasteImages(input, attach);
  if (picker) {
    document.getElementById('upload-btn').onclick = () => picker.click();
    picker.multiple = true;
    picker.onchange = () => {
      [...picker.files].forEach(attach);
      picker.value = '';
      input.focus();
    };
  }
}
