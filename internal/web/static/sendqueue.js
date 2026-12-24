// The router owns the FIFO. A queued prompt is never a transcript message
// until the backend actually starts it and emits turn.user.
import { activityLabel } from './activity.js';
import { imeKey, esc, splitPrompt, promptSummary, promptText, draftFiles, appendDraft, clearDraft, growPrompt, pushSendHistory, resetHistoryNav } from './state.js';
import { appendChatMessage } from './render.js';
import { appModal, loadSidebar } from './sidebar.js';
import { readingPosition, restoreReadingPosition } from './conversation.js';

const requestId = () => crypto.randomUUID?.() || crypto.getRandomValues(new Uint32Array(4)).join('-');
const SEND = '<path d="M8 13V3M3.5 7.5 8 3l4.5 4.5"/>';
const QUEUE = '<path d="M2 4h12M2 8h8M2 12h5m6-3v6m-3-3h6"/>';
const icon = path => `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${path}</svg>`;

export function setupSendQueue(id, chat, model, initial) {
  const input = document.getElementById('prompt');
  if (!input) return { render() {}, update() { return true; }, setPhase() {}, activity() {}, current() {} };
  const send = document.getElementById('send');
  const stop = document.getElementById('stop-turn');
  const steer = document.getElementById('steer');
  const activity = document.getElementById('session-activity');
  const panel = document.getElementById('send-queue');
  const notice = document.getElementById('send-notice');
  const draftKey = 's:' + id;
  const base = '/api/sessions/' + encodeURIComponent(id);
  let state = { revision: -1, active: '', queue: [] };
  let posting = false, cancelling = false, streaming = false;
  let last = '';

  const progress = activity.querySelector('.session-activity-running');
  let phase = 'Waiting for agent';
  let latest, timer;
  function showActivity(next) {
    latest = next;
    clearTimeout(timer);
    function tick() {
      if (!chat.isConnected || !state.active || !latest) return;
      setPhase(activityLabel(latest));
      timer = setTimeout(tick, 1000);
    }
    tick();
  }

  function setPhase(next) {
    phase = next;
    const label = state.stopping || cancelling ? 'Stopping…' : phase;
    if (progress.textContent !== label) {
      progress.textContent = label;
      progress.title = label;
    }
  }

  function render(running = streaming) {
    streaming = running;
    const busy = !!state.active || streaming;
    const queued = busy || state.queue.length > 0;
    const stopping = state.stopping || cancelling;
    const hasMessage = !!input.value.trim() || draftFiles(draftKey).length > 0;
    activity.dataset.running = String(busy);
    setPhase(busy ? phase : 'Waiting for agent');
    if (steer) {
      steer.hidden = !state.can_steer || !state.active || !hasMessage || stopping;
      steer.disabled = posting || !!input.dataset.uploading;
    }
    stop.hidden = !busy;
    stop.disabled = !state.active || stopping;
    stop.title = state.queue.length ? 'Stop this turn and pause the queue' : 'Stop this turn';
    stop.setAttribute('aria-label', stop.title);
    send.hidden = busy && !hasMessage;
    send.disabled = posting || stopping || !!input.dataset.uploading || !hasMessage;
    const label = queued ? 'Queue message' : 'Send';
    if (send.title !== label) {
      send.title = label;
      send.setAttribute('aria-label', label);
      send.innerHTML = icon(queued ? QUEUE : SEND);
    }
    input.placeholder = queued ? 'Queue a follow-up…' : 'Message this session…';
  }

  function update(next, snapshot = false) {
    if (!next || !Array.isArray(next.queue) || !chat.isConnected) return false;
    // A delayed POST response may follow a newer SSE transition. The first
    // snapshot on each connection also handles a server restart.
    if (!snapshot && next.revision < state.revision) return false;
    if (!!next.active !== !!state.active) loadSidebar();
    const changed = next.active !== state.active;
    state = next;
    if (changed || snapshot || (next.activity && next.activity.updated >= (latest?.updated || 0))) {
      if (changed) phase = 'Waiting for agent';
      showActivity(next.activity);
    }
    const items = state.queue;
    const resume = state.paused && !state.active && items.length
      ? '<button type="button" data-action="resume">Resume</button>' : '';
    const warning = items[0]?.unconfirmed
      ? '<div class="send-notice" role="alert">Delivery unconfirmed. Check the conversation before retrying.</div>' : '';
    const html = items.length ? `
      <div class="queue-title"><span>${state.paused ? 'Queue paused' : 'Queued'} · ${items.length}</span>${resume}</div>
      ${warning}
      <ol>${items.map((item,i) => `<li data-index="${i}">
        <span class="queue-text" title="${esc(promptSummary(item.text))}">${esc(promptSummary(item.text))}</span>
        ${item.unconfirmed ? '<span class="queue-uncertain">Check delivery</span>' : ''}
        ${!item.managed && !item.unconfirmed && state.can_steer ? `<button type="button" data-action="insert" title="Insert with the running model" aria-label="Insert message ${i+1} into current turn">Insert</button>` : ''}
        ${i > 0 && !items[0].unconfirmed && !item.managed && !item.unconfirmed ? `<button type="button" data-action="next" title="Send next" aria-label="Send message ${i+1} next">${icon('<path d="M3 2h10M8 14V5M4 9l4-4 4 4"/>')}</button>` : ''}
        ${item.managed || item.unconfirmed ? '' : `<button type="button" data-action="edit" title="Edit queued message" aria-label="Edit message ${i+1}">${icon('<path d="M3 10l8-8 3 3-8 8-4 1 1-4ZM9 4l3 3"/>')}</button>`}
        <button type="button" data-action="remove" title="Remove from queue" aria-label="Remove message ${i+1}">${icon('<path d="M4 4l8 8m0-8-8 8"/>')}</button>
      </li>`).join('')}</ol>` : '';
    const position = html !== last && readingPosition(chat);
    if (html !== last) {
      panel.hidden = !html;
      panel.innerHTML = last = html;
    }
    render();
    if (position) restoreReadingPosition(chat, position);
    return true;
  }

  function report(msg) {
    notice.textContent = msg;
    notice.hidden = !msg;
  }

  async function request(route, method, payload) {
    report('');
    let res, body;
    try {
      res = await fetch(base + route, { method, ...(payload && {
        headers: {'Content-Type':'application/json'}, body: JSON.stringify(payload),
      }) });
      body = await res.json();
    } catch (error) {
      if (!payload?.request_id) throw error;
      // Read the acceptance receipt. Never retransmit an ambiguous POST.
      res = await fetch(base + '/receipts/' + encodeURIComponent(payload.request_id));
      body = await res.json();
    }
    update(body.state);
    if (!res.ok) throw new Error(body.error || 'HTTP ' + res.status);
    return body;
  }

  async function submit(inject = false) {
    if (inject && (!state.can_steer || !state.active)) return;
    const text = promptText(draftKey, input.value);
    if (!text.trim() || input.dataset.uploading || posting || cancelling || state.stopping) return;
    posting = true;
    input.value = '';
    clearDraft();
    resetHistoryNav();
    growPrompt(input);
    render();
    let echo;
    if (!streaming && !state.active && !state.queue.length) {
      chat.querySelector(':scope > .chat-loading')?.remove();
      echo = appendChatMessage({role:'user', content:text});
      echo.classList.add('optimistic');
    }
    try {
      const result = await request(inject ? '/steer' : '/send', 'POST',
        {text, model: inject ? '' : model(), after:state.active, request_id: requestId()});
      if (inject) report('Inserted into the current turn.');
      if (result.queued && echo?.classList.contains('optimistic')) echo.remove();
      pushSendHistory(draftKey, text);
    } catch (e) {
      if (echo?.classList.contains('optimistic')) echo.remove();
      appendDraft(draftKey, text);
      report('Check the conversation before retrying. ' + e.message);
    } finally {
      posting = false;
      render();
    }
  }

  async function cancel() {
    if (!state.active || cancelling || state.stopping) return;
    cancelling = true;
    render();
    try {
      await request('/send?turn=' + encodeURIComponent(state.active), 'DELETE');
    } catch (e) {
      report('Stop failed: ' + e.message.replace(/^interrupt failed: /, ''));
    } finally {
      cancelling = false;
      render();
    }
  }

  panel.addEventListener('click', async event => {
    const button = event.target.closest('button');
    if (!button) return;
    const action = button.dataset.action;
    const item = state.queue[button.closest('li')?.dataset.index ?? 0];
    if (!item) return;
    button.disabled = true;
    const path = '/queue/' + encodeURIComponent(item.id);
    try {
      if (action === 'resume') await request(path + '/resume', 'POST');
      else if (action === 'insert') {
        await request('/steer', 'POST', {item:item.id, after:state.active, request_id:requestId()});
        report('Inserted into the current turn.');
      } else if (action === 'next') {
        await request(path, 'POST', {action});
      } else if (action === 'edit') {
        const {text, files} = splitPrompt(item.text);
        const result = await appModal({
          title:'Edit queued message',
          body:files.map(f => '📎 ' + f.path.split('/').pop()).join(' · '),
          input:{label:'Message', multiline:true, value:text},
          actions:[{name:'save', label:'Save', kind:'primary'}, {name:'draft', label:'Move to input'}, {name:'cancel', label:'Cancel'}],
        });
        if (result?.action === 'save') {
          if (!result.text.trim() && !files.length) return report('A queued message cannot be empty.');
          await request(path, 'POST', {action, text:result.text});
        } else if (result?.action === 'draft') {
          await request(path, 'DELETE');
          const refs = files.map(f => '[file: ' + f.path + ']');
          appendDraft(draftKey, [result.text, ...refs].filter(Boolean).join('\n'));
          if (input.isConnected) input.focus({preventScroll:true});
        }
      } else if (action === 'remove') await request(path, 'DELETE');
    } catch (e) {
      report('Queue update failed: ' + e.message);
    } finally {
      button.disabled = false;
    }
  });
  send.addEventListener('click', () => submit());
  steer?.addEventListener('click', () => submit(true));
  stop.addEventListener('click', cancel);
  input.addEventListener('input', () => render());
  input.addEventListener('attachmentschange', () => render());
  input.addEventListener('keydown', e => {
    if (imeKey(e) || e.key !== 'Enter' || e.shiftKey) return;
    e.preventDefault();
    submit((e.ctrlKey || e.metaKey) && !!state.can_steer);
  });
  if (!update(initial)) render();
  // Older servers only send raw part and status events. When an activity
  // snapshot exists, a delayed part must not overwrite a newer timer.
  function fallbackPhase(next) {
    if (!latest) setPhase(next);
  }
  return { render, update, setPhase: fallbackPhase, activity: showActivity, current: () => state };
}
