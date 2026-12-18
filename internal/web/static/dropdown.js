// sr code — reusable dropdown component (Codex GUI style).
//
// makeDropdown({options, value, label, icon, placeholder, onChange, filterable, allowCustom})
// returns { el, getValue, getDisplayLabel, setValue, setOptions, open, close }.
//
// options: [{id, label}] — label falls back to id. allowCustom adds a
// 'Use "<filter>"' row when the filter text matches no option, so gateways
// with unlisted models stay usable.

import { imeKey } from './state.js';

export function makeDropdown(opts) {
  const state = {
    options: opts.options || [],
    value: opts.value || '',
    filter: '',
    open: false,
    highlight: -1,
  };

  const el = document.createElement('div');
  el.className = 'dropdown';

  const trigger = document.createElement('button');
  trigger.type = 'button';
  trigger.className = 'dropdown-trigger';
  trigger.setAttribute('aria-haspopup', 'listbox');

  const pop = document.createElement('div');
  pop.className = 'dropdown-pop';
  pop.setAttribute('role', 'listbox');
  if (opts.label) pop.setAttribute('aria-label', opts.label);
  pop.hidden = true;

  el.appendChild(trigger);
  el.appendChild(pop);

  const labelOf = (id) => {
    const o = state.options.find(o => o.id === id);
    return o ? (o.shortLabel || o.label || o.id) : '';
  };

  const render = () => {
    const label = labelOf(state.value) || state.value;
    if (opts.label) {
      trigger.setAttribute('aria-label', opts.label + (label ? ', ' + label : ''));
      trigger.title = label || opts.label;
    }
    trigger.setAttribute('aria-expanded', String(state.open));
    trigger.innerHTML =
      (opts.icon && state.value ? opts.icon(state.value) : '') +
      `<span class="dropdown-value${label ? '' : ' placeholder'}">${escapeHtml(label || opts.placeholder || 'select')}</span>` +
      '<svg class="dropdown-chevron" width="10" height="6" viewBox="0 0 10 6" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="M1 1l4 4 4-4"/></svg>';
    trigger.classList.toggle('open', state.open);
  };

  const filtered = () => {
    const f = state.filter.trim().toLowerCase();
    if (!f) return state.options;
    return state.options.filter(o =>
      o.id.toLowerCase().includes(f) || (o.label || '').toLowerCase().includes(f));
  };

  const allowCustom = () => typeof opts.allowCustom === 'function' ? opts.allowCustom() : opts.allowCustom;
  let refreshing = false;
  let refreshFailed = false;
  const refreshLabel = () => refreshing ? 'Refreshing…' : refreshFailed ? 'Refresh failed · Retry' : 'Refresh models';
  const refresh = async force => {
    if (!opts.refresh || refreshing) return;
    refreshing = true;
    refreshFailed = false;
    const update = () => {
      const button = pop.querySelector('.dropdown-refresh');
      if (button) {
        button.disabled = refreshing;
        button.textContent = refreshLabel();
      }
    };
    update();
    try { await opts.refresh(force); }
    catch { refreshFailed = true; }
    finally { refreshing = false; update(); }
  };

  const renderPop = () => {
    const items = filtered();
    const rows = [];
    if (opts.refresh && (!opts.canRefresh || opts.canRefresh())) {
      rows.push(`<button type="button" class="dropdown-refresh" ${refreshing ? 'disabled' : ''}>${refreshLabel()}</button>`);
    }
    if (opts.filterable !== false && (allowCustom() || state.options.length > 6)) {
      const hint = allowCustom() ? 'Find or enter a model' : 'Filter options';
      rows.push(`<input class="dropdown-filter" type="text" aria-label="${hint}" placeholder="${hint}…" value="${escapeHtml(state.filter)}">`);
    }
    if (!items.length) {
      rows.push('<div class="dropdown-empty">no matches</div>');
    }
    items.forEach((o, i) => {
      const sel = o.id === state.value;
      rows.push(
        `<button type="button" class="dropdown-item${sel ? ' selected' : ''}${i === state.highlight ? ' highlight' : ''}" data-id="${escapeHtml(o.id)}" role="option" aria-selected="${sel}">` +
        (opts.icon ? opts.icon(o.id) : '') +
        `<span class="dropdown-item-label">${escapeHtml(o.label || o.id)}</span>` +
        (sel ? '<svg class="dropdown-check" width="14" height="14" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 8.5l3.5 3.5L13 4.5"/></svg>' : '') +
        `</button>`);
    });
    if (allowCustom() && state.filter.trim()) {
      const custom = state.filter.trim();
      if (!state.options.some(o => o.id === custom)) {
        rows.push(
          `<button type="button" class="dropdown-item dropdown-custom" data-custom="${escapeHtml(custom)}">` +
          `<span class="dropdown-item-label">Use "${escapeHtml(custom)}"</span></button>`);
      }
    }
    pop.innerHTML = rows.join('');
    pop.querySelector('.dropdown-refresh')?.addEventListener('click', () => refresh(true));
    const filterEl = pop.querySelector('.dropdown-filter');
    if (filterEl) {
      filterEl.addEventListener('input', () => {
        state.filter = filterEl.value;
        state.highlight = -1;
        renderPop();
        const f2 = pop.querySelector('.dropdown-filter');
        if (f2) { f2.focus(); f2.setSelectionRange(f2.value.length, f2.value.length); }
      });
      filterEl.focus({ preventScroll: true });
    }
    pop.querySelectorAll('.dropdown-item').forEach(item => {
      item.addEventListener('click', () => {
        choose(item.dataset.id !== undefined ? item.dataset.id : item.dataset.custom);
      });
    });
  };

  const onPopKey = (e) => {
    if (!state.open || imeKey(e)) return;
    if (e.target.closest('.dropdown-refresh') && (e.key === 'Enter' || e.key === ' ')) return;
    const items = filtered();
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const dir = e.key === 'ArrowDown' ? 1 : -1;
      state.highlight = Math.min(items.length - 1, Math.max(0, state.highlight + dir));
      renderPop();
      pop.querySelector('.highlight')?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter') {
      if (e.target.closest('.dropdown-item')) return;
      e.preventDefault();
      const custom = state.filter.trim();
      if (state.highlight >= 0 && items[state.highlight]) {
        choose(items[state.highlight].id);
      } else if (items.length === 1) {
        choose(items[0].id);
      } else if (allowCustom() && custom) {
        choose(custom);
      }
    } else if (e.key === 'Escape') {
      e.preventDefault();
      api.close();
      trigger.focus();
    }
  };

  const choose = (id) => {
    if (id === undefined) return;
    state.value = id;
    state.filter = '';
    state.highlight = -1;
    render();
    api.close();
    trigger.focus({ preventScroll: true });
    if (opts.onChange) opts.onChange(id);
  };

  const onDocClick = (e) => {
    if (!e.composedPath().includes(el)) api.close();
  };

  // Prefer opening below the trigger, but leave all choices reachable in
  // a short scroll container (for example, after a long prompt is pasted).
  const fitMenu = () => {
    const bounds = opts.boundary.getBoundingClientRect();
    const anchor = trigger.getBoundingClientRect();
    const below = bounds.bottom - anchor.bottom - 12;
    const above = anchor.top - bounds.top - 12;
    pop.style.removeProperty('max-height');
    const height = pop.offsetHeight;
    const up = height > below && above > below;
    pop.classList.toggle('opens-up', up);
    if (height > Math.max(above, below)) pop.style.maxHeight = Math.max(above, below) + 'px';
    pop.style.left = Math.min(0, bounds.right - anchor.left - pop.offsetWidth - 12) + 'px';
  };

  const api = {
    el,
    open() {
      if (state.open) return;
      state.open = true;
      state.filter = '';
      state.highlight = -1;
      pop.hidden = false;
      render();
      renderPop();
      if (opts.boundary) fitMenu();
      if (pop.querySelector('.dropdown-refresh')) refresh(false);
      document.addEventListener('click', onDocClick);
    },
    close() {
      if (!state.open) return;
      state.open = false;
      pop.hidden = true;
      render();
      document.removeEventListener('click', onDocClick);
    },
    getValue: () => state.value,
    // The selected option's label (for compact summaries elsewhere); falls
    // back to the raw value when the option list doesn't know it.
    getDisplayLabel() {
      const hit = (state.options || []).find(o => o.id === state.value);
      return (hit && hit.label) || state.value || '';
    },
    setValue(v) { state.value = v; render(); if (state.open) renderPop(); },
    setOptions(options, keepValue) {
      state.options = options || [];
      if (!keepValue) {
        // keep the current value when it still exists, else take the first
        if (!state.options.some(o => o.id === state.value)) {
          state.value = state.options.length ? state.options[0].id : '';
        }
      }
      render();
      if (state.open) {
        state.highlight = -1;
        renderPop();
        if (opts.boundary) fitMenu();
      }
    },
  };

  trigger.addEventListener('click', () => {
    if (state.open) api.close();
    else api.open();
  });
  el.addEventListener('keydown', (e) => {
    if (imeKey(e)) return;
    if (state.open) return onPopKey(e);
    if (e.key === 'Enter' || e.key === ' ' || e.key === 'ArrowDown') {
      e.preventDefault();
      api.open();
    }
  });

  render();
  return api;
}

function escapeHtml(s) {
  return String(s).replace(/[&<>"']/g, c => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  }[c]));
}
