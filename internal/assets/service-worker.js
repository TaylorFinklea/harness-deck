// harness-deck service worker.
//
// Three responsibilities:
//   1. Cache the app shell so the dashboard loads instantly even on a
//      flaky tailnet (the live data still goes to the network).
//   2. Receive Web Push events and surface them as system notifications.
//   3. Open the relevant report when the user taps a notification.

// Bump CACHE name whenever the precached shell list changes — old SWs
// will purge their prior cache on activate.
const CACHE = 'harness-deck-v4';
const SHELL = ['/', '/manifest.webmanifest', '/icon.svg', '/icon-192.png', '/icon-512.png'];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE).then((c) => c.addAll(SHELL)).catch(() => {})
  );
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k)))
    )
  );
  self.clients.claim();
});

// Network-first for everything else: we want the dashboard to reflect
// the harness's latest report.json as soon as the network can deliver it.
// Cache is a fallback when offline so the shell still loads.
self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;
  // Notification targets require live data. A cached form can address an
  // obsolete question. Never substitute a stale page or the dashboard shell.
  const url = new URL(req.url);
  const alertLink = url.pathname === '/alerts' && url.searchParams.has('project') && url.searchParams.has('id');
  const reportLink = url.pathname.startsWith('/r/') && (url.searchParams.has('block') || url.searchParams.has('thread'));
  const liveAlerts = url.pathname === '/api/alerts' && url.searchParams.has('live');
  if (url.origin === self.location.origin && (alertLink || reportLink || liveAlerts)) {
    event.respondWith(fetch(req, {cache: 'no-store'}).catch(() => new Response(
      'This item is unavailable. Reconnect to the original host and reload.',
      {status: 503, headers: {'Content-Type': 'text/plain; charset=utf-8', 'Cache-Control': 'no-store'}}
    )));
    return;
  }
  // Imported reports, search results and viewer bytes follow live project visibility.
  let path;
  try { path = decodeURIComponent(new URL(req.url).pathname); } catch { return; }
  if (/^\/r\/[^/]+\/archify-[a-f0-9]{64}(?:\/|$)/.test(path) || path === '/api/search') return;
  // Host network state, peer inboxes and the remote API are live and
  // owner-only: never cache them, never answer them from a stale copy.
  if (path.startsWith('/api/local/') || path.startsWith('/api/v1/')) return;
  // Don't try to cache SSE — it's an open stream, not a resource.
  if (req.headers.get('accept') === 'text/event-stream') return;

  event.respondWith(
    fetch(req)
      .then(async (resp) => {
        // Only cache same-origin successful HTML/CSS/JS/icon responses.
        // The live projects index is no-store for older workers. Only this
        // worker's sanitized reconstruction may be saved for offline use.
        if (resp.ok && !resp.redirected &&
            (path === '/api/projects' || !/no-store/i.test(resp.headers.get('Cache-Control') || '')) &&
            new URL(req.url).origin === self.location.origin) {
          const copy = resp.clone();
          if (path === '/api/reports' || path === '/api/projects') {
            // Preserve offline access to ordinary reports. Never put the live
            // index (which can include private visual metadata) in CacheStorage.
            await copy.json().then((index) => {
              if (path === '/api/reports') {
                index.reports = (index.reports || []).filter(row => row.source !== 'archify');
                index.errors = [];
              } else {
                for (const project of index.projects || []) {
                  delete project.snapshots;
                  if (project.offline) {
                    project.history = project.offline.history;
                    project.history_total = project.offline.history_total;
                    delete project.offline;
                  }
                }
              }
              return caches.open(CACHE).then(c => c.put(req, Response.json(index)));
            }).catch(() => {});
          } else {
            caches.open(CACHE).then((c) => c.put(req, copy)).catch(() => {});
          }
        }
        return resp;
      })
      // A fetch still in flight in the old worker can recreate its cache
      // after activation. Never read a previous generation's project index.
      .catch(() => caches.open(CACHE).then(c => c.match(req).then(hit => hit || c.match('/'))))
  );
});

// Push notification. Payload is the JSON object Sender.Send delivered:
// {title, body, tag, url, project, run}. Tag dedupes repeated pushes for
// the same ask id so re-running the watcher doesn't stack notifications.
self.addEventListener('push', (event) => {
  if (!event.data) return;
  let payload;
  try {
    payload = event.data.json();
  } catch (e) {
    payload = { title: 'harness-deck', body: event.data.text() };
  }
  event.waitUntil(
    self.registration.showNotification(payload.title || 'harness-deck', {
      body: payload.body || '',
      tag: payload.tag,
      icon: '/icon-192.png',
      badge: '/icon-192.png',
      data: { url: payload.url || '/' },
    })
  );
});

// Only accept dashboard routes emitted by this origin, including old pushes
// without an item. Check the raw path before URL normalizes dot segments.
function notificationPath(raw) {
  if (raw === '/' || raw === '/alerts' || raw === '/agents') return raw;
  if (typeof raw !== 'string' || /[\\\x00-\x1f\x7f]/.test(raw)) return '/';
  try {
    if (/[\x00-\x1f\x7f]/.test(decodeURIComponent(raw))) return '/';
    const url = new URL(raw, self.location.origin);
    if (url.origin !== self.location.origin) return '/';
    if (/^\/alerts\?project=[\w.-]{1,200}&id=[\w.-]{1,200}$/.test(raw)) {
      return [...url.searchParams.values()].some(v => v === '.' || v === '..') ? '/' : raw;
    }
    const report = /^\/r\/([^/?#]+)\/([^/?#]+)(?:\?block=[^&#]+|#sec-\d+)?$/.exec(raw);
    if (report && !report.slice(1).map(decodeURIComponent).some(v => v === '.' || v === '..')) {
      return url.pathname + url.search + url.hash;
    }
  } catch (_) { /* malformed escape or URL */ }
  return '/';
}

async function openNotification(raw) {
  const path = notificationPath(raw);
  const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
  for (const client of windows) {
    if (client.frameType === 'nested' || new URL(client.url).origin !== self.location.origin) continue;
    try {
      const next = await client.navigate(path);
      if (next) return await next.focus();
    } catch (_) { /* client closed or cannot navigate; try another window */ }
  }
  if (self.clients.openWindow) return self.clients.openWindow(path);
}

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  event.waitUntil(openNotification(event.notification.data && event.notification.data.url));
});
