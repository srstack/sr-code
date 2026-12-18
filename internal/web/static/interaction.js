// Requests stay with the conversation, above the queue's message composer.
import { esc, currentDetailId, setPendingPermissionCounts } from './state.js';
import { readingPosition, restoreReadingPosition } from './conversation.js';

let pending = [];
let generation = 0, applied = 0;

export async function pollInteractions() {
  const request = ++generation;
  try {
    const res = await fetch('/api/interactions', {cache:'no-store'});
    if (!res.ok) return;
    const list = (await res.json()) || [];
    if (request < applied) return;
    applied = request;
    pending = list;
    renderInteractions();
  } catch { /* Keep the current form through a temporary disconnect. */ }
}

function renderQuestion(q, i) {
  const options = (q.options || []).map((o, j) => `
    <button type="button" class="qopt" data-index="${j}" aria-pressed="false">
      <span class="qopt-label">${esc(o.label)}</span>
      ${o.description ? `<span class="qopt-desc">${esc(o.description)}</span>` : ''}
      ${o.preview ? `<span class="qopt-preview">${esc(o.preview)}</span>` : ''}
    </button>`).join('');
  const type = q.secret ? 'password' : ['integer','number'].includes(q.type) ? 'number' : 'text';
  const hint = [q.multiSelect && 'Select all that apply', q.optional && 'Optional'].filter(Boolean).join(' · ');
  const placeholder = esc(q.placeholder || (options ? 'Or type your own answer…' : 'Type your answer…'));
  const attrs = `class="qother" aria-labelledby="question-${i}" placeholder="${placeholder}"`;
  const custom = q.multiline
    ? `<textarea ${attrs} rows="4">${esc(q.prefill || '')}</textarea>`
    : `<input ${attrs} type="${type}" step="${q.type === 'integer' ? '1' : 'any'}">`;
  return `<div class="question" role="group" aria-labelledby="question-${i}">
    ${q.header ? `<div class="q-header">${esc(q.header)}</div>` : ''}
    <div class="q-text" id="question-${i}">${esc(q.question)}${hint ? ` <span class="q-multi">${hint}</span>` : ''}</div>
    <div class="q-options">${options}</div>
    ${q.custom === false && options ? '' : custom}
  </div>`;
}

function wireQuestions(node, p) {
  const {questions, message} = p.tool_input;
  node.classList.add('ask');
  node.innerHTML = `${message ? `<div class="q-text">${esc(message)}</div>` : ''}
    ${questions.map(renderQuestion).join('')}
    <div class="actions"><button type="button" class="qignore">Skip</button>
      <button class="qsubmit" disabled>Submit answers</button></div>`;
  const submit = node.querySelector('.qsubmit');
  const fields = [...node.querySelectorAll('.question')];
  function selections(i) {
    const field = fields[i];
    const value = field.querySelector('.qother')?.value;
    const text = questions[i].multiline ? value : value?.trim();
    if (text) return [{label:text}];
    return [...field.querySelectorAll('.selected')].map(b => questions[i].options[b.dataset.index]);
  }
  function refresh() {
    submit.disabled = questions.some((q,i) => !q.optional && !selections(i).length);
  }
  fields.forEach((field,i) => {
    const input = field.querySelector('.qother');
    const buttons = field.querySelectorAll('.qopt');
    function select(b, active) {
      b.classList.toggle('selected', active);
      b.setAttribute('aria-pressed', String(active));
    }
    buttons.forEach(b => b.addEventListener('click', () => {
      const selected = b.classList.contains('selected');
      if (!questions[i].multiSelect) buttons.forEach(other => select(other, false));
      select(b, !selected);
      if (input) input.value = '';
      refresh();
    }));
    input?.addEventListener('input', () => {
      if (input.value.trim()) buttons.forEach(b => select(b, false));
      refresh();
    });
  });
  refresh();
  node.querySelector('.qignore').onclick = () => respond(node,p.id,{
    behavior:'deny', reason:'The user declined to answer. Continue in the conversation.',
  });
  node.onsubmit = event => {
    event.preventDefault();
    if (submit.disabled) return;
    if (p.options?.length) {
      const option = selections(0)[0];
      return respond(node,p.id,{behavior:'allow', option_id:option.value});
    }
    const answers = Object.create(null), values = Object.create(null);
    questions.forEach((q,i) => {
      const selected = selections(i);
      if (!selected.length) return;
      answers[q.question] = selected.map(o => o.label).join(', ');
      if (q.id != null) values[q.id] = selected.map(o => o.value ?? o.label);
    });
    respond(node,p.id,{behavior:'allow',answers,values});
  };
}

