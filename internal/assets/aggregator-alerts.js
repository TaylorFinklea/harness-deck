// aggregator-alerts.js — window.HDAlerts. Renders the Alerts view: what agents
// say needs the user, with ack / resolve / reopen and a note box whose
// "ask the agent to do this" toggle turns a note into an instruction (typed
// into a live herdr pane, handed to a configured fixer, or left in the
// alert's mailbox for the agent's next check).
//
// A separate IIFE like aggregator-backlog.js: the core calls render() from
// its view builder and setData() after each fetch; this module owns its own
// drafts and in-flight request ids and asks the core for a refresh by firing
// 'hd:alerts-refresh'. No innerHTML — HDDom.el only, so alert text written by
// an agent can never inject markup.
//
// Every user action carries a request id that is reused on retry, so a phone
// that timed out and tapped again never adds a note twice or starts a second
// fixer: the server ignores an id it has already applied.
window.HDAlerts = (function () {
  'use strict';

  var el = window.HDDom.el;
  var state = { alerts: [] };
  var drafts = {};   // alert key → { text, instr }
  var inflight = {}; // alert key + action → request id, kept until success
  var notices = {};  // alert key → { text, level }
  var focusKey = null;
  var params = new URLSearchParams(location.search);
  var linked = location.pathname === '/alerts' && params.has('project') && params.has('id');

  function akey(a) { return a.project + '/' + a.id; }

  function newRequestID() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID();
    return 'r' + Date.now().toString(36) + Math.random().toString(36).slice(2);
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

  function panel(title, right, kids) {
    var head = [el('span', { class: 'sigil', text: '§' }), ' ', el('h2', { class: 'title-text', text: title })];
    if (right) head.push(el('div', { class: 'right' }, [right]));
    return el('section', { class: 'panel', 'data-vim-section': '' }, [
      el('div', { class: 'panel-head' }, head),
      el('div', { class: 'panel-body' }, kids)
    ]);
  }

  // Only same-origin paths and http(s) URLs become links.
  function safeLink(href) {
    if (!href) return null;
    if (/^\/(?!\/)/.test(href) || /^https?:\/\//i.test(href)) return href;
    return null;
  }

  function noteRow(n) {
    return el('div', { class: 'al-note al-by-' + n.by + (n.kind === 'instruction' ? ' al-instr' : '') }, [
      el('span', { class: 'al-note-by', text: n.kind === 'instruction' ? 'you → agent' : (n.by === 'user' ? 'you' : n.by) }),
      el('span', { class: 'al-note-at', text: ago(n.at) }),
      el('div', { class: 'al-note-text', text: n.text })
    ]);
  }

  function fixerLine(a) {
    var f = a.fixer;
    if (!f) return null;
    var text;
    if (!f.finished) text = 'fixer ' + f.name + ' running since ' + ago(f.started);
    else if (f.error) text = 'fixer ' + f.name + ': ' + f.error;
    else text = 'fixer ' + f.name + ' exited ' + (f.exit != null ? f.exit : '?') + ' · ' + ago(f.finished);
    var kids = [el('span', { text: text })];
    if (f.log) {
      kids.push(' · ');
      kids.push(el('a', { href: '/api/alerts/' + encodeURIComponent(a.project) + '/' + encodeURIComponent(a.id) + '/log', target: '_blank', rel: 'noopener', text: 'log' }));
    }
    return el('div', { class: 'al-fixer' + (f.finished ? '' : ' running') }, kids);
  }

  function card(a) {
    var k = akey(a);
    var d = drafts[k] || { text: '', instr: false };
    var resolved = a.state === 'resolved';

    var head = el('div', { class: 'al-head' }, [
      el('span', { class: 'al-sev ' + a.severity, text: a.severity }),
      el('span', { class: 'al-title', text: a.title }),
      a.count > 1 ? el('span', { class: 'al-count', text: '×' + a.count }) : null
    ]);
    var meta = el('div', { class: 'al-meta' }, [
      el('span', { class: 'al-project', text: a.project }),
      a.source ? el('span', { class: 'al-src', text: ' · ' + a.source }) : null,
      el('span', { class: 'al-state ' + a.state, text: ' · ' + a.state }),
      el('span', { class: 'al-when', text: ' · last ' + ago(a.last_seen) + (a.count > 1 ? ', first ' + ago(a.first_seen) : '') }),
      a.pending ? el('span', { class: 'al-pending', text: ' · ' + a.pending + ' waiting for the agent' }) : null
    ]);
    var kids = [head, meta];
    if (a.detail) kids.push(el('div', { class: 'al-detail', text: a.detail }));
    var href = safeLink(a.link);
    if (href) kids.push(el('div', { class: 'al-link' }, [el('a', { href: href, text: a.link })]));
    var notes = a.notes || [];
    if (notes.length) {
      var shown = notes.slice(-8);
      var thread = el('div', { class: 'al-thread' }, shown.map(noteRow));
      if (notes.length > shown.length) thread.insertBefore(el('div', { class: 'al-more', text: (notes.length - shown.length) + ' earlier notes' }), thread.firstChild);
      kids.push(thread);
    }
    var fx = fixerLine(a);
    if (fx) kids.push(fx);

    var actions = [];
    if (a.state === 'open') actions.push(el('button', { type: 'button', class: 'al-btn', data: { alertAction: 'ack', key: k } }, ['ack']));
    if (!resolved) actions.push(el('button', { type: 'button', class: 'al-btn', data: { alertAction: 'resolve', key: k } }, ['resolve']));
    else actions.push(el('button', { type: 'button', class: 'al-btn', data: { alertAction: 'reopen', key: k } }, ['reopen']));
    kids.push(el('div', { class: 'al-actions' }, actions));

    var ta = el('textarea', { class: 'al-input', rows: '2', placeholder: 'add a note…', 'aria-label': 'note on ' + a.title, data: { key: k } });
    ta.value = d.text;
    if (focusKey === k) setTimeout(function () { if (ta.isConnected) { ta.focus(); var n = ta.value.length; ta.setSelectionRange(n, n); } }, 0);
    var instrLabel = a.has_fixer ? 'ask the agent to do this (starts a fixer)' : 'ask the agent to do this';
    var cb = el('input', { type: 'checkbox', class: 'al-instr-cb', data: { key: k } });
    cb.checked = !!d.instr;
    kids.push(ta);
    kids.push(el('div', { class: 'al-send-row' }, [
      el('label', { class: 'al-instr-label' }, [cb, ' ' + instrLabel]),
      el('button', { type: 'button', class: 'al-send-btn', data: { alertAction: 'note', key: k } }, ['Send'])
    ]));
    var nt = notices[k];
    kids.push(el('div', { class: 'al-notice' + (nt && nt.level === 'ok' ? ' ok' : ''), style: nt ? '' : 'display:none', text: nt ? nt.text : '' }));
    return el('div', { class: 'al-card al-' + a.state, data: { key: k } }, kids);
  }

  function render(data) {
    if (data) state = data;
    var all = state.alerts || [];
    // Resolve against the full list, before hiding older resolved threads.
    // Keep the same card (and its draft) visible across live state changes.
    if (linked) {
      var alert = all.find(function (a) {
        return a.project === params.get('project') && a.id === params.get('id');
      });
      var message = state.loading ? 'Loading alert…' : 'This alert is unavailable.';
      return [panel('alert', el('a', { href: '/alerts', text: 'all alerts' }),
        [alert ? card(alert) : el('div', { role: 'status', text: message })])];
    }
    var active = all.filter(function (a) { return a.state !== 'resolved'; });
    var resolved = all.filter(function (a) { return a.state === 'resolved'; }).slice(0, 20);
    var out = [];
    var crit = active.filter(function (a) { return a.severity === 'critical'; }).length;
    var right = active.length ? el('span', { class: 'pill ' + (crit ? 'err' : 'warn'), text: active.length + ' active' }) : null;
    if (!active.length) {
      out.push(panel('alerts', null, [el('div', { class: 'empty' }, [el('b', { text: 'all clear.' }), el('br'),
        'no agent has raised anything that needs you.'])]));
    } else {
      out.push(panel('alerts', right, active.map(card)));
    }
    if (resolved.length) {
      out.push(el('details', { class: 'al-resolved-list' }, [
        el('summary', { text: 'resolved (' + resolved.length + ')' }),
        el('div', { class: 'panel-body' }, resolved.map(card))
      ]));
    }
    return out;
  }

  function find(k) {
    return (state.alerts || []).find(function (a) { return akey(a) === k; });
  }

  function setNotice(k, text, level) {
    notices[k] = text ? { text: text, level: level || 'warn' } : null;
    var node = document.querySelector('.al-card[data-key="' + CSS.escape(k) + '"] .al-notice');
    if (node) { node.textContent = text || ''; node.style.display = text ? '' : 'none'; node.classList.toggle('ok', level === 'ok'); }
  }

  var HANDOFF = {
    pane: 'typed into the agent’s herdr pane.',
    mailbox: 'saved; the agent picks it up on its next check.'
  };

  function send(k, action, btn) {
    var a = find(k);
    if (!a) return;
    var d = drafts[k] || { text: '', instr: false };
    var body = { action: action === 'note' ? '' : action };
    if (action === 'note') {
      if (!d.text.trim()) { setNotice(k, 'write a note first.'); return; }
      body.text = d.text;
      body.kind = d.instr ? 'instruction' : 'comment';
    }
    var slot = k + '|' + action + '|' + (body.text || '');
    body.request_id = inflight[slot] || (inflight[slot] = newRequestID());
    if (btn) btn.disabled = true;
    fetch('/api/alerts/' + encodeURIComponent(a.project) + '/' + encodeURIComponent(a.id), {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body)
    }).then(function (r) {
      if (!r.ok) return r.text().then(function (t) { throw new Error(t || ('HTTP ' + r.status)); });
      return r.json();
    }).then(function (res) {
      delete inflight[slot];
      if (action === 'note') { delete drafts[k]; if (focusKey === k) focusKey = null; }
      var h = res.handoff || '';
      if (h.indexOf('fixer:') === 0) setNotice(k, 'fixer ' + h.slice(6) + ' started.', 'ok');
      else if (HANDOFF[h]) setNotice(k, 'instruction ' + HANDOFF[h], 'ok');
      else setNotice(k, '');
      document.dispatchEvent(new Event('hd:alerts-refresh'));
    }).catch(function (err) {
      // Keep the request id: tapping again retries the same action, and the
      // server ignores it if the first attempt actually landed.
      setNotice(k, 'not confirmed (' + (err && err.message ? err.message.trim() : 'network error') + '). it may have gone through; tap again to retry safely.');
    }).then(function () { if (btn && btn.isConnected) btn.disabled = false; });
  }

  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-alert-action]');
    if (!b) return;
    e.preventDefault();
    send(b.dataset.key, b.dataset.alertAction, b);
  });
  document.addEventListener('input', function (e) {
    var t = e.target;
    if (!t.classList) return;
    if (t.classList.contains('al-input')) {
      var d = drafts[t.dataset.key] || (drafts[t.dataset.key] = { text: '', instr: false });
      d.text = t.value;
    }
  });
  document.addEventListener('change', function (e) {
    var t = e.target;
    if (t.classList && t.classList.contains('al-instr-cb')) {
      var d = drafts[t.dataset.key] || (drafts[t.dataset.key] = { text: '', instr: false });
      d.instr = t.checked;
    }
  });
  document.addEventListener('focusin', function (e) {
    if (e.target.classList && e.target.classList.contains('al-input')) focusKey = e.target.dataset.key;
  });
  document.addEventListener('focusout', function (e) {
    var t = e.target;
    if (t.classList && t.classList.contains('al-input') && t.isConnected && !e.relatedTarget) {
      setTimeout(function () { if (t.isConnected && document.activeElement !== t) focusKey = null; }, 0);
    }
  });

  // A live refresh keeps the thread open. Explicit tab or keyboard
  // navigation returns Alerts to the full list, including newer incidents.
  function leaveThread() {
    if (!linked) return false;
    linked = false;
    var url = new URL(location.href);
    url.searchParams.delete('project');
    url.searchParams.delete('id');
    history.replaceState(null, '', url);
    return true;
  }

  function activeCount() {
    return (state.alerts || []).filter(function (a) { return a.state !== 'resolved'; }).length;
  }

  return { render: render, setData: function (d) { state = d || { alerts: [] }; }, activeCount: activeCount, leaveThread: leaveThread, isLinked: function () { return linked; } };
})();
