// aggregator-hosts.js — window.HDHosts. The Hosts view: one inbox across this
// computer and the other harness-deck hosts it is connected to, plus the
// controls that choose how (or whether) this computer joins that network.
//
// A separate IIFE like aggregator-alerts.js. The feature only exists on the
// desktop that runs the server: GET /api/local/network answers there and 404s
// for every other client, so a phone or a LAN browser never sees the tab. The
// core asks render()/banner()/tabLabel() while building the page; this module
// repaints its own view (#view-hosts) for in-view changes and fires
// 'hd:hosts-render' only when something the core draws (tab label, inbox
// banner) changes.
//
// Every byte from a host — titles, report text, notes, error strings — goes in
// through textContent (HDDom.el); no host-supplied markup is ever parsed.
// Hosts are independent: each one is fetched, keyed and shown on its own, so a
// host that is offline never hides or delays another. Nothing here is cached
// for offline use, and nothing is written while offline: a write that could
// not be confirmed is only resent when the user taps again, with the same
// request id so the host can tell a retry from a second answer.
window.HDHosts = (function () {
  'use strict';

  var el = window.HDDom.el;

  function usesHelper(mode) { return mode === 'builtin' || mode === 'builtin-devices'; }
  var MODES = {
    'builtin-devices': { label: 'Selected Tailscale devices', hint: 'For tagged or personal devices. Start with no access, then verify each device ID.' },
    local: { label: 'This computer only', hint: 'Other hosts are disconnected. Your existing notification settings stay in place.' },
    builtin: { label: 'Built-in Tailscale', hint: 'Harness Deck joins your tailnet as its own device. Sign in once to connect.' },
    system: { label: 'This computer’s Tailscale', hint: 'Uses the Tailscale already running on this computer. Nothing new to install.' },
    custom: { label: 'Existing configuration', hint: 'Serves the full dashboard using the bind address, access rules and certificates in config.json. Peer aggregation is off.' }
  };
  var DNS_LABEL = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
  var POLL_MS = 30000;       // host inboxes while the view is open
  var STARTING_POLL_MS = 2500; // network state while it is starting / waiting for sign-in
  var FETCH_TIMEOUT_MS = 15000;

  var available = false;     // GET /api/local/network answered: this is the local desktop
  var net = null;            // last network state from the server
  var netError = '';         // last failure talking to the local server
  var netDraft = null;       // { mode, share, hostname } once the user edits the form
  var netBusy = false;
  var netNotice = null;      // { text, level }
  var peerDraft = '';
  var peerBusy = false;
  var peerNotice = null;
  var connOpen = null;       // user toggled the connection panel (null = default)
  var active = false;        // Hosts view is the current view
  var hosts = {};            // host id → { status, error, reports, alerts, name, loadedAt, gen }
  var details = {};          // item key → { status, data, error, gen }
  var openKey = null;        // item whose detail is expanded
  var drafts = {};           // item key|block → answer draft
  var inflight = {};         // write slot → request id (kept until confirmed)
  var notices = {};          // item key → { text, level }
  var busy = {};             // item key → true while a write is in flight
  var focusId = null, focusSel = null; // focused control (data-focus) across repaints
  var lastCoreSig = '';
  var pollTimer = null, netTimer = null;
  var filters = (function () {
    try { return JSON.parse(sessionStorage.getItem('hd:hosts:filters') || '{}') || {}; } catch (_) { return {}; }
  })();
  if (typeof filters.host !== 'string') filters.host = '';
  if (typeof filters.project !== 'string') filters.project = '';
  filters.quiet = !!filters.quiet;

  function saveFilters() {
    try { sessionStorage.setItem('hd:hosts:filters', JSON.stringify(filters)); } catch (_) {}
  }

  // ---------- small helpers ----------

  function str(v) { return typeof v === 'string' ? v : (v == null ? '' : String(v)); }
  function num(v) { var n = Number(v); return isFinite(n) && n > 0 ? Math.floor(n) : 0; }
  function list(v) { return Array.isArray(v) ? v : []; }
  function clip(s, n) { s = str(s).trim(); return s.length > n ? s.slice(0, n) + '…' : s; }
  function online() { return navigator.onLine !== false; }

  function newRequestID() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID();
    return 'h' + Date.now().toString(36) + Math.random().toString(36).slice(2, 12);
  }

  function ago(iso) {
    var t = Date.parse(iso || '');
    if (isNaN(t)) return '';
    var s = Math.max(0, Math.round((Date.now() - t) / 1000));
    if (s < 60) return s + 's ago';
    if (s < 3600) return Math.round(s / 60) + 'm ago';
    if (s < 86400) return Math.round(s / 3600) + 'h ago';
    return Math.round(s / 86400) + 'd ago';
  }

  function enc(parts) { return parts.map(encodeURIComponent).join('/'); }
  function itemKey(hid, type, project, id) { return enc([hid, type, project, id]); }
  function hostPath(hid) { return '/api/local/hosts/' + encodeURIComponent(hid); }
  function detailPath(it) {
    return hostPath(it.host) + '/' + (it.type === 'alert' ? 'alerts' : 'reports') + '/' +
      encodeURIComponent(it.project) + '/' + encodeURIComponent(it.id);
  }

  // Only https sign-in links are offered, and only as a link the user taps.
  function safeHTTPS(u) {
    try { var p = new URL(u); return p.protocol === 'https:' && !p.username && !p.password ? p.href : null; } catch (_) { return null; }
  }

  function httpError(r) {
    return r.text().catch(function () { return ''; }).then(function (t) {
      var e = new Error(clip(t, 300) || ('HTTP ' + r.status));
      e.status = r.status;
      throw e;
    });
  }

  function getJSON(path) {
    var ctl = window.AbortController ? new AbortController() : null;
    var timer = ctl ? setTimeout(function () { ctl.abort(); }, FETCH_TIMEOUT_MS) : null;
    return fetch(path, { cache: 'no-store', credentials: 'same-origin', signal: ctl ? ctl.signal : undefined })
      .then(function (r) { return r.ok ? r.json() : httpError(r); })
      .then(function (d) { if (timer) clearTimeout(timer); return d; },
        function (e) { if (timer) clearTimeout(timer); throw e; });
  }

  // Every local write carries the JSON content type and the X-Hdeck-Local
  // marker the server requires; neither can be set by a cross-site form.
  function postJSON(path, body) {
    return fetch(path, {
      method: 'POST', cache: 'no-store', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-Hdeck-Local': '1' },
      body: JSON.stringify(body)
    }).then(function (r) { return r.ok ? r.json() : httpError(r); });
  }

  function isOfflineError(e) {
    return !e || e.status == null || e.status === 502 || e.status === 503 || e.status === 504;
  }

  function panel(title, right, kids, cls) {
    var head = [el('span', { class: 'sigil', text: '§' }), ' ', el('h2', { class: 'title-text', text: title })];
    if (right) head.push(el('div', { class: 'right' }, [right]));
    return el('section', { class: 'panel' + (cls ? ' ' + cls : ''), 'data-vim-section': '' }, [
      el('div', { class: 'panel-head' }, head),
      el('div', { class: 'panel-body' }, kids)
    ]);
  }

  // ---------- network state ----------

  function normalizeNet(d) {
    d = d || {};
    var mode = MODES[d.mode] ? d.mode : 'local';
    return {
      mode: mode,
      share: !!d.share,
      hostname: str(d.hostname),
      localID: str(d.local_id), tailnet: str(d.local_tailnet),
      candidates: list(d.candidates), phone: str(d.phone), reader: str(d.reader), target: str(d.target),
      state: str(d.state) || 'ready',
      url: str(d.url),
      login_url: str(d.login_url),
      error: str(d.error),
      helper: d.helper !== false, custom_available: !!d.custom_available,
      host_id: str(d.host_id),
      name: str(d.name),
      onboarding: !!d.onboarding,
      peers: list(d.peers).filter(function (p) { return p && str(p.id); }).map(function (p) {
        return { id: str(p.id), name: str(p.name) || str(p.url) || str(p.id), url: str(p.url) };
      })
    };
  }

  function remoteEnabled() { return !!net && (net.mode === 'system' || usesHelper(net.mode)); }

  // hostList: this computer first, then each connected peer (none in local mode).
  function hostList() {
    if (!net) return [];
    var out = [];
    if (net.host_id) out.push({ id: net.host_id, name: net.name || 'this computer', self: true });
    if (remoteEnabled()) {
      net.peers.forEach(function (p) {
        if (p.id !== net.host_id) out.push({ id: p.id, name: p.name, url: p.url, self: false });
      });
    }
    return out;
  }

  function setNet(d) {
    var prevState = net ? net.state : '';
    var prevHosts = hostList().map(function (h) { return h.id; }).join(',');
    var updated = normalizeNet(d);
    if (net && netDraft && net.mode === 'builtin-devices' &&
        (net.localID !== updated.localID || net.tailnet !== updated.tailnet)) netDraft = null;
    net = updated;
    netError = '';
    var ids = hostList().map(function (h) { return h.id; });
    // Forget hosts that are no longer connected, including their drafts.
    Object.keys(hosts).forEach(function (id) {
      if (ids.indexOf(id) >= 0) return;
      delete hosts[id];
      var prefix = encodeURIComponent(id) + '/';
      [details, drafts, inflight, notices, busy].forEach(function (cache) {
        Object.keys(cache).forEach(function (k) { if (k.indexOf(prefix) === 0) delete cache[k]; });
      });
      if (openKey && openKey.indexOf(prefix) === 0) openKey = null;
    });
    if (filters.host && ids.indexOf(filters.host) < 0) { filters.host = ''; saveFilters(); }
    scheduleNetPoll();
    if (active && (ids.join(',') !== prevHosts || (prevState !== 'ready' && net.state === 'ready'))) refreshInboxes();
  }

  function loadNetwork() {
    return getJSON('/api/local/network').then(function (d) {
      var first = !available;
      available = true;
      setNet(d);
      if (first) document.dispatchEvent(new Event('hd:hosts-available'));
      changed();
    }).catch(function (e) {
      // 404 (or any refusal) means this client is not the local desktop: the
      // feature stays hidden. A network failure only matters once we know the
      // feature exists; then the view says the dashboard is unreachable.
      if (available) { netError = e && e.message ? e.message : 'unreachable'; changed(); }
    });
  }

  function scheduleNetPoll() {
    clearTimeout(netTimer);
    if (!net || !(net.state === 'starting' || net.state === 'login')) return;
    if (!active && !net.onboarding) return;
    netTimer = setTimeout(function () {
      if (document.visibilityState === 'hidden') { scheduleNetPoll(); return; }
      loadNetwork();
    }, STARTING_POLL_MS);
  }

  // ---------- host inboxes ----------

  function normalizeInbox(hid, d) {
    var reports = list(d.reports).filter(function (r) { return r && str(r.project) && str(r.run); }).map(function (r) {
      return {
        type: 'report', host: hid, project: str(r.project), id: str(r.run),
        title: str(r.title) || str(r.run), when: str(r.created), harness: str(r.harness),
        status: str(r.status), verdict: str(r.verdict), asks: num(r.open_asks)
      };
    });
    var alerts = list(d.alerts).filter(function (a) { return a && str(a.project) && str(a.id); }).map(function (a) {
      var state = str(a.state);
      return {
        type: 'alert', host: hid, project: str(a.project), id: str(a.id),
        title: str(a.title) || str(a.id), when: str(a.updated),
        state: state === 'acked' || state === 'resolved' ? state : 'open',
        severity: /^(critical|warning|info)$/.test(str(a.severity)) ? str(a.severity) : 'warning',
        count: num(a.count), pending: num(a.pending)
      };
    });
    return { reports: reports, alerts: alerts, name: str(d.name) };
  }

  function refreshHost(h) {
    var s = hosts[h.id] || (hosts[h.id] = { status: 'loading', error: '', reports: [], alerts: [], loadedAt: 0, gen: 0 });
    var gen = ++s.gen;
    if (s.status !== 'ok') s.status = 'loading';
    s.refreshing = true;
    return getJSON(hostPath(h.id) + '/inbox').then(function (d) {
      if (hosts[h.id] !== s || s.gen !== gen) return;
      s.refreshing = false;
      d = d || {};
      // The answer must come from the host we asked: a different identity
      // behind the same address is shown as an error, never merged in.
      if (str(d.host_id) !== h.id) {
        s.status = 'error';
        s.error = 'this address now answers as a different host. remove it and add it again if that is expected.';
        s.reports = []; s.alerts = [];
        return;
      }
      var n = normalizeInbox(h.id, d);
      s.reports = n.reports; s.alerts = n.alerts; s.remoteName = n.name;
      s.status = 'ok'; s.error = ''; s.loadedAt = Date.now();
    }).catch(function (e) {
      if (hosts[h.id] !== s || s.gen !== gen) return;
      s.refreshing = false;
      // Keep the last good list on screen (marked stale) when a host drops.
      s.status = isOfflineError(e) ? 'offline' : 'error';
      s.error = e && e.name === 'AbortError' ? 'timed out' : (e && e.message ? e.message : 'unreachable');
    }).then(function () { if (hosts[h.id] === s && s.gen === gen) changed(); });
  }

  function refreshInboxes() {
    if (!available || !net) return;
    var hs = hostList();
    hs.forEach(refreshHost);
    changed();
    schedulePoll();
  }

  function schedulePoll() {
    clearTimeout(pollTimer);
    if (!active) return;
    pollTimer = setTimeout(function () {
      if (document.visibilityState !== 'hidden' && online()) { loadNetwork(); refreshInboxes(); }
      else schedulePoll();
    }, POLL_MS);
  }

  function hostName(hid) {
    var h = hostList().find(function (x) { return x.id === hid; });
    return h ? h.name : hid;
  }

  // needsYou: an open question or an open alert. quiet: nothing to do.
  function needsYou(it) { return it.type === 'report' ? it.asks > 0 : it.state === 'open'; }
  function isQuiet(it) {
    return it.type === 'report' ? (it.asks === 0 && it.status !== 'awaiting-review') : it.state === 'resolved';
  }

  function allItems() {
    var out = [];
    hostList().forEach(function (h) {
      var s = hosts[h.id];
      if (!s) return;
      out = out.concat(s.reports, s.alerts);
    });
    return out;
  }

  function filteredItems() {
    var items = allItems().filter(function (it) {
      if (filters.host && it.host !== filters.host) return false;
      if (filters.project && it.project !== filters.project) return false;
      return true;
    });
    var quiet = items.filter(isQuiet);
    var loud = filters.quiet ? items : items.filter(function (it) { return !isQuiet(it); });
    loud.sort(function (a, b) {
      var d = (needsYou(b) ? 1 : 0) - (needsYou(a) ? 1 : 0);
      if (d) return d;
      return str(b.when).localeCompare(str(a.when));
    });
    return { items: loud, quietCount: quiet.length };
  }

  function needsCount() {
    return allItems().filter(needsYou).length;
  }

  // ---------- detail ----------

  function findItem(k) {
    return allItems().find(function (it) { return itemKey(it.host, it.type, it.project, it.id) === k; });
  }

  function loadDetail(k, keepNotice) {
    var it = findItem(k);
    if (!it) return;
    var d = details[k] || (details[k] = { status: 'loading', data: null, error: '', gen: 0 });
    var gen = ++d.gen;
    d.status = 'loading';
    if (!keepNotice) notices[k] = null;
    paint();
    getJSON(detailPath(it)).then(function (res) {
      if (details[k] !== d || d.gen !== gen) return;
      res = res || {};
      if (!str(res.version) || str(res.host_id) !== it.host) throw new Error('the host answered with a different identity.');
      d.data = {
        host_id: str(res.host_id) || it.host,
        version: str(res.version),
        title: str(res.title) || it.title,
        text: str(res.text),
        state: str(res.state),
        notes: list(res.notes).filter(Boolean).map(function (n) {
          return { by: str(n.by), kind: str(n.kind), text: str(n.text), at: str(n.at) };
        }),
        questions: list(res.questions).filter(function (q) { return q && str(q.id); }).map(function (q) {
          return { id: str(q.id), prompt: str(q.prompt), mode: str(q.mode) || 'text', options: list(q.options).map(str).filter(Boolean) };
        })
      };
      d.status = 'ok'; d.error = '';
    }).catch(function (e) {
      if (details[k] !== d || d.gen !== gen) return;
      d.status = 'error';
      d.error = e && e.name === 'AbortError' ? 'timed out' : (e && e.message ? e.message : 'unreachable');
    }).then(function () { if (details[k] === d && d.gen === gen) paint(); });
  }

  function toggleDetail(k) {
    openKey = openKey === k ? null : k;
    if (openKey) loadDetail(openKey);
    else paint();
  }

  function setNotice(k, text, level) { notices[k] = text ? { text: text, level: level || 'warn' } : null; }

  function draftFor(k, block) {
    var id = k + '|' + block;
    return drafts[id] || (drafts[id] = { value: '', values: [], note: '' });
  }

  // write sends one confirmed action. A 409 means the item changed on the
  // host after it was shown: reload it and make the user confirm again.
  function write(k, payload, slotName, onDone) {
    var it = findItem(k), d = details[k];
    if (!it || !d || !d.data || d.status !== 'ok') return;
    if (!online()) { setNotice(k, 'you are offline — nothing was sent.'); paint(); return; }
    var hs = hosts[it.host];
    if (!hs || hs.status !== 'ok') { setNotice(k, hostName(it.host) + ' is offline — nothing was sent.'); paint(); return; }
    if (busy[k]) return;
    var slot = k + '|' + JSON.stringify([d.data.version, slotName, payload]);
    var body = { host_id: d.data.host_id, version: d.data.version, request_id: inflight[slot] || (inflight[slot] = newRequestID()) };
    Object.keys(payload).forEach(function (f) { body[f] = payload[f]; });
    busy[k] = true;
    setNotice(k, 'sending…', 'info');
    paint();
    postJSON(detailPath(it), body).then(function () {
      delete inflight[slot];
      busy[k] = false;
      if (onDone) onDone();
      setNotice(k, 'done — ' + hostName(it.host) + ' confirmed it.', 'ok');
      loadDetail(k, true);
      var h = hostList().find(function (x) { return x.id === it.host; });
      if (h) refreshHost(h);
    }).catch(function (e) {
      busy[k] = false;
      if (e && e.status === 409) {
        delete inflight[slot];
        setNotice(k, 'this changed on ' + hostName(it.host) + ' since you opened it. review the refreshed item and confirm again.');
        loadDetail(k, true);
        return;
      }
      if (isOfflineError(e)) {
        // Keep the request id: tapping again resends the same action, and the
        // host ignores it if the first attempt actually landed.
        setNotice(k, 'not confirmed (' + (e && e.message ? clip(e.message, 160) : 'network error') +
          '). it may have gone through; tap again to retry safely.');
      } else {
        delete inflight[slot];
        setNotice(k, 'not sent: ' + clip(e.message, 200));
      }
      paint();
    });
  }

  function submitAnswer(k, block) {
    var d = details[k];
    var q = d && d.data && d.data.questions.find(function (x) { return x.id === block; });
    if (!q) return;
    var dr = draftFor(k, block);
    var payload = { block: block, value: '' };
    if (q.mode === 'multi') {
      if (!dr.values.length) { setNotice(k, 'pick at least one option first.'); paint(); return; }
      payload.values = dr.values.slice();
    } else {
      payload.value = q.mode === 'text' ? dr.value.trim() : dr.value;
      if (!payload.value) { setNotice(k, q.mode === 'text' ? 'write an answer first.' : 'pick an option first.'); paint(); return; }
    }
    if (dr.note.trim()) payload.note = dr.note.trim();
    write(k, payload, 'answer:' + block, function () { delete drafts[k + '|' + block]; });
  }

  function alertAction(k, action) {
    if (action === 'note') {
      var dr = draftFor(k, 'note');
      var text = dr.value.trim();
      if (!text) { setNotice(k, 'write a note first.'); paint(); return; }
      write(k, { action: '', kind: 'comment', text: text }, 'note', function () { delete drafts[k + '|note']; });
      return;
    }
    if (!/^(ack|resolve|reopen)$/.test(action)) return;
    write(k, { action: action, kind: 'comment' }, action);
  }

  // ---------- network writes ----------

  function currentDraft() {
    return netDraft || { mode: net.mode, share: net.share, hostname: net.hostname, phone: net.phone, reader: net.reader, target: net.target };
  }

  function networkChanged(dr) {
    return dr.mode !== net.mode || !!dr.share !== net.share ||
      (usesHelper(dr.mode) && dr.hostname.trim() !== net.hostname) ||
      (dr.mode === 'builtin-devices' && (dr.phone !== net.phone || dr.reader !== net.reader || dr.target !== net.target));
  }

  function applyNetwork() {
    if (!net || netBusy) return;
    var dr = currentDraft();
    var body = { mode: dr.mode, share: dr.mode === 'local' ? false : !!dr.share, hostname: dr.hostname.trim().toLowerCase() };
    if (usesHelper(body.mode) && !DNS_LABEL.test(body.hostname)) {
      netNotice = { text: 'device name: lowercase letters, digits and hyphens, up to 63 characters, not starting or ending with a hyphen.', level: 'warn' };
      paint(); focusControl('hx-hostname'); return;
    }
    if (!usesHelper(body.mode)) body.hostname = net.hostname;
    if (body.mode === 'local' && net.mode !== 'local' &&
      !window.confirm('Switch to this computer only? Other hosts will no longer appear here, and this computer stops sharing its inbox.')) return;
    if (body.mode === 'custom' && !window.confirm('Restore the full dashboard on the configured network? Devices allowed by config.json can use all dashboard features.')) return;
    if (body.mode === 'builtin-devices') {
      if (net.mode === body.mode && (net.state === 'error' || net.state === 'ready') && !networkChanged(dr)) {
        netPost({ retry_devices: true }, 'reconnecting saved devices.');
        return;
      }
      if (net.mode === body.mode && net.state === 'ready' && (dr.target || (dr.share && (dr.phone || dr.reader)))) {
        body.self_id = net.localID;
        body.tailnet = net.tailnet;
        body.phone = dr.share ? dr.phone : '';
        body.reader = dr.share ? dr.reader : '';
        body.target = dr.target;
      }
      if (!window.confirm('Replace device access? Verify these IDs independently. Incoming devices can read and answer items. Only the phone can register for push. HTTPS can publish this host name.\nPhone: ' + (body.phone || 'none') + '\nDesktop: ' + (body.reader || 'none') + '\nOutbound: ' + (body.target || 'none'))) return;
    } else if (body.mode !== 'custom' && body.share && (net.state === 'error' || !(net.share && net.mode === body.mode)) &&
      !window.confirm('Share this computer’s inbox? Other personal devices signed in as you can read and answer reports and alerts. HTTPS certificates can make this device name public.')) return;
    netPost(body, 'saved.');
  }

  function netPost(body, okText) {
    if (!online()) { netNotice = { text: 'you are offline — nothing was changed.', level: 'warn' }; paint(); return; }
    netBusy = true; netNotice = { text: 'applying…', level: 'info' }; paint();
    postJSON('/api/local/network', body).then(function (d) {
      netBusy = false; netDraft = null;
      setNet(d);
      netNotice = okText ? { text: okText, level: 'ok' } : null;
      changed();
    }).catch(function (e) {
      netBusy = false;
      netNotice = { text: 'not changed: ' + clip(e.message, 200), level: 'warn' };
      changed();
    });
  }

  function addPeer() {
    if (peerBusy) return;
    var raw = peerDraft.trim();
    var u;
    try { u = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(raw) ? raw : 'https://' + raw); } catch (_) { u = null; }
    if (!u || u.protocol !== 'https:' || u.username || u.password || (u.pathname && u.pathname !== '/') || u.search || u.hash ||
      u.hostname.indexOf('.') < 0) {
      peerNotice = { text: 'enter the other host’s https address, like https://studio.example.ts.net', level: 'warn' };
      paint(); focusControl('hx-peer-url'); return;
    }
    if (!online()) { peerNotice = { text: 'you are offline — nothing was changed.', level: 'warn' }; paint(); return; }
    peerBusy = true; peerNotice = { text: 'connecting…', level: 'info' }; paint();
    postJSON('/api/local/peers', { url: 'https://' + u.host }).then(function (d) {
      peerBusy = false; peerDraft = '';
      peerNotice = { text: 'added. it shows up in the inbox once it answers.', level: 'ok' };
      setNet(d); changed();
      if (active) refreshInboxes();
    }).catch(function (e) {
      peerBusy = false;
      peerNotice = { text: 'not added: ' + clip(e.message, 200), level: 'warn' };
      changed();
    });
  }

  function removePeer(id) {
    var p = net && net.peers.find(function (x) { return x.id === id; });
    if (!p || peerBusy) return;
    if (!window.confirm('Forget ' + p.name + '? Its inbox disappears from this view. You can add it again later.')) return;
    if (!online()) { peerNotice = { text: 'you are offline — nothing was changed.', level: 'warn' }; paint(); return; }
    peerBusy = true; paint();
    postJSON('/api/local/peers', { remove: id }).then(function (d) {
      peerBusy = false; peerNotice = { text: 'forgot ' + p.name + '.', level: 'ok' };
      setNet(d); changed();
    }).catch(function (e) {
      peerBusy = false; peerNotice = { text: 'not removed: ' + clip(e.message, 200), level: 'warn' }; changed();
    });
  }

  // ---------- rendering ----------

  function noticeNode(n, cls) {
    return el('div', {
      class: 'hx-notice ' + (cls || '') + (n ? ' ' + n.level : ''), role: 'status', 'aria-live': 'polite',
      hidden: n ? null : 'hidden', text: n ? n.text : ''
    });
  }

  // el() sets every attribute it's given; drop null ones first.
  function attrs(o) {
    Object.keys(o).forEach(function (k) { if (o[k] == null || o[k] === false) delete o[k]; });
    return o;
  }
  function E(tag, a, kids) { return el(tag, attrs(a || {}), kids); }

  function stateLine() {
    if (!net) return null;
    var kids = [];
    var st = net.state;
    if (net.mode === 'local') {
      kids.push(E('span', { class: 'hx-dot local' }), ' ', E('span', { text: 'this computer only — no network.' }));
    } else if (st === 'ready') {
      kids.push(E('span', { class: 'hx-dot ok' }), ' ', E('span', { text: 'connected' + (net.url ? ' as ' : '.') }));
      if (net.url) kids.push(E('code', { class: 'hx-url', text: net.url }));
      kids.push(E('span', { class: 'hx-share', text: net.mode === 'custom' ? ' · full dashboard' : net.share ? ' · sharing this inbox' : ' · not sharing this inbox' }));
    } else if (st === 'starting') {
      kids.push(E('span', { class: 'hx-dot busy' }), ' ', E('span', { text: 'starting the private network…' }));
    } else if (st === 'login') {
      kids.push(E('span', { class: 'hx-dot warn' }), ' ', E('span', { text: 'sign in to finish joining your private network. ' }));
      var href = safeHTTPS(net.login_url);
      if (href) kids.push(E('a', { class: 'hx-login', href: href, target: '_blank', rel: 'noopener noreferrer', text: 'sign in ↗' }));
    } else {
      kids.push(E('span', { class: 'hx-dot err' }), ' ', E('span', { text: 'network problem: ' + (clip(net.error, 300) || 'unknown error') }));
    }
    return E('div', { class: 'hx-state', role: 'status' }, kids);
  }

  function offlineBanner() {
    if (!online()) {
      return E('div', { class: 'hx-banner warn', role: 'status' }, [
        E('b', { text: 'you are offline.' }), ' showing what was last loaded. answers and actions are paused until you reconnect — nothing is queued.'
      ]);
    }
    if (netError) {
      return E('div', { class: 'hx-banner warn', role: 'status' }, [
        E('b', { text: 'can’t reach harness-deck.' }), ' ' + clip(netError, 200) + ' ',
        E('button', { type: 'button', class: 'al-btn', data: { hxAction: 'reload-net' } }, ['retry'])
      ]);
    }
    return null;
  }

  function onboardingPanel() {
    if (!net || !net.onboarding) return null;
    function choice(mode, title, body) {
      return E('button', { type: 'button', class: 'hx-choice', data: { hxAction: 'choose', mode: mode } }, [
        E('span', { class: 'hx-choice-title', text: title }),
        E('span', { class: 'hx-choice-body', text: body })
      ]);
    }
    return panel('new: hosts', null, [
      E('p', { class: 'hx-lede', text: 'See every computer’s reports and alerts in one inbox, and answer them from here. Pick how this computer connects — you can change it any time.' }),
      E('div', { class: 'hx-choices' }, [
        choice('local', 'Keep this computer only', MODES.local.hint),
        choice('builtin', 'Built-in private network', MODES.builtin.hint),
        choice('builtin-devices', 'Selected devices', MODES['builtin-devices'].hint),
        choice('system', 'Use my Tailscale', MODES.system.hint)
      ]),
      E('div', { class: 'hx-row-actions' }, [
        E('button', { type: 'button', class: 'al-btn', data: { hxAction: 'dismiss' } }, ['not now'])
      ])
    ], 'hx-onboard');
  }

  function hostStrip() {
    var hs = hostList();
    if (!hs.length) return null;
    var chips = hs.map(function (h) {
      var s = hosts[h.id] || { status: 'idle', reports: [], alerts: [] };
      var n = s.reports.concat(s.alerts).filter(needsYou).length;
      var status = s.status === 'ok' ? (s.refreshing ? 'refreshing' : 'online') : s.status === 'idle' ? 'not loaded' : s.status;
      var sel = filters.host === h.id;
      return E('button', {
        type: 'button', class: 'hx-host' + (sel ? ' active' : '') + ' st-' + s.status,
        'aria-pressed': String(sel), data: { hxAction: 'filter-host', host: h.id, focus: 'hx-host-' + h.id },
        title: s.error ? s.error : (s.loadedAt ? 'updated ' + ago(new Date(s.loadedAt).toISOString()) : '')
      }, [
        E('span', { class: 'hx-dot ' + (s.status === 'ok' ? 'ok' : s.status === 'loading' ? 'busy' : s.status === 'idle' ? 'local' : 'err') }),
        E('span', { class: 'hx-host-name', text: h.name }),
        h.self ? E('span', { class: 'hx-host-tag', text: 'this computer' }) : null,
        E('span', { class: 'hx-host-meta', text: status + (n ? ' · ' + n + (n === 1 ? ' needs you' : ' need you') : '') })
      ]);
    });
    var bar = E('div', { class: 'hx-hosts', role: 'group', 'aria-label': 'Hosts' }, chips);
    var problems = hs.map(function (h) {
      var s = hosts[h.id];
      if (!s || (s.status !== 'offline' && s.status !== 'error')) return null;
      return E('div', { class: 'hx-host-problem' }, [
        E('b', { text: h.name }),
        ' ' + (s.status === 'offline' ? 'is offline' : 'returned an error') + (s.error ? ': ' + clip(s.error, 200) : '') +
          (s.loadedAt ? ' — showing what it sent ' + ago(new Date(s.loadedAt).toISOString()) + '.' : '.') + ' ',
        E('button', { type: 'button', class: 'al-btn hx-small', data: { hxAction: 'retry-host', host: h.id } }, ['retry'])
      ]);
    }).filter(Boolean);
    return E('div', { class: 'hx-hosts-wrap' }, [bar].concat(problems));
  }

  function filterBar(quietCount) {
    var hs = hostList();
    var projects = {};
    allItems().forEach(function (it) { if (!filters.host || it.host === filters.host) projects[it.project] = true; });
    var hostSel = E('select', { class: 'hx-select', id: 'hx-filter-host', data: { hxFilter: 'host', focus: 'hx-filter-host' } },
      [E('option', { value: '', text: 'all hosts' })].concat(hs.map(function (h) { return E('option', { value: h.id, text: h.name }); })));
    hostSel.value = filters.host;
    var projSel = E('select', { class: 'hx-select', id: 'hx-filter-project', data: { hxFilter: 'project', focus: 'hx-filter-project' } },
      [E('option', { value: '', text: 'all projects' })].concat(Object.keys(projects).sort().map(function (p) { return E('option', { value: p, text: p }); })));
    if (filters.project && !projects[filters.project]) projSel.appendChild(E('option', { value: filters.project, text: filters.project }));
    projSel.value = filters.project;
    var quiet = E('input', { type: 'checkbox', id: 'hx-filter-quiet', data: { hxFilter: 'quiet', focus: 'hx-filter-quiet' } });
    quiet.checked = filters.quiet;
    return E('div', { class: 'hx-filters' }, [
      E('label', { class: 'hx-field', for: 'hx-filter-host' }, [E('span', { text: 'host' }), hostSel]),
      E('label', { class: 'hx-field', for: 'hx-filter-project' }, [E('span', { text: 'project' }), projSel]),
      E('label', { class: 'hx-check', for: 'hx-filter-quiet' }, [quiet, ' show quiet (' + quietCount + ')']),
      E('button', { type: 'button', class: 'al-btn hx-small', data: { hxAction: 'refresh', focus: 'hx-refresh' }, 'aria-label': 'Refresh every host' }, ['↻ refresh'])
    ]);
  }

  function itemRow(it) {
    var k = itemKey(it.host, it.type, it.project, it.id);
    var open = openKey === k;
    var detailId = 'hx-detail-' + k.replace(/[^A-Za-z0-9_-]/g, '_');
    var meta = [];
    var badge;
    if (it.type === 'report') {
      badge = E('span', { class: 'hx-type report', text: 'report' });
      if (it.asks) meta.push(E('span', { class: 'asks', text: it.asks + ' open' }));
      else if (it.status) meta.push(E('span', { class: 'hx-status', text: it.status }));
      if (it.verdict) meta.push(E('span', { class: 'hx-status', text: it.verdict }));
    } else {
      badge = E('span', { class: 'al-sev ' + it.severity, text: it.severity });
      meta.push(E('span', { class: 'al-state ' + it.state, text: it.state }));
      if (it.count > 1) meta.push(E('span', { class: 'al-count', text: '×' + it.count }));
      if (it.pending) meta.push(E('span', { class: 'al-pending', text: it.pending + ' waiting' }));
    }
    var s = hosts[it.host];
    var stale = s && s.status !== 'ok';
    var row = E('button', {
      type: 'button', class: 'hx-row' + (needsYou(it) ? ' needs' : '') + (isQuiet(it) ? ' quiet' : '') + (stale ? ' stale' : ''),
      'aria-expanded': String(open), 'aria-controls': open ? detailId : null,
      data: { hxAction: 'toggle', key: k, focus: 'hx-row-' + k }
    }, [
      badge,
      E('span', { class: 'hx-main' }, [
        E('span', { class: 'hx-title', text: it.title }),
        E('span', { class: 'hx-sub' }, [
          E('span', { class: 'hx-hostname', text: hostName(it.host) }), ' · ',
          E('span', { class: 'al-project', text: it.project }),
          it.harness ? ' · ' + it.harness : null
        ])
      ]),
      E('span', { class: 'hx-aside' }, meta.concat([E('span', { class: 'hx-when', text: ago(it.when) })]))
    ]);
    var kids = [row];
    if (open) kids.push(detailNode(it, k, detailId));
    return E('div', { class: 'hx-item' + (open ? ' open' : ''), data: { key: k } }, kids);
  }

  function radio(name, value, checked, label, focus) {
    var r = E('input', { type: 'radio', name: name, value: value, data: { focus: focus } });
    r.checked = checked;
    return E('label', { class: 'hx-opt' }, [r, ' ', E('span', { text: label })]);
  }

  function questionNode(k, q, disabled) {
    var dr = draftFor(k, q.id);
    var name = 'hx-q-' + k + '-' + q.id;
    var fid = 'hxq-' + k + '|' + q.id;
    var controls = [];
    var opts = q.options;
    if (q.mode === 'yesno' && !opts.length) opts = ['yes', 'no'];
    if (q.mode === 'approval' && !opts.length) opts = ['approved', 'changes-requested'];
    if (q.mode === 'text') {
      var ta = E('textarea', { class: 'al-input hx-answer', rows: '3', 'aria-label': 'answer: ' + clip(q.prompt, 80),
        data: { hxDraft: 'value', key: k, block: q.id, focus: fid + '|v' } });
      ta.value = dr.value;
      controls.push(ta);
    } else if (q.mode === 'multi') {
      controls = opts.map(function (o, i) {
        var cb = E('input', { type: 'checkbox', value: o, data: { hxDraft: 'values', key: k, block: q.id, focus: fid + '|m' + i } });
        cb.checked = dr.values.indexOf(o) >= 0;
        return E('label', { class: 'hx-opt' }, [cb, ' ', E('span', { text: o })]);
      });
    } else {
      controls = opts.map(function (o, i) {
        var r = E('input', { type: 'radio', name: name, value: o, data: { hxDraft: 'value', key: k, block: q.id, focus: fid + '|r' + i } });
        r.checked = dr.value === o;
        return E('label', { class: 'hx-opt' }, [r, ' ', E('span', { text: o })]);
      });
    }
    var note = null;
    if (q.mode !== 'text') {
      note = E('input', { type: 'text', class: 'al-input hx-note', placeholder: 'note (optional)', 'aria-label': 'note for ' + clip(q.prompt, 80),
        data: { hxDraft: 'note', key: k, block: q.id, focus: fid + '|n' } });
      note.value = dr.note;
    }
    var send = E('button', { type: 'button', class: 'al-send-btn', disabled: disabled ? 'disabled' : null,
      data: { hxAction: 'answer', key: k, block: q.id, focus: fid + '|s' } }, ['send answer']);
    return E('fieldset', { class: 'hx-q', disabled: disabled ? 'disabled' : null }, [
      E('legend', { class: 'hx-prompt', text: q.prompt || q.id }),
      E('div', { class: 'hx-opts' + (q.mode === 'text' ? ' text' : '') }, controls),
      note,
      E('div', { class: 'hx-row-actions' }, [send])
    ]);
  }

  function detailNode(it, k, domId) {
    var d = details[k];
    var kids = [];
    var hs = hosts[it.host];
    var blocked = !online() || !hs || hs.status !== 'ok' || !d || d.status !== 'ok' || !!busy[k];
    if (!d || d.status === 'loading' && !d.data) {
      kids.push(E('div', { class: 'empty hx-loading', text: 'loading from ' + hostName(it.host) + '…' }));
    } else if (d.status === 'error' && !d.data) {
      kids.push(E('div', { class: 'hx-banner warn' }, [
        'couldn’t load this from ' + hostName(it.host) + ': ' + clip(d.error, 200) + ' ',
        E('button', { type: 'button', class: 'al-btn hx-small', data: { hxAction: 'reload-detail', key: k } }, ['retry'])
      ]));
    } else {
      var data = d.data;
      if (d.status === 'error') kids.push(E('div', { class: 'hx-banner warn', text: 'couldn’t refresh: ' + clip(d.error, 200) + ' — showing the last copy.' }));
      if (it.type === 'report' && hostList().some(function (h) { return h.self && h.id === it.host; })) {
        kids.push(E('div', { class: 'hx-open-full' }, [
          E('a', { href: '/r/' + encodeURIComponent(it.project) + '/' + encodeURIComponent(it.id), text: 'open the full report →' })
        ]));
      }
      if (data.text) kids.push(E('div', { class: 'hx-text', tabindex: '0', 'aria-label': 'content of ' + clip(data.title, 80), text: data.text }));
      if (it.type === 'report') {
        if (data.questions.length) {
          kids.push(E('div', { class: 'hx-questions' }, data.questions.map(function (q) { return questionNode(k, q, blocked); })));
        } else {
          kids.push(E('div', { class: 'hx-muted', text: 'nothing left to answer here.' }));
        }
      } else {
        var notes = data.notes;
        if (notes.length) {
          var shown = notes.slice(-10);
          kids.push(E('div', { class: 'al-thread' }, (notes.length > shown.length ? [E('div', { class: 'al-more', text: (notes.length - shown.length) + ' earlier notes' })] : [])
            .concat(shown.map(function (n) {
              return E('div', { class: 'al-note' }, [
                E('span', { class: 'al-note-by', text: n.by || '?' }),
                E('span', { class: 'al-note-at', text: ago(n.at) }),
                E('div', { class: 'al-note-text', text: n.text })
              ]);
            }))));
        }
        var state = data.state || it.state;
        var acts = [];
        if (state === 'open') acts.push(E('button', { type: 'button', class: 'al-btn', disabled: blocked ? 'disabled' : null, data: { hxAction: 'alert', act: 'ack', key: k, focus: 'hxa-' + k + '|ack' } }, ['ack']));
        if (state !== 'resolved') acts.push(E('button', { type: 'button', class: 'al-btn', disabled: blocked ? 'disabled' : null, data: { hxAction: 'alert', act: 'resolve', key: k, focus: 'hxa-' + k + '|resolve' } }, ['resolve']));
        else acts.push(E('button', { type: 'button', class: 'al-btn', disabled: blocked ? 'disabled' : null, data: { hxAction: 'alert', act: 'reopen', key: k, focus: 'hxa-' + k + '|reopen' } }, ['reopen']));
        kids.push(E('div', { class: 'al-actions' }, acts));
        var dr = draftFor(k, 'note');
        var ta = E('textarea', { class: 'al-input', rows: '2', placeholder: 'add a note…', 'aria-label': 'note on ' + clip(data.title, 80),
          data: { hxDraft: 'value', key: k, block: 'note', focus: 'hxa-' + k + '|note' } });
        ta.value = dr.value;
        kids.push(ta);
        kids.push(E('div', { class: 'hx-row-actions' }, [
          E('button', { type: 'button', class: 'al-send-btn', disabled: blocked ? 'disabled' : null, data: { hxAction: 'alert', act: 'note', key: k, focus: 'hxa-' + k + '|send' } }, ['add note'])
        ]));
      }
    }
    kids.push(noticeNode(notices[k]));
    return E('div', { class: 'hx-detail', id: domId, role: 'region', 'aria-label': it.title + ' on ' + hostName(it.host) }, kids);
  }

  function inboxPanel() {
    var hs = hostList();
    if (!hs.length) {
      return panel('all hosts', null, [E('div', { class: 'empty' }, [
        'this computer has no host id yet. ', E('b', { text: 'restart harness-deck' }), ' and reload this page.'
      ])]);
    }
    var f = filteredItems();
    var loading = hs.some(function (h) { return !hosts[h.id] || hosts[h.id].status === 'loading'; });
    var body;
    if (f.items.length) body = f.items.map(itemRow);
    else if (loading) body = [E('div', { class: 'empty', text: 'loading inboxes…' })];
    else body = [E('div', { class: 'empty' }, [E('b', { text: 'nothing needs you.' }), E('br'),
      f.quietCount ? f.quietCount + ' quiet item' + (f.quietCount === 1 ? ' is' : 's are') + ' hidden — tick “show quiet” to see them.' : 'no host has reports or alerts waiting.'])];
    var n = f.items.filter(needsYou).length;
    var right = n ? E('span', { class: 'pill warn', text: n + (n === 1 ? ' needs you' : ' need you') }) : null;
    return panel('all hosts', right, [filterBar(f.quietCount), E('div', { class: 'hx-list' }, body)]);
  }

  function connectionPanel() {
    var dr = currentDraft();
    var open = connOpen != null ? connOpen : (net.onboarding || (net.mode !== 'local' && net.state !== 'ready') || !!netDraft);
    var modes = ['local', 'builtin', 'builtin-devices', 'system'];
    if (net.custom_available || net.mode === 'custom') modes.push('custom');
    var opts = modes.map(function (m) {
      var r = E('input', { type: 'radio', name: 'hx-mode', value: m, data: { hxNet: 'mode', focus: 'hx-mode-' + m } });
      r.checked = dr.mode === m;
      return E('label', { class: 'hx-mode' + (dr.mode === m ? ' selected' : '') }, [
        r, E('span', { class: 'hx-mode-text' }, [
          E('span', { class: 'hx-mode-title', text: MODES[m].label + (net.mode === m ? ' (current)' : '') }),
          E('span', { class: 'hx-mode-hint', text: MODES[m].hint })
        ])
      ]);
    });
    var form = [E('fieldset', { class: 'hx-modes', disabled: netBusy ? 'disabled' : null }, [E('legend', { class: 'sr-only', text: 'How this computer connects' })].concat(opts))];
    if (usesHelper(dr.mode)) {
      var hn = E('input', { type: 'text', class: 'al-input hx-hostname-input', id: 'hx-hostname', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false',
        maxlength: '63', placeholder: 'e.g. studio', data: { hxNet: 'hostname', focus: 'hx-hostname' } });
      hn.value = dr.hostname;
      form.push(E('label', { class: 'hx-field wide', for: 'hx-hostname' }, [E('span', { text: 'device name on the private network' }), hn]));
      if (!net.helper) form.push(E('div', { class: 'hx-muted', text: 'install the full Harness Deck package to use built-in Tailscale. You can also use this computer’s Tailscale.' }));
    }
    if (dr.mode === 'system' || usesHelper(dr.mode)) {
      var sh = E('input', { type: 'checkbox', id: 'hx-share', data: { hxNet: 'share', focus: 'hx-share' } });
      sh.checked = !!dr.share;
      form.push(E('label', { class: 'hx-check', for: 'hx-share' }, [sh, ' share this computer’s inbox with my other hosts']));
      form.push(E('div', { class: 'hx-muted', text: dr.share ? 'your other hosts can read this inbox and answer its questions and alerts. they can’t run commands or delete anything.' : 'other hosts can’t see this computer. you can still see theirs.' }));
    }
    if (dr.mode === 'builtin-devices') {
      if (net.mode === dr.mode && net.state === 'ready') {
        form.push(E('p', { class: 'hx-muted', text: 'Verify this host ID on its own console: ' + net.localID + ' · ' + net.tailnet }));
        if (net.candidates.length >= 50) form.push(E('p', { class: 'hx-muted', text: 'Showing the first 50 devices. Use hdeck network set builtin-devices with a verified ID for other devices.' }));
        function deviceChoice(key, label) {
          var select = E('select', { class: 'al-input', data: { hxDevice: key, focus: 'hx-' + key } }, [E('option', { value: '', text: 'None' })]);
          net.candidates.forEach(function (d) {
            select.appendChild(E('option', { value: d.id, text: d.name + ' · ' + d.ip + ' · ' + d.id }));
          });
          if (dr[key] && !net.candidates.some(function (d) { return d.id === dr[key]; })) {
            select.appendChild(E('option', { value: dr[key], text: 'Unavailable · ' + dr[key] }));
          }
          select.value = dr[key] || '';
          form.push(E('label', { class: 'hx-field wide' }, [E('span', { text: label }), select]));
        }
        if (dr.share) {
          deviceChoice('phone', 'iPhone · inbox and notifications');
          deviceChoice('reader', 'Incoming desktop · read and answer');
        }
        deviceChoice('target', 'Outgoing connection · host to add');
      } else form.push(E('p', { class: 'hx-muted', text: 'Apply to start without grants, then verify each device here.' }));
    }
    var dirty = !!netDraft && networkChanged(dr);
    form.push(E('div', { class: 'hx-row-actions' }, [
      E('button', { type: 'button', class: 'al-send-btn', disabled: ((!dirty && net.state !== 'error') || netBusy || (usesHelper(dr.mode) && !net.helper)) ? 'disabled' : null, data: { hxAction: 'apply-net', focus: 'hx-apply' } }, [!dirty && net.state === 'error' ? 'retry' : 'apply']),
      dirty ? E('button', { type: 'button', class: 'al-btn', data: { hxAction: 'reset-net', focus: 'hx-reset' } }, ['cancel']) : null
    ]));
    if (net.mode === 'builtin-devices' && net.state === 'ready' && !dirty) {
      form.push(E('button', { type: 'button', class: 'al-btn', disabled: netBusy ? 'disabled' : null, data: { hxAction: 'refresh-devices', focus: 'hx-refresh-devices' } }, ['reconnect and refresh devices']));
    }
    form.push(noticeNode(netNotice));
    if (!usesHelper(net.mode)) {
      form.push(E('div', { class: 'hx-forget' }, [
        E('button', { type: 'button', class: 'al-btn hx-small hx-danger', disabled: netBusy ? 'disabled' : null, data: { hxAction: 'forget', focus: 'hx-forget' } }, ['forget built-in network identity…']),
        E('span', { class: 'hx-muted', text: ' removes the device identity the built-in network created. you’d sign in again to reuse it.' })
      ]));
    }

    // Peers.
    var peerKids = [];
    if (!remoteEnabled()) {
      peerKids.push(E('div', { class: 'hx-muted', text: 'choose a Tailscale mode to connect to other hosts.' }));
    }
    if (net.peers.length) {
      peerKids.push(E('ul', { class: 'hx-peers' }, net.peers.map(function (p) {
        return E('li', { class: 'hx-peer' }, [
          E('span', { class: 'hx-peer-name', text: p.name }),
          p.url ? E('code', { class: 'hx-url', text: p.url }) : null,
          E('button', { type: 'button', class: 'al-btn hx-small', disabled: peerBusy ? 'disabled' : null, 'aria-label': 'Forget ' + p.name,
            data: { hxAction: 'remove-peer', peer: p.id, focus: 'hx-rm-' + p.id } }, ['forget'])
        ]);
      })));
    } else {
      peerKids.push(E('div', { class: 'hx-muted', text: 'no other hosts yet.' }));
    }
    var pu = E('input', { type: 'url', class: 'al-input', id: 'hx-peer-url', inputmode: 'url', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false',
      placeholder: 'https://studio.example.ts.net', data: { hxNet: 'peer', focus: 'hx-peer-url' } });
    pu.value = peerDraft;
    peerKids.push(E('form', { class: 'hx-add-peer', data: { hxForm: 'peer' } }, [
      E('label', { class: 'hx-field wide', for: 'hx-peer-url' }, [E('span', { text: 'add another host by its https address' }), pu]),
      E('button', { type: 'submit', class: 'al-send-btn', disabled: (peerBusy || !remoteEnabled()) ? 'disabled' : null, data: { focus: 'hx-add-peer' } }, ['add host'])
    ]));
    peerKids.push(noticeNode(peerNotice));

    var summary = E('summary', { data: { hxAction: 'conn-toggle', focus: 'hx-conn' } }, [
      E('span', { class: 'hx-sum-title', text: 'connection' }),
      E('span', { class: 'hx-sum-mode', text: ' · ' + MODES[net.mode].label })
    ]);
    var det = E('details', { class: 'hx-conn panel', open: open ? '' : null }, [
      summary,
      E('div', { class: 'panel-body' }, [stateLine(), E('div', { class: 'hx-form' }, form),
        E('h3', { class: 'hx-h3', text: 'other hosts' })].concat(peerKids))
    ]);
    return det;
  }

  function render() {
    if (!available || !net) return [E('div', { class: 'empty', text: 'loading hosts…' })];
    var out = [];
    var ob = offlineBanner(); if (ob) out.push(ob);
    var on = onboardingPanel(); if (on) out.push(on);
    var strip = hostStrip(); if (strip) out.push(strip);
    out.push(connectionPanel());
    out.push(inboxPanel());
    restoreFocusSoon();
    return out;
  }

  // paint repaints only this view, keeping focus and caret.
  function paint() {
    var root = document.getElementById('view-hosts');
    if (!root) return;
    captureFocus();
    root.replaceChildren.apply(root, render());
  }

  // changed: repaint our view; ask the core to redraw when its bits moved.
  function changed() {
    var sig = available + '|' + tabLabel() + '|' + (net && net.onboarding);
    if (sig !== lastCoreSig) {
      lastCoreSig = sig;
      document.dispatchEvent(new Event('hd:hosts-render'));
      return; // the core render rebuilds this view too
    }
    paint();
  }

  function captureFocus() {
    var a = document.activeElement;
    if (a && a.closest && a.closest('#view-hosts') && a.dataset && a.dataset.focus) {
      focusId = a.dataset.focus;
      focusSel = (typeof a.selectionStart === 'number') ? [a.selectionStart, a.selectionEnd] : null;
    }
  }

  function restoreFocusSoon() {
    if (!focusId) return;
    var id = focusId, sel = focusSel;
    setTimeout(function () {
      if (focusId !== id) return;
      var root = document.getElementById('view-hosts');
      if (!root || root.hidden) return;
      var node = Array.from(root.querySelectorAll('[data-focus]')).find(function (n) { return n.dataset.focus === id; });
      if (!node || node.disabled) return;
      if (document.activeElement !== node) node.focus({ preventScroll: true });
      if (sel && typeof node.setSelectionRange === 'function') { try { node.setSelectionRange(sel[0], sel[1]); } catch (_) {} }
    }, 0);
  }

  function focusControl(id) {
    focusId = id; focusSel = null;
    restoreFocusSoon();
  }

  function banner() {
    if (!available || !net || !net.onboarding) return null;
    return E('div', { class: 'hx-discover', role: 'note' }, [
      E('span', { class: 'hx-discover-badge', text: 'new' }),
      E('span', { class: 'hx-discover-text' }, [E('b', { text: 'hosts' }), ' — one inbox for every computer running harness-deck.']),
      E('button', { type: 'button', class: 'al-btn hx-small', data: { hxAction: 'go-hosts', focus: 'hx-discover-go' } }, ['set up hosts →']),
      E('button', { type: 'button', class: 'al-btn hx-small hx-ghost', data: { hxAction: 'dismiss', focus: 'hx-discover-dismiss' }, 'aria-label': 'Dismiss hosts introduction' }, ['not now'])
    ]);
  }

  function tabLabel() {
    if (!available) return '';
    if (net && net.onboarding) return 'hosts · new';
    var n = needsCount();
    return n ? 'hosts (' + n + ')' : 'hosts';
  }

  // ---------- events ----------

  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-hx-action]');
    if (!b) return;
    var act = b.dataset.hxAction;
    if (act === 'conn-toggle') {
      // <details> toggles itself after this event; remember the user's choice.
      var det = b.closest('details');
      connOpen = det ? !det.open : null;
      return;
    }
    e.preventDefault();
    if (b.disabled) return;
    switch (act) {
      case 'toggle': toggleDetail(b.dataset.key); break;
      case 'reload-detail': loadDetail(b.dataset.key); break;
      case 'answer': submitAnswer(b.dataset.key, b.dataset.block); break;
      case 'alert': alertAction(b.dataset.key, b.dataset.act); break;
      case 'filter-host':
        filters.host = filters.host === b.dataset.host ? '' : b.dataset.host;
        filters.project = '';
        saveFilters(); paint(); break;
      case 'retry-host':
        var h = hostList().find(function (x) { return x.id === b.dataset.host; });
        if (h) refreshHost(h);
        paint(); break;
      case 'refresh': loadNetwork(); refreshInboxes(); break;
      case 'reload-net': netError = ''; loadNetwork(); break;
      case 'refresh-devices': if (!networkChanged(currentDraft())) applyNetwork(); break;
      case 'apply-net': applyNetwork(); break;
      case 'reset-net': netDraft = null; netNotice = null; paint(); break;
      case 'choose':
        var mode = b.dataset.mode;
        if (mode === 'local') { netPost({ dismiss: true }, 'ok — this computer stays local. hosts is here whenever you want it.'); break; }
        netDraft = { mode: mode, share: false, hostname: net.hostname || '' };
        connOpen = true; netNotice = null;
        paint();
        focusControl(usesHelper(mode) ? 'hx-hostname' : 'hx-apply');
        var c = document.querySelector('#view-hosts .hx-conn');
        if (c && c.scrollIntoView) c.scrollIntoView({ block: 'nearest' });
        break;
      case 'dismiss': netPost({ dismiss: true }, ''); break;
      case 'go-hosts': document.dispatchEvent(new Event('hd:hosts-open')); break;
      case 'forget':
        if (!window.confirm('Forget the built-in network identity? This erases the local key. Remove the old device separately in Tailscale. You’ll need to sign in again to rejoin.')) break;
        netPost({ forget: true }, 'built-in network identity forgotten.');
        break;
      case 'remove-peer': removePeer(b.dataset.peer); break;
    }
  });

  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f.dataset || f.dataset.hxForm !== 'peer') return;
    e.preventDefault();
    addPeer();
  });

  document.addEventListener('input', function (e) {
    var t = e.target;
    if (!t.dataset) return;
    if (t.dataset.hxDraft === 'value' && t.type !== 'radio') draftFor(t.dataset.key, t.dataset.block).value = t.value;
    else if (t.dataset.hxDraft === 'note') draftFor(t.dataset.key, t.dataset.block).note = t.value;
    else if (t.dataset.hxNet === 'hostname') { netDraft = currentDraft(); netDraft.hostname = t.value; syncApply(); }
    else if (t.dataset.hxNet === 'peer') peerDraft = t.value;
  });

  // syncApply flips the apply button without a repaint so typing never
  // loses the caret.
  function syncApply() {
    var btn = document.querySelector('#view-hosts [data-hx-action="apply-net"]');
    if (!btn || !net) return;
    var dr = currentDraft();
    var dirty = networkChanged(dr);
    var refresh = document.querySelector('#view-hosts [data-hx-action="refresh-devices"]');
    if (refresh) refresh.disabled = dirty || netBusy;
    btn.disabled = (!dirty && net.state !== 'error') || netBusy || (usesHelper(dr.mode) && !net.helper);
  }

  document.addEventListener('change', function (e) {
    var t = e.target;
    if (!t.dataset) return;
    if (t.dataset.hxDraft === 'value' && t.type === 'radio') { draftFor(t.dataset.key, t.dataset.block).value = t.value; return; }
    if (t.dataset.hxDraft === 'values') {
      var dr = draftFor(t.dataset.key, t.dataset.block);
      dr.values = dr.values.filter(function (v) { return v !== t.value; });
      if (t.checked) dr.values.push(t.value);
      return;
    }
    if (t.dataset.hxDevice && ['phone', 'reader', 'target'].indexOf(t.dataset.hxDevice) >= 0) {
      netDraft = currentDraft(); netDraft[t.dataset.hxDevice] = t.value; syncApply(); return;
    }
    if (t.dataset.hxNet === 'mode') { netDraft = currentDraft(); netDraft.mode = t.value; netDraft.share = t.value === net.mode && net.share; netNotice = null; captureFocus(); paint(); return; }
    if (t.dataset.hxNet === 'share') { netDraft = currentDraft(); netDraft.share = t.checked; captureFocus(); paint(); return; }
    if (t.dataset.hxFilter) {
      if (t.dataset.hxFilter === 'quiet') filters.quiet = t.checked;
      else filters[t.dataset.hxFilter] = t.value;
      if (t.dataset.hxFilter === 'host') filters.project = '';
      saveFilters(); captureFocus(); paint();
    }
  });

  document.addEventListener('focusin', function (e) {
    var t = e.target;
    if (t.closest && t.closest('#view-hosts') && t.dataset && t.dataset.focus) {
      if (focusId !== t.dataset.focus) focusSel = null;
      focusId = t.dataset.focus;
    }
  });
  document.addEventListener('focusout', function (e) {
    var t = e.target;
    if (!(t.closest && t.closest('#view-hosts'))) return;
    if (typeof t.selectionStart === 'number' && t.dataset && t.dataset.focus === focusId) focusSel = [t.selectionStart, t.selectionEnd];
    // Focus moved somewhere real: stop restoring it. A repaint detaches the
    // node with no relatedTarget, which keeps the id for restoreFocusSoon.
    if (e.relatedTarget) focusId = null;
    else if (t.isConnected) setTimeout(function () { if (t.isConnected && document.activeElement !== t) focusId = null; }, 0);
  });

  // A live re-render detaches the focused field without a focusout, so keep
  // the caret position current as the user types or selects.
  function trackSel(e) {
    var t = e.target;
    if (t && t.dataset && t.dataset.focus && t.dataset.focus === focusId && typeof t.selectionStart === 'number' &&
      t.closest && t.closest('#view-hosts')) focusSel = [t.selectionStart, t.selectionEnd];
  }
  ['input', 'keyup', 'mouseup', 'select'].forEach(function (ev) { document.addEventListener(ev, trackSel); });

  window.addEventListener('online', function () {
    if (!available) { loadNetwork(); return; }
    loadNetwork();
    if (active) refreshInboxes(); else changed();
  });
  window.addEventListener('offline', function () { if (available) changed(); });
  document.addEventListener('visibilitychange', function () {
    if (document.visibilityState === 'visible' && active && available) { loadNetwork(); refreshInboxes(); }
  });

  // ---------- core hooks ----------

  // setActive is called by the core whenever the current view changes.
  function setActive(on) {
    var was = active;
    active = !!on;
    if (active && !was) { loadNetwork(); refreshInboxes(); }
    if (!active) { clearTimeout(pollTimer); }
    scheduleNetPoll();
  }

  // localChanged: the local server said its reports or alerts changed.
  function localChanged() {
    if (!active || !net) return;
    var self = hostList().find(function (h) { return h.self; });
    if (self) refreshHost(self);
  }

  loadNetwork();

  return {
    render: render,
    banner: banner,
    tabLabel: tabLabel,
    isAvailable: function () { return available; },
    setActive: setActive,
    localChanged: localChanged,
    reload: function () { loadNetwork(); if (active) refreshInboxes(); }
  };
})();
