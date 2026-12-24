import { currentDetailId, promptSummary, imeKey } from './state.js';

// Keep native, namespaced and flattened MCP calls in sync with core.IsImageTool.
export function isImageTool(name) {
  return /(^|__)show_image$/.test(name) || /^(?:mcp_)?(?:srcode|usher)_show_image$/.test(name)
    || /^@?srcode\/show_image$/.test(name);
}

// Only skip a tool in the summary when it actually renders inline.
export function inlineToolImage(p) {
  return !p.failed && currentDetailId && (p.toolCommand || p.toolTarget) && isImageTool(p.toolName);
}

// Remember a content block, not a percentage of the transcript. The dock,
// older pages and Markdown changes can all move the text above the reader.
export function readingPosition(chat) {
  if (!chat || chat.hidden) return null;
  if (chat.scrollHeight - chat.scrollTop - chat.clientHeight < 8) return { tail: true };
  const top = chat.getBoundingClientRect().top;
  const message = [...chat.querySelectorAll(':scope > .chat-message')]
    .find(n => n.getBoundingClientRect().bottom > top);
  const block = message && [...message.children].find(n => n.getBoundingClientRect().bottom > top);
  const node = block || message;
  return { node, offset: node && node.getBoundingClientRect().top - top, scrollTop: chat.scrollTop };
}

export function restoreReadingPosition(chat, pos) {
  if (!pos || chat.hidden) return;
  if (pos.tail) chat.scrollTop = chat.scrollHeight;
  else if (pos.node?.isConnected && pos.node.getClientRects().length) {
    chat.scrollTop += pos.node.getBoundingClientRect().top - chat.getBoundingClientRect().top - pos.offset;
  } else chat.scrollTop = pos.scrollTop;
}

// Only structured tool targets are candidates. The existing read-only file
// endpoint enforces the cwd fence, including symlink resolution.
function relativeFile(path, cwd) {
  if (!path || !cwd || /[\0\r\n\\]|…$|^(~|[a-z]+:|\/\/)/i.test(path)) return '';
  if (path.startsWith('/')) {
    const root = cwd.replace(/\/+$/, '') + '/';
    if (!path.startsWith(root)) return '';
    path = path.slice(root.length);
  }
  path = path.replace(/^(\.\/)+/, '');
  return path.split('/').some(s => !s || s === '..' || s === '.') ? '' : path;
}

export function toolKind(name) {
  switch (name.toLowerCase().replace(/[_-]/g, '')) {
    case 'read': case 'readfile': case 'viewfile': case 'fsread': return 'read';
    case 'edit': case 'multiedit': case 'write': case 'editfile': case 'writefile':
    case 'replaceinfile': case 'applypatch': case 'strreplacefile': case 'strreplace':
    case 'strreplaceeditor': case 'fswrite': case 'replacefilecontent': case 'multireplacefilecontent':
    case 'writetofile': return 'edit';
    case 'shell': case 'bash': case 'localshell': case 'exec': case 'execcommand':
    case 'execute': case 'runcommand': case 'executebash': return 'command';
    case 'glob': case 'grep': case 'search': case 'grepsearch': case 'searchfiles':
    case 'find': case 'findbyname': case 'websearch': case 'searchweb': return 'search';
    case 'webfetch': case 'fetchurl': case 'readurlcontent': case 'fetch': return 'fetch';
    case 'task': case 'tasklist': case 'taskoutput': case 'taskcreate': case 'taskget':
    case 'taskstop': case 'taskupdate': case 'todolist': case 'todowrite': case 'updateplan': return 'task';
    default: return 'other';
  }
}

