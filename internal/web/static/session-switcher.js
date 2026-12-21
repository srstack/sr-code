// Quick navigation uses the same discovered sessions as the sidebar.
import { imeKey, esc, fetchSessions, getLastSessions } from './state.js';
import { byRecent } from './workspaces.js';
import { backendMark, backendName } from './render.js';

export function initSessionSwitcher() {
  const dialog = document.getElementById('session-switcher');
  const trigger = document.getElementById('sidebar-search');
  const input = document.getElementById('switcher-query');
  const results = document.getElementById('switcher-results');
  const status = document.getElementById('switcher-status');
  let sessions = [];
  let opener = null;
  let request = 0;

  const render = () => {
    const terms = input.value.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean);
    const matches = sessions.filter(s => {
      if (s.is_subagent || ((s.archived || s.is_automation) && !terms.length)) return false;
      const text = [s.title, s.cwd, s.backend, backendName(s.backend)].join(' ').toLocaleLowerCase();
      return terms.every(term => text.includes(term));
    }).sort(byRecent);
    results.innerHTML = matches.slice(0, 12).map(s => `
      <li>
        <a href="#/s/${encodeURIComponent(s.id)}">
          ${backendMark(s.backend)}
          <span class="switcher-result-title">${esc(s.title || 'Untitled session')}</span>
          <span class="switcher-result-path">${esc(s.cwd || '')}</span>
          ${s.archived ? '<span class="switcher-result-label">Archived</span>' : ''}
        </a>
      </li>`).join('');
    status.hidden = matches.length > 0;
    if (!status.hidden) status.textContent = terms.length ? 'No matching sessions.' : 'No recent sessions.';
  };

  const open = async () => {
    if (dialog.open) return;
    opener = document.activeElement;
    input.value = '';
    sessions = getLastSessions();
    render();
    dialog.showModal();
    if (!sessions.length) status.textContent = 'Loading sessions…';
    const id = ++request;
    try {
      const data = await fetchSessions();
      if (!dialog.open || id !== request) return;
      sessions = data || [];
      // Do not replace a result while the user is navigating it.
      if (!results.contains(document.activeElement)) render();
    } catch {
      if (dialog.open && id === request && !sessions.length) status.textContent = 'Could not load sessions.';
    }
  };

  trigger.addEventListener('click', open);
  input.addEventListener('input', render);
  dialog.addEventListener('close', () => {
    if (opener?.isConnected) opener.focus({ preventScroll: true });
  });
  dialog.addEventListener('click', e => {
    if (e.target.closest('#switcher-results a')) opener = null;
    if (e.target === dialog || e.target.closest('#switcher-close, #switcher-results a')) dialog.close();
  });
  dialog.addEventListener('keydown', e => {
    if (imeKey(e)) return;
    const links = [...results.querySelectorAll('a')];
    if (!links.length) return;
    if (e.key === 'Enter' && e.target === input) {
      e.preventDefault();
      links[0].click();
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const i = links.indexOf(document.activeElement);
      if (e.key === 'ArrowDown') links[Math.min(i + 1, links.length - 1)].focus();
      else if (i > 0) links[i - 1].focus();
      else input.focus();
    }
  });
  document.addEventListener('keydown', e => {
    if (imeKey(e) || e.altKey || e.shiftKey || !(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== 'k') return;
    // Preserve Ctrl-K as terminal input while typing into the session shell.
    if (e.target.id === 'term-input') return;
    e.preventDefault();
    open();
  });
  window.addEventListener('hashchange', () => {
    if (dialog.open) dialog.close();
  });
}
