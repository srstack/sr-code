import { copyText, renderMarkdown } from './render.js';

const scopes = {messages:'All messages', plan:'Plan', files:'Files', failures:'Failures'};
const empty = {
  messages:'No matching messages.',
  plan:'No checklist reported by this agent.',
  files:'No file edits recorded in this conversation.',
  failures:'No failed tools recorded in this conversation.',
};

function node(tag, text, name) {
  const el = document.createElement(tag);
  if (name) el.className = name;
  if (text) el.textContent = text;
  return el;
}

function button(label, run) {
  const b = node('button', label);
  b.type = 'button';
  b.onclick = run;
  return b;
}

// The review window is independent of the chat scrollback. Only one
// bounded page is in memory and opening a result never marks a reply read.
export function reviewSession(id, scope, term, { quote, reuse }) {
  const modal = node('dialog', '', 'session-review');
  const close = () => modal.close();
  const header = node('header');
  const tabs = node('div', '', 'review-tabs');
  const form = node('form');
  const field = node('input');
  field.type = 'search';
  field.setAttribute('aria-label', 'Filter session review');
  field.maxLength = 256;
  field.value = term;
  form.append(field, node('button', 'Search'));
  const status = node('div', '', 'review-status');
  status.setAttribute('role', 'status');
  const progress = node('progress');
  progress.setAttribute('aria-label', 'Completed steps');
  const list = node('div', '', 'review-results');
  const footer = node('footer');
  const preview = node('section', '', 'review-preview');
  const pane = node('div', '', 'review-main');
  pane.append(tabs, form, status, progress, list, footer);
  header.append(node('strong', 'Session review'), button('Close', close));
  modal.append(header, pane, preview);
  preview.hidden = true;
  const writable = () => !!document.querySelector('.session-dock #prompt:enabled:not([readonly])');
  let pending, offset = 0, previous;
  function back() {
    pane.hidden = false;
    preview.hidden = true;
    preview.replaceChildren();
    previous?.focus({preventScroll:true});
  }
  function inspect(row, trigger) {
    previous = trigger;
    const actions = node('div', '', 'review-actions');
    const copy = button('Copy', async () => { copy.textContent = await copyText(row.text) ? 'Copied' : 'Copy failed'; });
    const returnBtn = button('‹ Results', back);
    actions.append(returnBtn, copy);
    if (writable()) {
      const user = row.kind === 'user';
      actions.append(button(user ? 'Reuse text' : 'Quote', () => {
        if (!writable()) return;
        close();
        if (user) reuse(row.text);
        else quote(row.kind === 'file' ? row.title + '\n' + row.text : row.text);
      }));
    }
    if (row.fork && writable()) {
      const branch = button('Fork', close);
      branch.className = 'turn-fork';
      branch.dataset.uuid = row.fork;
      branch.title = 'Continue in a new session from this reply';
      actions.append(branch);
    }
    const body = node('div', '', 'review-body');
    body.append(node('h3', row.title));
    if (row.clipped) body.append(node('small', 'Showing an excerpt'));
    if (row.kind === 'assistant') {
      const md = node('div', '', 'content');
      md.innerHTML = renderMarkdown(row.text);
      body.append(md);
    } else if (row.kind === 'file') {
      const patch = node('pre');
      for (const line of row.text.split('\n')) {
        patch.append(node('span', line + '\n', line.startsWith('+') ? 'change-add' : line.startsWith('-') ? 'change-del' : ''));
      }
      body.append(patch);
    } else body.append(node('pre', row.text));
    pane.hidden = true;
    preview.hidden = false;
    preview.replaceChildren(actions, body);
    returnBtn.focus();
  }
  async function load(start = 0) {
    pending?.abort();
    const {signal} = pending = new AbortController();
    offset = start;
    for (const tab of tabs.children) tab.setAttribute('aria-pressed', String(tab.dataset.scope === scope));
    field.placeholder = scope === 'messages' ? 'Search the entire conversation' : 'Filter ' + scopes[scope].toLowerCase();
    list.replaceChildren();
    footer.replaceChildren();
    progress.hidden = true;
    status.textContent = 'Reading conversation…';
    try {
      const res = await fetch('/api/sessions/' + encodeURIComponent(id) + '/review', {
        method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({scope, query:term, offset}), signal,
      });
      if (!res.ok) throw Error();
      const data = await res.json();
      if (signal.aborted) return;
      const {items, count, completed = 0} = data;
      if (offset && !items.length) return load();
      if (scope === 'plan' && count) {
        status.textContent = (data.live ? 'Current turn' : 'Latest recorded plan') + ' · ' + completed + ' of ' + count + ' done';
        progress.hidden = false;
        progress.max = count;
        progress.value = completed;
      } else {
        status.textContent = !count ? (term ? 'No matches.' : empty[scope])
          : (offset + 1) + '–' + (offset + items.length) + ' of ' + count + (scope === 'files' ? ' · Recorded edits' : ' · Newest first');
      }
      for (const row of items) {
        const b = button('', () => inspect(row, b));
        b.dataset.kind = row.kind;
        b.append(node('strong', row.title), node('span',row.excerpt));
        if (row.turn && row.kind !== 'file') b.append(node('small','#' + row.turn));
        list.append(b);
      }
      list.scrollTop = 0;
      if (offset) footer.append(button('Previous', () => load(Math.max(0, offset - 30))));
      footer.append(button('Refresh', () => load(offset)));
      if (offset + items.length < count) footer.append(button('Next', () => load(offset + items.length)));
    } catch {
      if (signal.aborted) return;
      status.textContent = 'Could not read this conversation.';
      footer.append(button('Retry', () => load(offset)));
    }
  }
  for (const [name, label] of Object.entries(scopes)) {
    const tab = button(label, () => {
      if (scope !== name) field.value = term = '';
      scope = name;
      load();
    });
    tab.dataset.scope = name;
    tabs.append(tab);
  }
  form.onsubmit = e => { e.preventDefault(); term = field.value.trim(); load(); };
  field.onsearch = () => { if (!field.value && term) { term = ''; load(); } };
  modal.addEventListener('cancel', e => { if (!preview.hidden) { e.preventDefault(); back(); } });
  modal.addEventListener('close', () => {
    pending?.abort();
    window.removeEventListener('hashchange', close);
    modal.remove();
  }, {once:true});
  window.addEventListener('hashchange', close, {once:true});
  document.body.append(modal);
  modal.showModal();
  load();
}