export function summarizeActivity(parts, cwd, live) {
  const counts = {read: 0, edit: 0, command: 0, search: 0, fetch: 0, task: 0, other: 0};
  const reads = new Set();
  const files = new Map();
  let pending = 0, thinking = false, failed = 0;
  for (const p of parts) {
    if (p.type === 'thinking') thinking = true;
    if (p.type !== 'tool' || inlineToolImage(p)) continue;
    const kind = p.toolEdits?.length ? 'edit' : toolKind(p.toolName || '');
    if (p.failed) failed++;
    if (live && !p.content && !p.failed) {
      pending++;
      continue;
    }
    counts[kind]++;
    if (kind === 'read' && p.toolTarget) reads.add(p.toolTarget);
    if (kind !== 'edit' || p.failed) continue;
    for (const edit of p.toolEdits?.length ? p.toolEdits : [{path: p.toolTarget}]) {
      const path = relativeFile(edit.path, cwd);
      if (!path) continue;
      if (!files.has(path)) files.set(path, []);
      if (edit.patch) files.get(path).push(edit.patch);
    }
  }
  const count = (n, noun) => `${n} ${noun}${n === 1 ? '' : 's'}`;
  const labels = [];
  if (pending) labels.push(pending + ' running');
  if (counts.read) labels.push(reads.size === counts.read ? `Read ${count(reads.size, 'file')}` : count(counts.read, 'read'));
  if (counts.edit) {
    const name = files.size === 1 ? files.keys().next().value.split('/').pop() : '';
    labels.push(count(counts.edit, 'edit') + (name ? ' in ' + name : ''));
  }
  if (counts.search) labels.push(`${counts.search} ${counts.search === 1 ? 'search' : 'searches'}`);
  if (counts.fetch) labels.push(`${counts.fetch} web ${counts.fetch === 1 ? 'fetch' : 'fetches'}`);
  if (counts.task) labels.push(count(counts.task, 'task operation'));
  if (counts.command) labels.push(count(counts.command, 'command'));
  if (counts.other) labels.push(count(counts.other, 'tool call'));
  if (!labels.length && thinking) labels.push('Reasoning');
  return { label: labels.join(' · '), failed, files };
}

function renderRelatedFiles(turn, files) {
  if (!files.size) return;
  const row = document.createElement('div');
  row.className = 'related-files';
  row.innerHTML = '<span>Related files</span>';
  const names = [...files.keys()].map(path => path.split('/').pop());
  for (const [path, patches] of files) {
    const button = document.createElement('button');
    button.type = 'button';
    const name = path.split('/').pop();
    button.textContent = names.indexOf(name) === names.lastIndexOf(name) ? name : path;
    button.title = path;
    button.setAttribute('aria-label', 'Review ' + path);
    button.addEventListener('click', () => {
      button.dispatchEvent(new CustomEvent('review-file', { bubbles: true, detail: { path, patches } }));
    });
    row.append(button);
  }
  if (files.size > 3) {
    const extras = [...row.children].slice(4);
    const more = document.createElement('button');
    more.type = 'button';
    more.className = 'related-more';
    const toggle = expanded => {
      for (const b of extras) b.hidden = !expanded;
      more.textContent = expanded ? 'Show less' : `+${files.size - 3} more`;
      more.setAttribute('aria-expanded', String(expanded));
    };
    toggle(false);
    more.addEventListener('click', () => toggle(more.getAttribute('aria-expanded') !== 'true'));
    row.append(more);
  }
  turn.append(row);
}

// The turn control never moves a tool across prose. The inner details keep
// their own open state, including when the reader expands an in-flight turn.
export function updateTurnActivity(turn, parts, chat, live = false) {
  if (!live) {
    for (const tool of turn.querySelectorAll('.tool-details.running')) {
      tool.classList.remove('running');
      tool.querySelector('.tool-duration')?.remove();
      tool.querySelector('.tool-body').textContent = 'No output recorded';
    }
  }
  const {label, failed, files} = summarizeActivity(parts, chat.dataset.cwd, live);
  const role = turn.querySelector(':scope > .role');
  let toggle = role.querySelector('.turn-activity');
  if (label && !toggle) {
    toggle = document.createElement('button');
    toggle.type = 'button';
    toggle.className = 'turn-activity';
    toggle.innerHTML = '<span class="activity-summary"></span><span class="activity-failures"></span>';
    toggle.setAttribute('aria-expanded', 'false');
    turn.classList.add('activity-folded');
    role.append(toggle);
    toggle.addEventListener('click', () => {
      const position = readingPosition(chat);
      const folded = turn.classList.toggle('activity-folded');
      toggle.setAttribute('aria-expanded', String(!folded));
      // Opening should reveal the steps beneath the control, even on the
      // latest answer. Closing above the viewport preserves the reading line.
      if (folded && !position?.tail) restoreReadingPosition(chat, position);
    });
  }
  if (toggle) {
    toggle.firstChild.textContent = label;
    toggle.lastChild.textContent = failed ? ` · ${failed} failed` : '';
    toggle.title = toggle.textContent;
  }
  if (!live) renderRelatedFiles(turn, files);
}

