// Header quota indicator: account/subscription quota windows for agents that
// authenticate via a login/subscription rather than a metered API key
// (Codex ChatGPT, Antigravity, Kiro, Kimi Code). Reads GET /api/quotas; providers that are
// unavailable or API-key-only are omitted by the server.
import { esc } from './state.js';

const btn = document.getElementById('quota-btn');
const pop = document.getElementById('quota-pop');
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
  return 'resets ' + d.toLocaleString(undefined, opts);
}

function windowHTML(w) {
  const pct = Math.max(0, Math.min(100, Number(w.used_percent) || 0));
  const level = pct >= 100 ? ' danger' : pct >= 80 ? ' warn' : '';
  let abs = '';
  if (w.used != null && w.limit != null) {
    abs = `${fmtNum(w.used)} / ${fmtNum(w.limit)}${w.unit ? ' ' + w.unit : ''}`;
  } else if (w.remaining != null && w.limit != null) {
    abs = `${fmtNum(w.remaining)} / ${fmtNum(w.limit)}${w.unit ? ' ' + w.unit : ''} left`;
  }
  const reset = fmtResets(w.resets_at);
  const pctLabel = (Math.round(pct * 10) / 10) + '% used';
  return `<div class="quota-window">` +
    `<div class="quota-window-head"><span>${esc(w.label || w.id || 'quota')}</span><span>${esc(pctLabel)}</span></div>` +
    `<div class="quota-bar"><div class="quota-bar-fill${level}" style="width:${pct.toFixed(1)}%"></div></div>` +
    ((abs || reset) ? `<div class="quota-window-sub"><span>${esc(abs)}</span><span>${esc(reset)}</span></div>` : '') +
    `</div>`;
}

function snapshotHTML(name, s) {
  const title = s.title || name;
  const plan = s.plan ? `<span class="quota-plan">${esc(s.plan)}</span>` : '';
  let rows = '';
  for (const w of (s.windows || [])) rows += windowHTML(w);
  if (s.extra) {
    const e = s.extra;
    const parts = [];
    if (e.used != null && e.limit != null) {
      parts.push(`${fmtNum(e.used)} / ${fmtNum(e.limit)}${e.currency ? ' ' + e.currency : ''}`);
    } else if (e.remaining != null) {
      parts.push(`${fmtNum(e.remaining)}${e.currency ? ' ' + e.currency : ''} left`);
    }
    if (parts.length) {
      rows += `<div class="quota-extra"><span>${esc(e.label || 'Extra usage')}</span><span>${esc(parts.join(' · '))}</span></div>`;
    }
  }
  const note = s.note ? `<div class="quota-note">${esc(s.note)}</div>` : '';
  return `<div class="quota-card">` +
    `<div class="quota-head"><span class="quota-name">${esc(title)}</span>${plan}</div>` +
    rows + note + `</div>`;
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
    pop.innerHTML = '';
    return;
  }
  btn.hidden = false;
  btn.title = 'account quotas: ' + names.join(', ');
  pop.innerHTML = names.map(n => snapshotHTML(n, quotas[n])).join('');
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
  if (!btn || !pop) return;
  const close = () => {
    pop.hidden = true;
    btn.setAttribute('aria-expanded', 'false');
  };
  btn.addEventListener('click', (e) => {
    e.stopPropagation();
    if (!pop.hidden) { close(); return; }
    pop.hidden = false;
    btn.setAttribute('aria-expanded', 'true');
    refresh();
  });
  document.addEventListener('click', (e) => {
    if (pop.hidden) return;
    if (!pop.contains(e.target) && !btn.contains(e.target)) close();
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !pop.hidden) close();
  });
  refresh();
  setInterval(() => { if (!document.hidden) refresh(); }, 15 * 60 * 1000);
}
