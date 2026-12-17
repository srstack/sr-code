// usher SPA: entry point.
// Hash-based routing between session list, detail view, new session, and main chat.

import { setEditorUrl, loadModelCatalogs } from './state.js';
import './render.js'; // side-effect: sets up marked, render-pill listeners
import { loadSidebar, updateSidebarActive } from './sidebar.js';
import { showList, loadList, leaveList } from './list.js';
import { showDetail, showNewSession, showMainChat, mountSessionComposer } from './detail.js';
import { pollInteractions } from './interaction.js';
import { initServiceWorker } from './push.js';
import { loadEmbeds, showEmbed, leaveEmbed } from './embedview.js';
import { initQuota } from './quota.js';
import { initSessionSwitcher } from './session-switcher.js';
import { loadConfig } from './component-ui.js';

window.addEventListener('hashchange', route);

function route() {
  const hash = location.hash || '#/';
  // The embed route keeps the shared navigation available around the iframe.
  document.body.classList.toggle('embed-route', hash.startsWith('#/ui/'));
  const listRoute = hash === '#/' || hash === '#/sessions';
  document.body.classList.toggle('list-route', listRoute);
  const transcriptRoute = hash.startsWith('#/s/') || hash === '#/chat' || hash.startsWith('#/chat/');
  document.body.classList.toggle('transcript-route', transcriptRoute);
  document.getElementById('render-pill').hidden = !transcriptRoute;
  if (!hash.startsWith('#/ui/')) leaveEmbed();
  if (!listRoute) leaveList();
  if (listRoute) {
    showList(hash === '#/' ? mountSessionComposer : null);
  } else if (hash === '#/new') {
    showNewSession();
  } else if (hash.startsWith('#/new/')) {
    showNewSession(decodeURIComponent(hash.slice('#/new/'.length)));
  } else if (hash === '#/chat' || hash.startsWith('#/chat/')) {
    const id = hash === '#/chat' ? 'default' : decodeURIComponent(hash.slice('#/chat/'.length));
    showMainChat(id);
  } else if (hash.startsWith('#/s/')) {
    showDetail(decodeURIComponent(hash.slice(4)));
  } else if (hash.startsWith('#/ui/')) {
    showEmbed(decodeURIComponent(hash.slice('#/ui/'.length)));
  }
  updateSidebarActive();
}

setInterval(pollInteractions, 2000);
pollInteractions();

setInterval(() => {
  loadSidebar();
  loadList();
}, 5000);
loadSidebar();

// Embedded agent UIs change rarely (a child flip to ready is the only live
// transition), so a slow 30s poll suffices — no SSE.
setInterval(loadEmbeds, 30000);
loadEmbeds();

route();

// Warm the shared model catalog cache at boot so no picker ever waits.
loadModelCatalogs();
initQuota();
initSessionSwitcher();

loadConfig()
  .then(c => { if (c) setEditorUrl(c.editor_url || ''); })
  .catch(() => {});

initServiceWorker();