export function searchSnippet(text, query) {
  const value = text.replace(/\s+/g, ' ').trim();
  const term = query.replace(/\s+/g, ' ').trim();
  if (!term) return '';
  const index = value.toLowerCase().indexOf(term.toLowerCase());
  if (index < 0) return '';
  const from = Math.max(0, index - 30);
  const to = index + term.length + 65;
  return (from ? '…' : '') + value.slice(from, to) + (to < value.length ? '…' : '');
}

// A recorded replacement may lack coordinates. Never present its row
// index as a line in the current file.
export function reviewRefs(patch) {
  let before, after;
  return patch.split(/\r\n?|\n/).map(line => {
    if (line.startsWith('@@')) {
      const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
      before = hunk ? Number(hunk[1]) : undefined;
      after = hunk ? Number(hunk[2]) : undefined;
      return '';
    }
    if (before == null && /^(---|\+\+\+) /.test(line)) return '';
    if (line.startsWith('-')) return before == null ? 'removed' : 'old line ' + before++;
    if (line.startsWith('+')) return after == null ? 'added' : 'new line ' + after++;
    if (before != null && line.startsWith(' ')) { before++; after++; }
    return '';
  });
}

// Locate literal matches inside long replies without replacing any Markdown
// nodes. Queries spanning formatting boundaries still land on the message.
function visibleMatch(block, term) {
  const nodes = document.createTreeWalker(block, NodeFilter.SHOW_TEXT);
  const needle = term.toLowerCase();
  for (let node; (node = nodes.nextNode());) {
    const index = node.data.toLowerCase().indexOf(needle);
    if (index < 0 || index + term.length > node.length) continue;
    const range = new Range();
    range.setStart(node, index);
    range.setEnd(node, index + term.length);
    if (range.getClientRects().length) return range;
  }
}

