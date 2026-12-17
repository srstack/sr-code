// usher SPA: embedded agent UIs — the sidebar "Interfaces" section and the
// #/ui/{name} full-view iframe route. Data comes from GET /api/embeds
// ([{name,title,port,ready,query?}]); each ready embed is served same-origin
// under /embed/<name>/ (also reachable directly on its dedicated port for
// LAN clients that can reach it) behind the same auth cookie as the main UI.

import {
  esc, root, subtitle, closeES,
  setCurrentDetailId, setCurrentDraftKey,
} from './state.js';
import { backendMark } from './render.js';
import { updateSidebarActive } from './sidebar.js';

// --- embedview-private state ---
const openLink = document.getElementById('embed-open');
let loaded = false;
let loading = false;
let embeds = [];           // latest /api/embeds payload
let lastSidebarHtml = '';  // innerHTML cache: skip rewrites when nothing changed
let lastViewHtml = '';     // same for the active #/ui/ view (an iframe rewrite
                           // would reload it, so the cache is load-bearing here)
let activeEmbed = null;    // embed name currently routed to; null off #/ui/
let startRetry = null;     // 5s refetch timer while the viewed embed is !ready

// ---------- data ----------

// Polled once at load and every 30s from app.js. Also re-renders the active
// #/ui/ view, so a poll that flips ready swaps the "Starting…" note for the
// iframe without a route change.
export async function loadEmbeds() {
  if (loading) return;
  loading = true;
  try {
    const res = await fetch('/api/embeds');
    if (res.ok) {
      embeds = (await res.json()) || [];
      loaded = true;
    }
  } catch {/* server may be down briefly — keep the last list */}
  finally { loading = false; }
  renderSidebarEmbeds();
  if (activeEmbed) renderEmbedView(activeEmbed);
}

// ---------- sidebar "Interfaces" section ----------

// One row per embed under the session list: green dot when the child is up,
// grey while it is still starting. The whole section stays hidden when no
// embeds are configured.
function renderSidebarEmbeds() {
  const wrap = document.getElementById('sidebar-interfaces');
  const list = document.getElementById('sidebar-embeds');
  if (!wrap || !list) return;
  wrap.hidden = embeds.length === 0;
  const html = embeds.map(e => {
    const href = '#/ui/' + encodeURIComponent(e.name);
    const status = e.ready ? 'Ready' : 'Starting';
    return `<li class="sidebar-item embed-row">
      <a href="${esc(href)}" data-route="ui:${esc(e.name)}" title="${esc(e.title)}">
        ${backendMark(e.name)}
        <span class="embed-row-title">${esc(e.title)}</span>
        <span class="embed-row-status${e.ready ? ' ready' : ''}">${status}</span>
      </a>
    </li>`;
  }).join('');
  if (html === lastSidebarHtml) return;
  lastSidebarHtml = html;
  list.innerHTML = html;
  updateSidebarActive();
}

// ---------- #/ui/{name} view ----------

export function showEmbed(name) {
  closeES();
  setCurrentDetailId(null);
  setCurrentDraftKey(null);
  activeEmbed = name;
  lastViewHtml = ''; // force a fresh mount even if the markup matches a prior view
  renderEmbedView(name);
}

// Called by app.js on every route that is NOT #/ui/*, so the start-retry
// timer doesn't keep polling after the user navigates away.
export function leaveEmbed() {
  activeEmbed = null;
  openLink.hidden = true;
  openLink.removeAttribute('href');
  if (startRetry) { clearTimeout(startRetry); startRetry = null; }
}

// isDirectHost reports whether a dedicated embed port is likely reachable:
// loopback or a bare IP/hostname with no domain suffix. A named domain
// (reverse-proxied) only exposes usher's own port.
function isDirectHost(hostname) {
  if (!hostname || hostname === 'localhost' || hostname.includes(':')) return true;
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(hostname);
}

function renderEmbedView(name) {
  const e = embeds.find(x => x.name === name);
  subtitle.textContent = e?.title || 'Interface';
  openLink.hidden = !e?.ready;
  let html;
  if (e && e.ready) {
    // A dedicated origin per embed is the robust design: the child's workers
    // make root-absolute requests that a path proxy cannot rebase (dsh's RPC
    // stream). Direct/LAN access uses the port; a named domain cannot reach
    // it, so fall back to the same-origin /embed/<name>/ proxy (works for
    // UIs without root-absolute worker traffic).
    const direct = isDirectHost(location.hostname);
    const src = direct
      ? location.protocol + '//' + location.hostname + ':' + e.port + '/' + (e.query || '')
      : '/embed/' + encodeURIComponent(e.name) + '/' + (e.query || '');
    openLink.href = src;
    html = `<div class="embed-view"><iframe src="${esc(src)}" title="${esc(e.title)}"></iframe></div>`;
  } else if (!loaded || e) {
    openLink.removeAttribute('href');
    const title = e ? `Starting ${esc(e.title)}…` : 'Loading interface…';
    html = `<div class="embed-view"><section class="embed-note" role="status">
      <span class="embed-spinner" aria-hidden="true"></span>
      <h1>${title}</h1>
    </section></div>`;
  } else {
    openLink.removeAttribute('href');
    html = `<div class="embed-view"><section class="embed-note">
      <h1>Interface unavailable</h1>
      <p>No interface named “${esc(name)}” is configured.</p>
      <a href="#/">Back to sessions</a>
    </section></div>`;
  }
  if (html !== lastViewHtml) {
    lastViewHtml = html;
    root.innerHTML = html;
  }
  // While the viewed embed is up but not ready, poll faster than the 30s
  // baseline so the note swaps to the iframe soon after the child binds.
  if (startRetry) { clearTimeout(startRetry); startRetry = null; }
  if ((!loaded || (e && !e.ready)) && activeEmbed === name) {
    startRetry = setTimeout(() => {
      startRetry = null;
      if (activeEmbed === name) loadEmbeds();
    }, 5000);
  }
}
