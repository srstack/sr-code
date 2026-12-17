// Header quota indicator: account/subscription quota windows for agents that
// authenticate via a login/subscription rather than a metered API key
// (Codex ChatGPT, Antigravity, Kiro, Kimi Code). Reads GET /api/quotas; providers that are
// unavailable or API-key-only are omitted by the server.
import { esc } from './state.js';
import { loadComponentUI } from './component-ui.js';

const btn = document.getElementById('quota-btn');
const pop = document.getElementById('quota-pop');
const content = document.getElementById('quota-content');
const closeBtn = document.getElementById('quota-close');
let lastHTML = '';
let component;
let loading = false;

function fmtNum(n) {
  const v = Number(n);
  if (!Number.isFinite(v)) return '';
  if (Math.abs(v) >= 1000) return v.toLocaleString(undefined, { maximumFractionDigits: 0 });
  return String(Math.round(v * 100) / 100);
}

function fmtResets(s) {
  if (!s) return '';
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return String(s);
  const now = new Date();
  const opts = { month: 'short', day: 'numeric' };
  if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
  if (d.getHours() || d.getMinutes()) {
    opts.hour = '2-digit';
    opts.minute = '2-digit';
  }
  return 'Resets ' + d.toLocaleString(undefined, opts);
}

function quotaData(id, snapshot) {
  const windows = (snapshot.windows || []).map(w => {
    const unit = w.unit ? ' ' + w.unit : '';
    let amount = '';
    if (w.used != null && w.limit != null) amount = `${fmtNum(w.used)} / ${fmtNum(w.limit)}${unit}`;
    else if (w.remaining != null && w.limit != null) amount = `${fmtNum(w.remaining)} / ${fmtNum(w.limit)}${unit} left`;
    return {
      label: w.label || w.id || 'Quota',
      pct: Math.round(Math.max(0, Math.min(100, Number(w.used_percent) || 0)) * 10) / 10,
      reset: fmtResets(w.resets_at),
      amount,
    };
  });
  const e = snapshot.extra;
  let amount = '';
  if (e) {
    const currency = e.currency ? ' ' + e.currency : '';
    if (e.used != null && e.limit != null) amount = `${fmtNum(e.used)} / ${fmtNum(e.limit)}${currency}`;
    else if (e.remaining != null) amount = `${fmtNum(e.remaining)}${currency} left`;
  }
  return {
    id, title: snapshot.title || id, plan: snapshot.plan, note: snapshot.note, windows,
    extra: amount ? { label: e.label || 'Extra usage', amount } : null,
  };
}

function snapshotHTML(quota) {
  const windows = quota.windows.map(w => {
    const level = w.pct >= 100 ? ' danger' : w.pct >= 80 ? ' warn' : '';
    return `<div class="quota-window">
      <div class="quota-window-head"><span>${esc(w.label)}</span><strong class="quota-percent${level}">${w.pct}% used</strong></div>
      <div class="quota-bar" aria-hidden="true"><div class="quota-bar-fill${level}" style="width:${w.pct}%"></div></div>
      ${w.amount || w.reset ? `<div class="quota-window-sub"><span>${esc(w.amount)}</span><span>${esc(w.reset)}</span></div>` : ''}
    </div>`;
  }).join('');
  return `<div class="quota-card">
    <div class="quota-head"><h3 class="quota-name">${esc(quota.title)}</h3>
      ${quota.plan ? `<span class="quota-plan">${esc(quota.plan)}</span>` : ''}</div>
    ${windows}
    ${quota.extra ? `<div class="quota-extra"><span>${esc(quota.extra.label)}</span><span>${esc(quota.extra.amount)}</span></div>` : ''}
    ${quota.note ? `<div class="quota-note">${esc(quota.note)}</div>` : ''}
  </div>`;
}

function render(data) {
  if (!btn || !pop) return;
  const quotas = (data && data.quotas) || {};
  const order = ['codex', 'agy', 'kiro', 'dsh', 'kimi'];
  const names = Object.keys(quotas).sort((a, b) => {
    const ia = order.indexOf(a), ib = order.indexOf(b);
    return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib) || a.localeCompare(b);
  });
  if (!names.length) {
    btn.hidden = true;
    pop.hidden = true;
    btn.setAttribute('aria-expanded', 'false');
    if (component) component.update({ quotas: [] });
    else content.replaceChildren();
    lastHTML = '';
    return;
  }
  btn.hidden = false;
  const items = names.map(name => quotaData(name, quotas[name]));
  if (component) {
    component.update({ quotas: items });
    return;
  }
  const html = items.map(snapshotHTML).join('');
  if (html !== lastHTML) {
    lastHTML = html;
    content.innerHTML = html;
  }
}

async function refresh() {
  if (loading) return;
  loading = true;
  try {
    const res = await fetch('/api/quotas', { cache: 'no-store' });
    if (res.ok) render(await res.json());
  } catch {/* keep the last snapshot */}
  finally { loading = false; }
}

export function initQuota() {
  if (!btn || !pop || !content || !closeBtn) return;
  const close = (restoreFocus = false) => {
    pop.hidden = true;
    btn.setAttribute('aria-expanded', 'false');
    if (restoreFocus) btn.focus();
  };
  btn.addEventListener('click', (e) => {
    e.stopPropagation();
    if (!pop.hidden) { close(); return; }
    pop.hidden = false;
    btn.setAttribute('aria-expanded', 'true');
    closeBtn.focus();
    refresh();
  });
  closeBtn.addEventListener('click', () => close(true));
  window.addEventListener('hashchange', () => close());
  document.addEventListener('click', (e) => {
    if (pop.hidden) return;
    if (!pop.contains(e.target) && !btn.contains(e.target)) close();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !pop.hidden) close(pop.contains(document.activeElement));
  });
  loadComponentUI().then(ui => {
    if (ui) component = ui.mountQuotas(content);
    refresh();
  });
  setInterval(() => { if (!document.hidden) refresh(); }, 15 * 60 * 1000);
}