// The outline is derived from loaded user messages. Keep long histories
// usable with a bounded number of rail marks and a scrollable full list.
export function setupOutline(chat, openReview) {
  const nav = document.createElement('nav');
  nav.className = 'chat-outline';
  nav.setAttribute('aria-label', 'Conversation outline');
  nav.innerHTML = `<div class="outline-rail" aria-hidden="true"></div>
    <div id="outline-list" class="outline-list" hidden>
      <header>In this conversation <span></span></header>
      <a class="conversation-export" href="/api/sessions/${encodeURIComponent(chat.dataset.sessionId)}/export.md" download>Export Markdown</a>
      <input type="search" class="outline-search" placeholder="Search loaded messages" aria-label="Search loaded messages">
      <div class="outline-scopes">
        <button type="button" data-scope="messages">Search all</button>
        <button type="button" data-scope="plan">Plan</button>
        <button type="button" data-scope="files">Files</button>
        <button type="button" data-scope="failures">Failures</button>
      </div>
      <button type="button" class="outline-earlier">Load earlier messages</button>
      <div class="outline-links"></div>
      <div class="outline-links outline-hits" hidden></div>
    </div>`;
  nav.hidden = true;
  chat.after(nav);
  const rail = nav.querySelector('.outline-rail');
  const menu = nav.querySelector('.outline-list');
  const links = nav.querySelector('.outline-links');
  const search = nav.querySelector('.outline-search');
  const hits = nav.querySelector('.outline-hits');
  const earlier = nav.querySelector('.outline-earlier');
  const trigger = document.createElement('button');
  trigger.type = 'button';
  trigger.className = 'outline-trigger';
  trigger.title = 'Search and conversation outline';
  trigger.setAttribute('aria-label', trigger.title);
  trigger.setAttribute('aria-controls', menu.id);
  trigger.setAttribute('aria-expanded', 'false');
  trigger.innerHTML = `<svg viewBox="0 0 18 18" width="17" height="17" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><circle cx="7.5" cy="7.5" r="5.5"/><path d="m11.5 11.5 4.5 4.5"/></svg><span></span>`;
  document.getElementById('view-pill').before(trigger);
  let prompts;
  let current = -1;
  let jumped;
  let frame = 0;
  const reveal = () => {
    const button = links.children[current];
    if (!menu.hidden && button) links.scrollTop = button.offsetTop - (links.clientHeight - button.offsetHeight) / 2;
  };
  function highlight() {
    frame = 0;
    if (chat.hidden || !prompts?.length) return;
    const top = chat.getBoundingClientRect().top + Math.min(90, chat.clientHeight / 4);
    let lo = 0, hi = prompts.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (prompts[mid].getBoundingClientRect().top <= top) lo = mid + 1;
      else hi = mid;
    }
    // Several prompts can fit in the last screen. Keep the selected one
    // active until the reader scrolls, even if its top cannot align.
    if (jumped && jumped.top !== chat.scrollTop) jumped = null;
    const atEnd = chat.scrollHeight - chat.clientHeight - chat.scrollTop < 8;
    const index = jumped?.index ?? (atEnd ? prompts.length - 1 : Math.max(0, lo - 1));
    if (current === index) return;
    links.children[current]?.removeAttribute('aria-current');
    current = index;
    links.children[current].setAttribute('aria-current', 'location');
    rail.querySelector('.active')?.classList.remove('active');
    const mark = Math.round(current * (rail.childElementCount - 1) / Math.max(1, prompts.length - 1));
    rail.children[mark]?.classList.add('active');
    reveal();
  }
  function schedule() {
    if (!frame) frame = requestAnimationFrame(highlight);
  }
  function show(open, focus = false) {
    if (open && (nav.hidden || chat.hidden)) return;
    menu.hidden = !open;
    trigger.setAttribute('aria-expanded', String(open));
    if (open) {
      reveal();
      filter();
      if (focus) search.focus({ preventScroll: true });
    }
  }
  function filter() {
    const term = search.value.trim();
    links.hidden = !!term;
    hits.hidden = !term;
    if (!term) {
      hits.replaceChildren();
      reveal();
      return;
    }
    const results = [];
    for (const block of chat.querySelectorAll(':scope > .chat-message:is(.user, .assistant) > .content')) {
      const user = block.parentElement.classList.contains('user');
      const raw = block.dataset.raw ?? block.textContent;
      const snippet = searchSnippet(user ? promptSummary(raw) : raw, term);
      if (!snippet) continue;
      const button = document.createElement('button');
      button.type = 'button';
      button.dataset.index = results.length;
      const role = document.createElement('span');
      role.textContent = user ? 'You' : 'Reply';
      button.append(role, document.createTextNode(snippet));
      button.onclick = () => jump(null, block, term);
      results.push(button);
    }
    hits.replaceChildren(...(results.length ? results : ['No matching messages']));
  }
  search.oninput = filter;
  for (const b of nav.querySelectorAll('[data-scope]')) {
    b.onclick = () => {
      show(false);
      openReview(b.dataset.scope, b.dataset.scope === 'messages' ? search.value : '');
    };
  }
  function jump(index, target = prompts[index], term) {
    if (!target || !chat.contains(target)) return;
    show(false);
    const match = term && visibleMatch(target, term);
    const top = (match || target).getBoundingClientRect().top;
    chat.scrollTop += top - chat.getBoundingClientRect().top - (match ? chat.clientHeight / 3 : 12);
    if (match && globalThis.Highlight && CSS.highlights) {
      const highlight = new Highlight(match);
      CSS.highlights.set('conversation-match', highlight);
      setTimeout(() => {
        if (CSS.highlights.get('conversation-match') === highlight) CSS.highlights.delete('conversation-match');
      }, 2400);
    }
    jumped = index == null ? null : {index, top: chat.scrollTop};
    if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
      (target.matches('.content') ? target : target.querySelector('.content'))?.animate([
        {boxShadow: '0 0 0 2px var(--accent-border)'}, {boxShadow: '0 0 0 2px transparent'},
      ], {duration: 1300, easing: 'ease-in'});
    }
    chat.focus({preventScroll: true});
    schedule();
  }
  trigger.onclick = () => show(menu.hidden, true);
  rail.addEventListener('pointerenter', () => show(true));
  nav.addEventListener('pointerleave', () => {
    if (!nav.contains(document.activeElement)) show(false);
  });
  rail.addEventListener('click', e => {
    const mark = e.target.closest('[data-index]');
    if (mark) jump(Number(mark.dataset.index));
  });
  links.addEventListener('click', e => {
    const link = e.target.closest('button');
    if (link) jump(Number(link.dataset.index));
  });
  earlier.onclick = () => chat.querySelector('.load-earlier')?.click();
  menu.addEventListener('keydown', e => {
    if (imeKey(e)) return;
    if (e.key === 'Escape') {
      show(false);
      trigger.focus();
    }
    if (e.target === search && e.key === 'Enter') {
      e.preventDefault();
      if (!hits.hidden) hits.firstElementChild?.click();
      return;
    }
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    e.preventDefault();
    const index = Number(e.target.dataset.index ?? -1) + (e.key === 'ArrowDown' ? 1 : -1);
    if (index < 0 && !earlier.hidden) earlier.focus();
    else if (index < 0) search.focus();
    else (hits.hidden ? links : hits).children[index]?.focus();
  });
  const outside = e => {
    if (!menu.hidden && !nav.contains(e.target) && !trigger.contains(e.target)) show(false);
  };
  document.addEventListener('pointerdown', outside);
  document.addEventListener('focusin', outside);
  chat.addEventListener('scroll', schedule, {passive: true});
  const resize = new ResizeObserver(schedule);
  resize.observe(chat);
  window.addEventListener('hashchange', () => {
    resize.disconnect();
    trigger.remove();
    document.removeEventListener('pointerdown', outside);
    document.removeEventListener('focusin', outside);
    cancelAnimationFrame(frame);
  }, {once: true});

  return () => {
    const previous = chat.querySelector('.load-earlier');
    earlier.hidden = !previous;
    earlier.disabled = !!previous?.disabled;
    const next = [...chat.querySelectorAll(':scope > .chat-message.user')];
    nav.hidden = !next.length && !previous && !chat.querySelector('.assistant > .content');
    if (!menu.hidden && search.value && !hits.contains(document.activeElement)) filter();
    if (prompts?.length === next.length && prompts.every((p, i) => p === next[i])) {
      schedule();
      return;
    }
    current = -1;
    jumped = null;
    prompts = next;
    trigger.lastChild.textContent = prompts.length || '';
    nav.querySelector('header span').textContent = `${prompts.length} ${previous ? 'loaded' : 'prompts'}`;
    links.replaceChildren(...prompts.map((prompt, i) => {
      const button = document.createElement('button');
      button.type = 'button';
      button.dataset.index = i;
      const title = promptSummary(prompt.querySelector('.content')?.dataset.raw).trim().replace(/\s+/g, ' ') || 'Message';
      button.title = title.slice(0, 400);
      const number = document.createElement('span');
      number.textContent = String(i + 1).padStart(2, '0');
      button.append(number, document.createTextNode(title.length > 95 ? title.slice(0, 94) + '…' : title));
      return button;
    }));
    const n = Math.max(1, Math.min(16, prompts.length));
    rail.replaceChildren(...Array.from({length: n}, (_, i) => {
      const mark = document.createElement('span');
      mark.dataset.index = Math.round(i * Math.max(0, prompts.length - 1) / Math.max(1, n - 1));
      return mark;
    }));
    schedule();
  };
}