function wirePermission(node, p) {
  const input = p.tool_input || {};
  const {command, message, reason, ...details} = input;
  const info = typeof input === 'object' ? details : input;
  const body = [message, reason, command, Object.keys(info).length ? info : null]
    .filter(v => v != null && v !== '').map(v => typeof v === 'string' ? v : JSON.stringify(v,null,2)).join('\n');
  const backend = document.getElementById('chat-scroll')?.dataset.backend;
  const repeat = backend === 'codex' ? 'Allow for session' :
    backend === 'opencode2' ? 'Allow for project' : 'Allow always';
  const options = p.options?.length ? [...p.options] : [
    {kind:'allow_once',name:'Allow once'},
    ...(p.allow_always ? [{kind:'allow_always',name:repeat}] : []),
    {kind:'reject_once',name:'Deny'},
  ];
  if (!options.some(o => o.kind.startsWith('reject_'))) {
    options.push({kind:'reject_once',name:'Cancel'});
  }
  node.innerHTML = `<div class="meta"><strong>${esc(p.tool_name || p.event)}</strong>
      ${p.cwd ? `<span class="muted">${esc(p.cwd)}</span>` : ''}</div>
    ${body ? `<pre class="tool-input">${esc(body)}</pre>` : ''}
    <div class="actions"></div>`;
  const actions = node.querySelector('.actions');
  for (const o of options) {
    const allow = o.kind === 'allow_once' || o.kind === 'allow_always';
    const always = o.kind === 'allow_always';
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = (allow ? 'allow' : 'deny') + (always ? ' secondary' : ' primary');
    btn.textContent = o.name || o.kind.replaceAll('_', ' ');
    btn.onclick = () => respond(node,p.id,{
      behavior:allow ? 'allow' : 'deny', scope:always ? 'session' : 'once', option_id:o.optionId,
    });
    actions.append(btn);
  }
}

function renderInteractions() {
  const counts = new Map();
  for (const p of pending) {
    if (p.session_id) counts.set(p.session_id,(counts.get(p.session_id) || 0) + 1);
  }
  setPendingPermissionCounts(counts);
  const composer = document.querySelector('.session-dock > .composer');
  if (!composer) return;
  const here = pending.filter(p => p.session_id === currentDetailId);
  const existing = document.getElementById('session-permission');
  const p = here[0];
  const label = document.querySelector('.session-activity-review');
  if (p && label) {
    const title = p.tool_name === 'AskUserQuestion' ? 'Reply needed' : 'Approval required';
    const text = title + (here.length > 1 ? ' · 1 of ' + here.length : '');
    if (label.textContent !== text) label.textContent = text;
  }
  if (existing && existing.dataset.id === p?.id) return;
  if (!existing && !p) return;
  const chat = document.getElementById('chat-scroll');
  const position = readingPosition(chat);
  existing?.remove();
  if (!p) return restoreReadingPosition(chat, position);
  const node = document.createElement('form');
  node.id = 'session-permission';
  node.className = 'session-permission interaction';
  node.dataset.id = p.id;
  // ACP also carries questions as a set of one-shot permission options.
  // Retain the exact native ID even when labels are identical.
  const picks = p.options?.filter(o => o.kind === 'allow_once') || [];
  if (p.tool_name === 'AskUserQuestion' && picks.length &&
      p.options.every(o => ['allow_once','reject_once'].includes(o.kind))) {
    const raw = p.tool_input || {};
    const q = raw.input || raw;
    const question = raw.message || q.question || q.questions?.[0]?.question || 'Choose an option';
    const options = picks.map(o => ({label:o.name || o.optionId, value:o.optionId}));
    wireQuestions(node,{...p, tool_input:{questions:[{question, options, custom:false}]}});
  } else if (!p.options?.length && p.tool_name === 'AskUserQuestion' && p.tool_input?.questions?.length) {
    wireQuestions(node,p);
  } else {
    wirePermission(node,p);
  }
  composer.before(node);
  restoreReadingPosition(chat, position);
}

async function respond(node,id,decision) {
  if (node.inert) return;
  node.inert = true;
  node.querySelector('[role="alert"]')?.remove();
  try {
    const res = await fetch('/api/interactions/' + encodeURIComponent(id) + '/respond', {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({reason:'via usher web UI',...decision}),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      throw new Error(err.error || 'HTTP ' + res.status);
    }
    const questionId = pending.find(p => p.id === id)?.tool_input?.question_id;
    if (questionId) {
      for (const card of document.querySelectorAll('.async-question')) {
        if (card.dataset.questionId === questionId) {
          card.querySelector('strong').textContent = decision.behavior === 'allow' ? 'Answered' : 'Skipped';
        }
      }
    }
    applied = ++generation;
    pending = pending.filter(p => p.id !== id);
    renderInteractions();
  } catch (e) {
    node.inert = false;
    const error = document.createElement('div');
    error.className = 'send-notice';
    error.setAttribute('role','alert');
    error.textContent = 'Could not submit response. ' + e.message;
    node.querySelector('.actions').before(error);
  }
  pollInteractions();
}
