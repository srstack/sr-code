// SR Code service worker — makes the app installable and lets the static
// shell load offline. It is deliberately conservative:
//
//   - It only ever touches same-origin GETs for the app shell + static
//     assets. /api/*, the SSE event stream, and /login,/logout,/healthz are
//     never intercepted, so authentication redirects and live data behave
//     exactly as they do without a service worker.
//   - Navigations are network-first (so a 401 -> /login redirect or a fresh
//     index.html always wins online) and fall back to the cached shell
//     offline.
//   - Revalidate assets online and fall back to cached copies offline.

const CACHE = 'usher-shell-v3';
const SHELL = [
  '/',
  '/app.js',
  '/state.js',
  '/render.js',
  '/sidebar.js',
  '/workspaces.js',
  '/subagents.js',
  '/session-switcher.js',
  '/component-ui.js',
  '/components/workspace.js',
  '/components/workspace.css',
  '/list.js',
  '/detail.js',
  '/sendqueue.js',
  '/activity.js',
  '/conversation.js',
  '/review.js',
  '/terminal.js',
  '/interaction.js',
  '/dropdown.js',
  '/model-options.js',
  '/filesview.js',
  '/files-highlight.js',
  '/trajectory.js',
  '/embedview.js',
  '/quota.js',
  '/push.js',
  '/style.css',
  '/vendor/marked.umd.js',
  '/manifest.webmanifest',
  '/icons/icon.svg',
  '/icons/apple-touch-icon.png',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
];

self.addEventListener('install', (e) => {
  e.waitUntil(
    caches.open(CACHE)
      // Tolerate a missing asset (e.g. a renamed vendor file) so install
      // never wedges the whole worker.
      .then((c) => Promise.allSettled(SHELL.map(async url => {
        const res = await fetch(url, {cache: 'no-cache'});
        if (res.ok && !res.redirected) await c.put(url, res);
      })))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (e) => {
  e.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

// --- web push ------------------------------------------------------------
//
// The server (internal/push) sends an encrypted JSON notification on turn-end
// and on a new permission prompt. We render the two kinds differently: a
// permission prompt is sticky and carries inline Allow/Deny actions wired
// straight to the interactions API; a turn-done is a quiet, collapsible note.

self.addEventListener('push', (e) => {
  let d = {};
  try { d = e.data ? e.data.json() : {}; } catch (_) { d = {}; }

  const opts = {
    body: d.body || '',
    tag: d.tag || 'usher',
    icon: '/icons/icon-192.png',
    badge: '/icons/icon-192.png',
    data: { url: d.url || '/', interaction_id: d.interaction_id || '' },
  };
  if (d.kind === 'permission') {
    opts.requireInteraction = true; // stays until acted on (desktop)
    opts.actions = [
      { action: 'allow', title: 'Allow' },
      { action: 'deny', title: 'Deny' },
    ];
  } else if (d.kind === 'question') {
    opts.requireInteraction = true;
  } else {
    opts.silent = true; // turn-done is low-priority
  }
  e.waitUntil(self.registration.showNotification(d.title || 'usher', opts));
});

self.addEventListener('notificationclick', (e) => {
  e.notification.close();
  const data = e.notification.data || {};

  // Inline Allow/Deny answers the pending interaction without opening the app.
  // Same-origin fetch carries the auth cookie, so no extra credentials needed.
  if ((e.action === 'allow' || e.action === 'deny') && data.interaction_id) {
    e.waitUntil(fetch('/api/interactions/' + data.interaction_id + '/respond', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ behavior: e.action, scope: 'once' }),
    }).catch(() => {}));
    return;
  }

  const url = data.url || '/';
  e.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((cs) => {
      for (const c of cs) {
        if ('focus' in c) {
          c.focus();
          c.postMessage({ type: 'navigate', url });
          return undefined;
        }
      }
      return self.clients.openWindow(url);
    })
  );
});

self.addEventListener('fetch', (e) => {
  const req = e.request;
  if (req.method !== 'GET') return;

  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;

  // Never cache authentication, live API traffic or embedded agent UIs.
  // The renderer is eligible for offline use only after its first import.
  const p = url.pathname;
  if (!SHELL.includes(p) && p !== '/vendor/pele.js' && p !== '/theme.css') return;

  // Only fall back on connection failure. Login pages, errors and API
  // responses must never overwrite an offline copy of an asset.
  const key = p === '/' ? '/' : req;
  const network = fetch(req, {cache: 'no-cache'});
  e.waitUntil(network.then(res => {
    if (res.status === 200 && res.type === 'basic' && !res.redirected) {
      const copy = res.clone();
      return caches.open(CACHE).then(cache => cache.put(key, copy));
    }
  }).catch(() => {}));
  e.respondWith(network.catch(async () => (await caches.match(key)) || Response.error()));
});
