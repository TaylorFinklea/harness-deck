'use strict';
// Thread's page. Everything it shows comes from the server and is inserted as text. What
// you type is only in this page until you save it, and is stored nowhere. When the
// connection to Harness Deck ends, the page locks, because something else could answer on
// that port afterwards, and it could read what this tab has stored.
(() => {
  const find = (q, root = document) => root.querySelector(q);
  const many = (q, root = document) => Array.from(root.querySelectorAll(q));
  const box = find('#inbox');
  const narrow = matchMedia('(max-width: 980px)');
  const views = { need: 'Needs you', unclear: 'Unclear', fyi: 'FYI', gaps: 'Coverage' };
  const filters = { all: 'All', need: 'Waiting', unclear: 'Unclear', done: 'Outcomes', plan: 'Plans', you: 'Yours' };

  // ---- this tab ----
  // Only the key is stored, so that a reload works. No other run of Harness Deck takes it.
  const TOKEN = 'thread-token';
  const tab = {
    get() { try { return sessionStorage.getItem(TOKEN); } catch { return null; } },
    set(v) { try { sessionStorage.setItem(TOKEN, v); } catch { /* it then lasts until a reload */ } },
    drop() { try { sessionStorage.removeItem(TOKEN); } catch { /* nothing was kept */ } },
  };
  let drafts = { msg: {}, fix: {} };
  // What you typed for something that is gone waits in lost, on this page alone.
  let lost = [];
  const wordsOf = d => (typeof d.text === 'string' ? [d.text] : Object.values(d.text)).filter(t => t.trim());
  const typed = kind => Object.fromEntries(Object.entries(drafts[kind]).filter(([, d]) => d.edited));
  const unsaved = () => [...lost, ...[typed('fix'), typed('msg')].flatMap(Object.values).flatMap(wordsOf)];

  // ---- the server ----
  let token = '', locked = false, leaving = false, cut = false;
  class Refused extends Error { constructor(status, text) { super(text); this.status = status; } }
  const post = (path, body) => fetch('/api/' + path, {
    method: 'POST', cache: 'no-store', credentials: 'omit', redirect: 'error',
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}) }, body: JSON.stringify(body ?? null),
  });
  async function ask(path, body) {
    if (locked) throw new Refused(0, '');
    let res, data;
    try { res = await post(path, body); data = res.status === 403 ? null : await res.json(); } catch { lock(); throw new Refused(0, ''); }
    if (locked || res.status === 403) { lock(); throw new Refused(0, ''); }
    if (!res.ok) throw new Refused(res.status, ended(data.error || 'Thread could not do that'));
    return data;
  }
  async function start() {
    const code = location.hash.match(/^#code=([0-9a-f]+)$/)?.[1];
    if (code) {
      history.replaceState(null, '', '/');
      try { token = (await ask('session', { code })).token; } catch { return; }
      tab.set(token);
    } else token = tab.get() || '';
    if (!token) return lock();
    listen();
  }
  async function listen() {
    try {
      const res = await post('live');
      if (res.ok) {
        const reader = res.body.getReader(), text = new TextDecoder();
        for (let rest = ''; ;) {
          const { value, done } = await reader.read();
          if (done) break;
          const lines = (rest + text.decode(value, { stream: true })).split('\n');
          rest = lines.pop();
          if (lines.some(l => ['hello', 'changed'].includes(JSON.parse(l).event))) load();
        }
      }
    } catch { /* it ended */ }
    lock();
  }
  let loading = false, more = false, loaded = 0;
  async function load() {
    more = true;
    if (loading) return;
    loading = true;
    try { while (more) { more = false; accept(await ask('view')); } } catch (e) { fail(e); }
    loading = false;
  }
  function fail(e) {
    if (locked) return;
    if (!(e instanceof Refused)) throw e;
    if (!view) return box.replaceChildren(div('ib-lock', el('h1', '', 'Thread'), el('p', '', e.message)));
    notice = { text: e.message, bad: true };
    draw();
  }
  function lock() {
    if (leaving) cut = true; // a page that goes away needs its key for the next one
    if (locked || leaving) return;
    locked = true;
    token = '';
    if (dialog.open) dialog.close();
    const words = unsaved();
    tab.drop();
    history.replaceState(null, '', '/');
    drafts = { msg: {}, fix: {} };
    lost = words; // so the browser still asks before they go
    records = new Map(); renamed = new Map(); projects = []; view = null;
    heard.textContent = 'Thread is closed.';
    const page = div('ib-lock', el('h1', '', icon('thread'), 'Thread is closed'),
      el('p', '', opened ? 'Harness Deck stopped, or this page lost its connection to it.' : 'This page opens once, and only from your own account.'),
      el('p', '', 'To open it, run ', el('code', '', 'hdeck thread'), ' in a terminal on this computer.'));
    if (words.length) page.append(el('h2', '', 'What you had typed, and not saved'), ...words.map(t => { const a = el('textarea', 'ib-text ib-short'); a.value = t; a.readOnly = true; return named(a, 'Not saved'); }));
    box.replaceChildren(page);
  }
  // If you typed something, the browser asks first, and you can stay.
  addEventListener('beforeunload', e => {
    if (unsaved().length) e.preventDefault();
    leaving = true;
    setTimeout(() => { leaving = false; if (cut) lock(); }, 2000);
  });
  addEventListener('pagehide', () => leaving = true);
  addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
  document.addEventListener('visibilitychange', () => { if (!document.hidden && view && Date.now() - loaded > 60000) load(); });

  // ---- what is known ----
  let view, raw, opened = false, records = new Map(), renamed = new Map(), projects = [], global;
  const order = (a, b) => (b.date || '').localeCompare(a.date || '') || (b.tick || '').localeCompare(a.tick || '') || (b.n || 0) - (a.n || 0);
  const nth = (n, one, manyOf) => n === 1 ? '1 ' + one : n + ' ' + manyOf;
  const ended = s => /[.?!…]$/.test(s) ? s : s + '.';

  function build() {
    records = new Map(); renamed = new Map();
    projects = view.projects.map(d => {
      const p = { id: d.id, name: d.name, n: d.color, limit: d.limit, bare: d.bare, lead: d.lead, read: d.read, hidden: d.hidden };
      const link = r => ({ ...r, project: p, links: new Set(), said: [] });
      const rows = d.rows.map(link);
      const acts = d.acts.map(a => {
        const what = a.title || 'an item';
        return link({ id: 'y' + a.id, n: a.n, type: 'you', act: a, kind: a.said, from: 'You, in Thread', date: a.date, clock: a.clock, tick: a.tick, refs: [...new Set([a.item, ...a.on])], can: {},
          title: { fix: a.note ? sentence(a.note) : 'Corrected: ' + what, done: a.said.replace(/^You /, '').replace(/^./, c => c.toUpperCase()) + ': ' + what, open: 'Brought back: ' + what, copy: 'Copied a message: ' + what }[a.kind] });
      });
      for (const r of [...rows, ...acts]) records.set(r.id, r);
      for (const r of rows) for (const id of r.was || []) renamed.set(id, r.id);
      for (const r of [...rows, ...acts]) for (const id of r.refs || []) {
        const x = records.get(id);
        if (!x || x === r) continue;
        r.links.add(x); x.links.add(r);
        if (r.act) x.said.push(r);
      }
      const by = g => rows.filter(r => r.group === g).sort((a, b) => a.order - b.order);
      Object.assign(p, { need: by('need'), unclear: by('unclear'), copied: by('copied'), behind: by('behind'), cover: by('cover')[0] });
      p.fyi = rows.filter(r => r.fyi).sort(order);
      p.board = p.behind.find(r => r.can.r);
      p.timeline = [...rows.filter(r => !['behind', 'cover'].includes(r.group)), ...acts].sort(order);
      return p;
    });
    const all = k => projects.flatMap(p => p[k]), ranked = k => all(k).sort((a, b) => a.order - b.order);
    moveDrafts();
    global = { need: ranked('need'), unclear: ranked('unclear'), copied: ranked('copied'), fyi: all('fyi').sort(order), gaps: projects.map(p => p.cover).sort((a, b) => !!b.project.limit - !!a.project.limit) };
  }
  const latest = id => records.has(id) ? id : renamed.get(id) || id;
  // A draft moves along with an item that got other words or that another one stands for.
  // If there is no place for it any more, you can still copy what you typed. That is so
  // too for a message that could quote a conversation which is not the one read now. A note
  // is only added to the item that you turned it on for.
  function moveDrafts() {
    for (const [kind, k] of [[drafts.msg, 'r'], [drafts.fix, 'e']]) for (const [id, d] of Object.entries(kind)) {
      const r = subject(records.get(latest(id))), p = byProject(d.pid), same = !d.lead || d.lead === p?.lead, fits = r?.can[k] && (k === 'e' || same);
      if (fits && r.id === id || !r && d.talk && same && p?.hidden) continue;
      delete kind[id];
      if (fits && !kind[r.id]?.edited) kind[r.id] = Object.assign(d, { note: false });
      else if (d.edited) lost.push(...wordsOf(d));
    }
  }
  const origins = r => ({ pid: r.project.id, lead: r.project.lead, talk: !['Board', 'Deck report'].includes(r.from) });
  const sentence = s => s.match(/^.*?[.?!](?=\s|$)/)?.[0].replace(/\.$/, '') || s.split('\n')[0];
  const waits = r => ['need', 'unclear', 'copied'].includes(r.group);
  const listed = r => r.items || r.group === 'cover'; // no single item
  const lane = r => r.group === 'cover' ? 'gaps' : ['need', 'unclear', 'copied', 'behind'].includes(r.group) ? r.group : 'fyi';
  const status = r => r.act || r.group === 'away' ? 'you' : { need: 'need', copied: 'need', unclear: 'unclear' }[r.group]
    || (['outcome', 'correction'].includes(r.type) || r.kind === 'Answered' ? 'done' : r.type === 'card' ? 'plan' : 'note');
  function sections(p, name) {
    if (!p) {
      if (name === 'gaps') return [['Incomplete', global.gaps.filter(r => r.project.limit)], ['Read', global.gaps.filter(r => !r.project.limit)]];
      if (name !== 'need') return [[views[name], global[name]]];
      const band = b => global.need.filter(r => (r.band || '') === b);
      return [['Up first', band('first')], ['Also waiting', band('')], ['On your boards', band('board')], ['Copied', global.copied]];
    }
    return [['Needs you', p.need.length ? p.need : [p.cover]], ['Unclear', p.unclear], ['Copied', p.copied], ['Still open elsewhere', p.behind], ['FYI', p.fyi], ['Coverage', p.need.length ? [p.cover] : []]];
  }
  const fmtDate = (date, wide) => date ? new Date(date + 'T12:00:00').toLocaleDateString('en-US', { weekday: wide ? 'short' : undefined, month: 'short', day: 'numeric' }) : 'Date unknown';
  function clockText(c) { const [h, m] = c.split(':'); return `${Number(h) % 12 || 12}:${m} ${h < 12 ? 'AM' : 'PM'}`; }
  const stamp = r => r.clock ? clockText(r.clock) : 'Date only';
  const source = r => r.place ? `${r.from} of ${r.place}` : r.from;
  const origin = r => [source(r), fmtDate(r.date), r.clock && stamp(r)].filter(Boolean).join(', ');

  // ---- where you are ----
  const keys = ['project', 'view', 'item', 'detail', 'proof', 'form', 'timeline', 'event', 'filter', 'expanded', 'about'];
  const address = s => { const q = new URLSearchParams(); for (const k of keys) if (s[k]) q.set(k, s[k]); return '#inbox?' + q; };
  let state = {}, current, selected, scope, timeline, visible, groups, notice, acting = false, checking = false;
  const recall = new Map(), scroll = new Map();
  const byProject = id => projects.find(p => p.id === id);
  const lastOf = name => ({ view: name, item: recall.get(name) });
  function resolve(s) {
    s = { ...s, item: latest(s.item), event: latest(s.event), about: latest(s.about) };
    scope = byProject(s.project);
    const name = scope || !Object.hasOwn(views, s.view) ? 'need' : s.view;
    groups = sections(scope, name).filter(([, rows]) => rows.length);
    const items = groups.flatMap(([, rows]) => rows);
    selected = items.find(r => r.id === s.item) || items[0];
    if (!scope && selected) recall.set(name, selected.id);
    timeline = byProject(s.timeline);
    if (timeline && scope && timeline !== scope) timeline = undefined;
    const filter = Object.hasOwn(filters, s.filter) ? s.filter : 'all';
    visible = !timeline ? items : timeline.timeline.filter(r => filter === 'all' || status(r) === filter);
    const target = timeline ? visible.find(r => r.id === s.event) : selected;
    current = target || visible[0];
    const can = subject(current)?.can || {}, here = current && (timeline ? target : s.item === current.id);
    const form = here && (s.form === 'msg' && can.r || s.form === 'fix' && can.e) ? s.form : '';
    state = { view: name, project: scope?.id, item: selected?.id, detail: selected && s.detail ? '1' : '', form, proof: selected && s.item === selected.id && s.proof ? '1' : '' };
    if (timeline) Object.assign(state, { timeline: timeline.id, event: current?.id, filter, about: records.get(s.about)?.project === timeline ? s.about : '', expanded: target && (s.expanded || form && narrow.matches) ? '1' : '' });
  }
  const anchor = () => records.get(state.about);
  const itemsState = () => ({ ...state, timeline: '', event: '', filter: '', expanded: '', about: '', form: '' });
  const showProject = p => { notice = null; go({ project: p.id, item: p.need.includes(selected) ? selected.id : undefined }); };
  const onTimeline = (s, p, id, about) => ({ ...s, timeline: p.id, event: id, filter: '', expanded: '', form: '', about });
  function historyFor(p, id, about) {
    const from = id || (selected?.project === p && !listed(selected) ? selected.id : '');
    go(onTimeline(state, p, from, about || from));
  }
  function go(s, replace = false, focus) {
    resolve(s);
    const url = address(state);
    if (url !== location.hash) history[replace ? 'replaceState' : 'pushState'](null, '', url);
    draw(focus);
  }
  const home = name => { notice = null; go(lastOf(name)); };
  function back() {
    if (state.form) return go({ ...state, form: '' });
    if (timeline && state.expanded) return go({ ...state, expanded: '' });
    if (timeline) return go(itemsState());
    if (state.proof) return go({ ...state, proof: '' });
    if (narrow.matches && state.detail) return go({ ...state, detail: '' });
    if (scope || state.view !== 'need') home('need');
  }
  // A new view from the server. While you write about an item that did not change, that
  // part of the page is left alone, so the cursor and an unfinished character stay.
  function accept(v) {
    if (locked) return;
    loaded = Date.now();
    const text = JSON.stringify(v), same = text === raw;
    const before = subject(current), writing = opened && state.form && find('.ib-form', box) ? before : null, form = state.form, mine = writing && drafts[form][writing.id];
    const at = opened ? visible.indexOf(current) : 0, was = opened && current?.id;
    raw = text; view = v;
    if (same && opened) return;
    build();
    if (!opened) { opened = true; return sync(); }
    if (notice?.pid && !byProject(notice.pid)) notice = null;
    const now = writing && records.get(latest(writing.id));
    resolve(state);
    // What you were reading may be off the list now. Then its neighbour is next.
    if (!timeline && was && selected && selected.id !== latest(was)) resolve({ ...state, item: visible[Math.min(at, visible.length - 1)].id, detail: '' });
    if (address(state) !== location.hash) history.replaceState(null, '', address(state));
    if (writing && now?.shown === writing.shown && state.form && subject(current) === now) return drawAround();
    const kept = mine?.edited && Object.values(drafts[form]).includes(mine);
    if (writing && state.form && subject(current) === now) notice = { text: kept ? 'This changed while you were writing. Your words are still here' : 'This changed, so the form starts again', bad: true };
    else if (now) notice = { text: `This changed, so the form closed. ${kept ? 'Your words are kept in this tab: ' : ''}${now.title}`, bad: true, to: now.id };
    else if (writing) notice = { text: 'What you wrote about is not here any more, so the form closed', bad: true };
    draw();
  }

  // ---- drawing ----
  function el(tag, cls, ...contents) {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    node.append(...contents.filter(x => x !== undefined && x !== null && x !== false && x !== ''));
    return node;
  }
  const div = (cls, ...parts) => el('div', cls, ...parts);
  const span = (cls, ...parts) => el('span', cls, ...parts);
  const num = n => span('ib-num', String(n));
  const key = name => el('kbd', '', name);
  function button(cls, run, ...parts) { const b = el('button', cls, ...parts); b.type = 'button'; b.addEventListener('click', run); return b; }
  function named(node, name) { node.setAttribute('aria-label', name); return node; }
  function active(b, yes) { if (yes) b.setAttribute('aria-current', 'true'); return b; }
  const paths = {
    need: 'M2 10l2-6h8l2 6v3H2z M2 10h4l1 1h2l1-1h4', unclear: 'M14 8a6 6 0 1 1-12 0 6 6 0 1 1 12 0 M6 6a2 2 0 1 1 3 1.7Q8 8 8 9 M8 11h.01',
    fyi: 'M14 8a6 6 0 1 1-12 0 6 6 0 1 1 12 0 M8 7v4 M8 5h.01', gaps: 'M7 2a6 6 0 0 0-3 1.5M2.5 5.5a6 6 0 0 0-.4 3M3 11a6 6 0 0 0 2.5 2.4M8 14a6 6 0 0 0 3-.8M13 11.5a6 6 0 0 0 1-3M13.6 6a6 6 0 0 0-1.9-2.7M10 2.3 9.5 2',
    thread: 'M3 2v12M1 5h4M7 4h6M7 8h4M7 12h6', back: 'M10.5 3 5.5 8l5 5', link: 'M6 10l4-4M7 4l1-1a3.5 3.5 0 0 1 5 5l-1 1M9 12l-1 1a3.5 3.5 0 0 1-5-5l1-1',
    done: 'M14 8a6 6 0 1 1-12 0 6 6 0 1 1 12 0 M5 8l2 2 4-4', plan: 'M14 8a6 6 0 1 1-12 0 6 6 0 1 1 12 0 M8 4v4l3 1', menu: 'M3 8h.1M8 8h.1M13 8h.1',
    tick: 'M3 8.5l3.2 3.2L13 5', pen: 'M3 13l.8-3.2L11 2.6 13.4 5l-7.2 7.2z', send: 'M2.5 8h10M8.5 4l4 4-4 4', undo: 'M5.5 3 2.5 6l3 3M2.5 6H10a3.5 3.5 0 0 1 0 7H7', check: 'M13 5.5A5.5 5.5 0 1 0 13.5 9M13.5 2.5v3.3h-3.3',
    0: 'M8 14V7C8 3 4 3 2 3c0 4 2 5 6 5m0 1c0-3 2-4 6-4 0 4-3 5-6 5m-3 4h6', 1: 'M11 8a3 3 0 1 1-6 0 3 3 0 1 1 6 0M8 1v1m0 12v1M1 8h1m12 0h1M3 3l1 1m8 8 1 1m0-10-1 1M4 12l-1 1',
    2: 'M2.5 7 8 2l5.5 5v6h-11zM6 13V9a2 2 0 0 1 4 0v4', 3: 'M2 6h8v8H2zM6 6V2h8v8h-4', 4: 'M2 7a6 6 0 1 1 1 4M2 3v4h4M8 5v3l2 1', 5: 'M2 14V6l6-4 6 4v8M5 14V8h6v6M5 11h6',
    6: 'M4 14V2.5h8L10 6l2 3.5H4', 7: 'M8 2c3 3.4 4.5 5.4 4.5 7.5a4.5 4.5 0 0 1-9 0C3.5 7.4 5 5.4 8 2', 8: 'M9 1.5 3.5 9H8l-1 5.5L12.5 7H8z', 9: 'M8 2v12M2.8 5l10.4 6M13.2 5 2.8 11',
    10: 'M3 6h8v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM11 7h1a1.5 1.5 0 0 1 0 4h-1M5.5 2.5v1M8.5 2.5v1', 11: 'M8 2l1.8 3.8 4.2.5-3.1 2.9.8 4.1L8 11.3l-3.7 2 .8-4.1L2 6.3l4.2-.5z' };
  const glyph = find('#inbox-icon').content.firstElementChild;
  function icon(name) { const svg = glyph.cloneNode(true); svg.firstElementChild.setAttribute('d', paths[name]); return svg; }
  const hue = p => p ? ' ib-color' + p.n : '';
  const tile = p => span('ib-tile' + hue(p), icon(p.n));
  const projectButton = p => named(button('ib-name', () => showProject(p), tile(p), span('ib-cut', p.name)), 'Open ' + p.name + ' items');
  const returnButton = (label, run = back) => named(button('ib-return', run, icon('back'), label), label ? 'Back to ' + label : 'Back');
  const subtitle = p => p.limit || (p.cover.old ? 'Read, but a board may be out of date' : 'Everything you added was read');
  const noRequest = p => p.bare ? 'Nothing to go by' : p.copied.length ? 'Nothing else waits for you' : p.unclear.length ? 'No clear request' : view.check ? 'Nothing waits for you' : 'Not checked yet';
  const checkedLabel = () => span('ib-checked', view.check ? `Checked ${view.check === view.date ? 'today' : fmtDate(view.check)}, ${clockText(view.clock)}` : 'Not checked yet');
  const checkButton = cls => { const b = button(cls, check, icon('check'), checking ? 'Checking…' : 'Check now', !checking && key('G')); b.disabled = checking; return b; };
  const countView = v => v === 'gaps' ? global.gaps.filter(r => r.project.limit).length : global[v].length;
  function viewsNav() {
    const nav = named(el('nav', 'ib-views'), 'Inbox views');
    for (const [id, label] of Object.entries(views)) {
      const b = button('', () => home(id), icon(id), span('', label), num(countView(id)));
      b.dataset.view = id;
      nav.append(active(b, !scope && !timeline && state.view === id));
    }
    return nav;
  }
  function rail() {
    const list = named(el('nav', 'ib-projects'), 'Projects');
    for (const p of projects) {
      const n = p.need.length, b = button(hue(p).trim(), () => showProject(p), tile(p), span('ib-cut', p.name), n ? num(n) : p.limit ? icon('gaps') : null);
      b.title = `${p.name}: ${n ? n + ' waiting' : noRequest(p)}`;
      list.append(active(named(b, b.title), p === (timeline || scope)));
    }
    const side = el('aside', 'ib-rail', el('h1', '', span('ib-logo', el('i'), el('i'), el('i')), 'Thread'), viewsNav(), el('h2', '', 'Projects'), list,
      div('ib-bottom', checkButton(''), button('', showKeys, icon('unclear'), 'Shortcuts', key('?')), checkedLabel()));
    side.dataset.scroll = 'rail';
    return side;
  }
  function navHead() {
    const p = timeline || scope;
    const picker = named(button('ib-picker', showProjects, narrow.matches ? 'Projects' : 'All projects', key('A')), 'All projects');
    const menu = narrow.matches && named(button('ib-menu', showKeys, icon('menu')), 'Check and shortcuts');
    if (!p) return div('ib-navhead', div('ib-head', el('h2', '', views[state.view]), num(countView(state.view)), div('ib-grow'), picker, menu), narrow.matches && viewsNav());
    const head = div('ib-head' + hue(p), scope ? returnButton('Inbox', () => home('need')) : returnButton('', () => go(itemsState())), scope ? tile(p) : projectButton(p), scope && el('h2', 'ib-cut', p.name), div('ib-grow'), picker);
    if (!scope) return head;
    return div('ib-navhead', head, named(el('nav', 'ib-tabs', active(button('', () => go({ ...itemsState(), proof: '', detail: '' }), 'Items'), !timeline),
      active(button('', () => { if (!timeline) historyFor(p); }, 'Timeline', num(p.timeline.length)), !!timeline)), p.name + ' views'));
  }
  const newest = r => records.get(r.newer);
  const hasDraft = r => drafts.msg[r.id]?.edited || drafts.fix[r.id]?.edited && drafts.fix[r.id].text.trim() !== (r.note || '');
  function itemButton(r) {
    const p = r.project, cover = r.group === 'cover', x = newest(r);
    const title = cover ? !scope ? p.name : p.need.length ? 'Coverage' : noRequest(p) : r.title;
    const b = button('ib-item' + hue(p), () => go({ ...state, item: r.id, detail: '1', form: '', proof: '' }), !scope && tile(p), el('b', 'ib-cut', scope && cover && icon('gaps'), title));
    if (cover) { b.classList.add('ib-limit'); b.append(span('ib-reason', subtitle(p))); }
    else {
      const reason = x ? `${x.from}: ${x.quote || x.title}` : r.note && waits(r) ? 'You: ' + r.note : r.group === 'unclear' && r.why ? r.why : r.quote?.startsWith(r.title) ? r.quote.slice(r.title.length).replace(/^[\s.?!…]+/, '') || r.why : r.why || r.kind;
      b.append(span('ib-date', r.items ? '' : fmtDate((x || r).date)), span('ib-reason ib-cut', !scope && span('ib-of', p.name), scope ? reason : ' · ' + reason),
        span('ib-source' + (r.news ? ' ib-news' : ''), r.items ? '' : hasDraft(r) ? 'Draft' : r.news || (lane(r) === 'fyi' ? r.kind : r.from)));
      if (r.group === 'copied') b.classList.add('ib-copied');
    }
    b.dataset.item = r.id;
    return active(b, r === selected);
  }
  const emptyText = () => !projects.length ? '' : !view.check ? 'Nothing was read yet. Check now reads what you added.' : { unclear: 'Nothing is unclear.', fyi: 'No updates to show.' }[state.view] || (scope ? scope.bare : projects.every(p => p.bare)) && 'No board and no recent report was found, so there is nothing to go by.' || 'Nothing waits for you. Each project keeps its timeline.';
  function itemList() {
    const list = div('ib-scroll ib-items');
    if (!visible.length) list.append(el('p', 'ib-empty', emptyText()));
    for (const [label, rows] of groups) {
      const group = div('ib-group');
      if (scope && label !== 'Coverage' || !scope && ['need', 'gaps'].includes(state.view)) group.append(el('h3', 'ib-band', label, scope && listed(rows[0]) ? null : num(rows.length)));
      group.append(...rows.map(itemButton));
      list.append(group);
    }
    return list;
  }
  function heading(p, r) {
    const toList = narrow.matches && returnButton(scope ? p.name : views[state.view], () => go({ ...state, detail: '', proof: '', form: '' }));
    const k = lane(r), rows = ['gaps', 'behind'].includes(k) ? [] : scope ? p[k] : global[k];
    const at = !narrow.matches && rows.includes(r) && span('ib-num', `${rows.indexOf(r) + 1} of ${rows.length}`);
    if (!scope) return div('ib-head' + hue(p), toList, projectButton(p), div('ib-grow'), at);
    return div('ib-head' + hue(p), toList, el('h2', '', { behind: 'Still open elsewhere', copied: 'Copied' }[k] || views[k]), div('ib-grow'), at);
  }

  // ---- acting ----
  // One rule for the buttons, the keys and the hints below the list. What is possible is
  // decided by the server, which also refuses the rest.
  const subject = r => r && (records.get(r.of) || r);
  const act = { d: r => done(r), b: r => bringBack(r), e: () => open('fix'), r: () => open('msg'), o: r => toDeck(r) };
  const primary = r => r.can.o && !r.can.b ? 'o' : { need: 'r', behind: 'r', cover: 'r', unclear: 'd' }[r.group] || '';
  function actions(r) {
    const main = primary(r), bar = named(div('ib-do'), 'Actions');
    bar.setAttribute('role', 'group');
    const glyphs = { d: 'tick', b: 'undo', e: 'pen', r: 'send', o: 'link' };
    for (const k of Object.keys(glyphs)) if (r.can[k]) bar.append(button(k === main ? 'ib-main-do' : '', () => act[k](r), icon(glyphs[k]), r.can[k], key(k.toUpperCase())));
    return bar.childElementCount ? bar : null;
  }
  const open = form => { notice = null; go({ ...state, form, detail: '1' }); };
  const press = () => Array.from(crypto.getRandomValues(new Uint8Array(12)), b => b.toString(16).padStart(2, '0')).join('');
  // One act at a time. If the item is not what this page showed, nothing is saved, and
  // what you typed stays.
  async function say(r, kind, extra = {}) {
    if (acting) return null;
    acting = true;
    try {
      const got = await ask('act', { key: press(), item: r.id, shown: r.shown, kind, ...extra });
      return got;
    } catch (e) {
      if (locked) return null;
      notice = { text: e.message, bad: true };
      if (e.status === 409) await load();
      const warn = find('.ib-form .ib-warn', box);
      if (warn) { warn.textContent = e.message; notice = null; } else draw();
      return null;
    } finally { acting = false; }
  }
  // The next row takes the place of one that left, so a list can be worked through.
  function settle(r, got, text, stays) {
    const at = visible.findIndex(x => x.id === r.id), near = [...visible.slice(at + 1), ...visible.slice(0, Math.max(at, 0)).reverse()];
    raw = JSON.stringify(got.view); view = got.view; loaded = Date.now();
    build();
    const left = sections(byProject(state.project), state.view).flatMap(([, rows]) => rows).map(x => x.id), next = near.find(x => left.includes(x.id));
    notice = { text, item: r.id, n: got.id, pid: r.project.id };
    if (timeline) return go({ ...state, form: '' }, true);
    const here = stays && records.has(r.id);
    go({ ...state, item: here ? r.id : next?.id, form: '', proof: '', detail: here ? state.detail : '' }, true);
  }
  async function done(r) {
    const got = await say(r, 'done');
    if (!got) return;
    settle(r, got, `${r.can.d === 'Confirm' ? 'You confirmed' : r.can.d === 'No longer applies' ? 'No longer applies' : 'You said done'}: ${r.title}`);
  }
  async function correct(r, note, keep) {
    const got = await say(r, 'fix', { note, keep });
    if (!got) return;
    if (drafts.fix[r.id]?.text.trim() === note) delete drafts.fix[r.id]; // you may have typed on meanwhile
    settle(r, got, keep ? 'Your note is on it' : 'You corrected: ' + r.title, keep);
  }
  // Bringing something back is said too. It does not rewrite what was said before.
  async function bringBack(r) {
    const got = await say(r, 'open');
    if (got) show(r.id, got, { text: 'Open again: ' + r.title, item: r.id, n: got.id, pid: r.project.id });
  }
  function show(id, got, says) {
    raw = JSON.stringify(got.view); view = got.view; loaded = Date.now();
    build();
    const now = subject(records.get(id));
    notice = says;
    if (timeline) return go({ ...state, event: now ? now.id : state.event, form: '' }, true);
    if (!now) return go({ ...state, form: '' }, true);
    const place = lane(now);
    go(scope || ['copied', 'behind'].includes(place) || place === 'fyi' && !now.fyi ? { project: now.project.id, item: now.id, detail: '1' } : { view: place, item: now.id, detail: '1' }, true);
  }
  // Undo takes back one thing that is named on the screen, and never the latest one elsewhere.
  const undoable = () => current?.act?.last ? current.act : notice?.n && records.get('y' + notice.n)?.act.last ? records.get('y' + notice.n).act : null;
  async function undo(a = undoable()) {
    if (!a || acting) return;
    acting = true;
    try {
      const pid = records.get('y' + a.id)?.project.id, got = await ask('undo', { id: a.id, key: press() });
      show(a.item, got, { pid, text: `Undone: ${a.title || 'your last word'}${a.kind === 'copy' ? '. The text you copied is not changed by this' : ''}` });
    } catch (e) { fail(e); if (e.status === 409 || e.status === 400) load(); } finally { acting = false; }
  }
  function toDeck(r) {
    if (!/^https?:\/\//.test(r.deck || '')) return;
    window.open(r.deck, '_blank', 'noopener,noreferrer');
    notice = { text: 'Opened in Deck. Once you answer there, the next check takes it off your list' };
    draw();
  }
  async function check() {
    if (checking || !projects.length) return;
    checking = true;
    notice = null;
    drawAround();
    const first = !view.check, before = new Map(projects.flatMap(p => p.timeline).map(r => [r.id, r.group + r.shown]));
    const waited = projects.flatMap(p => [...p.need, ...p.unclear, ...p.copied]).map(r => r.id);
    // Something that is back is marked until its owner says more, and that is no news each time.
    const news = r => r.news && r.news !== 'Back' || !r.act && ![r.id, ...(r.was || [])].some(id => before.get(id) === r.group + r.shown);
    let text;
    try {
      const v = await ask('check');
      checking = false;
      accept(v);
      const now = projects.flatMap(p => p.timeline), known = new Set(now.flatMap(r => [r.id, ...(r.was || [])]));
      const n = now.filter(news).length + waited.filter(id => !known.has(id)).length, need = projects.flatMap(p => p.need).length;
      text = { text: first ? `Checked. ${need ? nth(need, 'thing needs', 'things need') + ' you' : projects.every(p => p.bare) ? 'No board and no recent report was found' : 'Nothing needs you'}` : n ? `Checked. ${nth(n, 'thing is', 'things are')} new or changed` : 'Checked. Nothing changed' };
    } catch (e) {
      if (locked) return;
      text = { text: e.message, bad: true };
    }
    checking = false;
    if (text.bad || !notice?.bad) notice = text; // what became of your form matters more
    drawAround();
  }

  // ---- messages ----
  // The first draft says who said what. It adds no order that you did not give, and your
  // note only if you turn that on. It has no quotation marks, code or paths, because Thread
  // leaves such parts out when it reads the conversation again.
  const plain = s => s.replace(/[“”"`]/g, '');
  const bareTitle = r => plain(r.title).replace(/[.?!…]+$/, '');
  const words = r => ended(plain(r.quote || r.title));
  const asks = ['ask', 'need', 'follow-up', 'deadline'];
  const INTENT = { reply: 'Answer', question: 'Question', job: 'Job' };
  const usual = r => r.items || r.group === 'cover' || r.group === 'away' ? ['job'] : asks.includes(r.type) && r.group !== 'unclear' && r.news !== 'Back' ? ['reply', 'question', 'job'] : ['question', 'job'];
  // A kind that you typed in stays, also if it is not usual for the item any more.
  const intentsOf = r => [...new Set([...usual(r), ...Object.keys(typed('msg')[r.id]?.text || {})])];
  const reportName = r => `Deck report from ${fmtDate(r.date)}${r.place ? ` in ${r.place}` : ''}`;
  const boardName = r => r.place ? `the board of ${r.place}` : `the ${r.project.name} board`;
  // Only the lead's own conversation can be told “you wrote”. Words that the message has
  // already are not said twice, and a little of what stood next to them helps to find them.
  function told(x, title) {
    const when = fmtDate(x.date), same = title && bareTitle(x) === title && words(x) === ended(title);
    const near = x.nearby && x.nearby.length <= 240 ? ended(plain(x.nearby)) : '';
    if (same && x.from === 'Lead') return `You wrote that on ${when}. ${near && 'You also wrote: ' + near}`.trim();
    if (same && x.from === 'User message') return `A message to you on ${when} said that. ${near && 'It also said: ' + near}`.trim();
    if (x.from === 'Lead') return `You wrote on ${when}: ${words(x)}`;
    if (x.from === 'User message') return `A message to you on ${when} said: ${words(x)}`;
    if (x.from === 'Board') return `${boardName(x).replace(/^t/, 'T')} from ${when} says: ${words(x)}`;
    return `The ${reportName(x)} says: ${words(x)}`;
  }
  function context(r) {
    const x = newest(r), when = fmtDate(r.date);
    if (r.news === 'Back') {
      const mine = r.said.filter(y => y.act.kind === 'done' || y.act.kind === 'fix').at(-1);
      return [r.place && `This is about ${r.place}.`, mine && `I had this down as ${mine.act.kind === 'done' ? 'done' : 'corrected'} on ${fmtDate(mine.date)}.`, x ? told(x) : 'It has changed since.'].filter(Boolean).join(' ');
    }
    if (r.type === 'check') return (r.refs || []).map(id => records.get(id)).filter(Boolean).sort(order).reverse().map(told).join('\n');
    if (r.from === 'Board') return r.type === 'need' ? `The entry on ${boardName(r)} is from ${when}${r.group === 'unclear' ? ' and may be out of date' : ''}.` : `This is on ${boardName(r)} from ${when}.`;
    if (r.kind === 'Answered') return `I answered this in Deck${r.place ? ` for ${r.place}` : ''}. ${plain(r.why)}`;
    if (r.from === 'Deck report') return ['decision', 'question'].includes(r.type) && waits(r) && r.group !== 'unclear' ? `The ${reportName(r)} waits for an answer.` : `This is in the ${reportName(r)}.`;
    return told(r, bareTitle(r));
  }
  const CARE = 'Check the result yourself. Ask me before you publish, delete or spend anything.';
  // Items of several boards are told apart by the name of their checkout.
  const settled = items => items.map(x => ({ x, start: `- ${bareTitle(x)}${items.some(y => y.place !== items[0].place) ? ` (${x.place})` : ''}: ` }));
  const settledLines = items => settled(items).map(({ x, start }) => start + (x.fixed ? 'out of date' : 'done')).join('\n');
  function draft(r, intent) {
    if (r.items) return `I closed these. Please make ${boardsOf(r, r.items)} match, and change nothing else.\n\n${settledLines(r.items)}`;
    if (r.group === 'cover') return `Please bring ${boardName(r)} up to date. List what is finished, what is next and what waits for me. Change only the board.\n\n${ended(r.old)}`;
    const title = bareTitle(r), back = r.news === 'Back';
    if (r.group === 'away') { // only what stands on a board can be made to match there
      const now = r.fixed ? 'out of date' : { 'You confirmed': 'confirmed', 'You lifted': 'no longer in force' }[r.kind] || 'done';
      const match = r.from === 'Board' && r.type !== 'outcome' ? `Please make ${boardName(r)} match, and change nothing else.` : context(r);
      return `This is ${now}: ${title}.\n\n${match}${r.fixed ? '\n\nWhat is true: ' : match.startsWith('Please') ? '' : '\n\nWhat I want you to do: '}`;
    }
    if (intent === 'reply') return `${r.type === 'ask' ? `You asked on ${fmtDate(r.date)}: ${words(r)}` : `This waits for me: ${title}.\n\n${context(r)}`}\n\nMy answer: `;
    if (intent === 'question') {
      const open_ = r.kind === 'Answered' ? 'Did you use my answer to this' : back && !asks.includes(r.type) || r.type === 'blocker' ? 'Is this still a problem' : [...asks, 'decision', 'question'].includes(r.type) ? 'Is this still open' : ['hold', 'intent'].includes(r.type) ? 'Did you keep to this' : r.type === 'card' ? 'Is this still planned' : r.type === 'unverified' ? 'Was this checked since' : r.type === 'check' ? 'What is the state of this' : 'Is this still true';
      return `${open_}: ${title}?\n\n${context(r)}\n\nPlease look, and answer with what you find. Change nothing yet.`;
    }
    // Only a failure or a limit says by itself what the job is. For the rest you say it.
    const job = r.type === 'blocker' ? 'Please fix this' : ['hold', 'intent'].includes(r.type) && !back ? 'Please keep to this' : '';
    return job ? `${job}: ${title}.\n\n${context(r)}\n\n${CARE}` : `About this: ${title}.\n\n${context(r)}\n\n${CARE}\n\nWhat I want you to do: `;
  }
  function boardsOf(r, items) {
    const places = [...new Set(items.map(x => x.place))];
    return places.length > 1 ? `the boards of ${places.join(' and ')}` : boardName({ ...r, place: places[0] });
  }
  const BLANK = /(My answer|What I want you to do|What is true):\s*$/;
  function drafted(r) {
    const d = drafts.msg[r.id] ||= { intent: usual(r)[0], text: {} };
    if (!d.edited) Object.assign(d, origins(r));
    if (!intentsOf(r).includes(d.intent)) d.intent = usual(r)[0];
    return d;
  }
  const AGAIN = 'This changed after you wrote that. Check if your words still fit.';
  // Each kind of message is its own draft, so each keeps what it was written about.
  const outdated = (d, r) => !!d.seen?.[d.intent] && d.seen[d.intent] !== r.shown;
  const wrote = (d, r) => { d.edited = true; (d.seen ||= {})[d.intent] = r.shown; };
  // The first try to save such words only asks you to look.
  function looked(d, r, warn, area) {
    if (!outdated(d, r)) return true;
    d.seen[d.intent] = r.shown;
    warn.textContent = 'This changed after you wrote that. If your words still fit, do that once more.';
    area.focus();
    return false;
  }
  const listOf = r => (r.items || []).map(x => x.shown).join();
  // A closed item counts as told only while its own line stands in the message.
  function stillNamed(text, items) {
    const list = settled(items), starts = list.map(l => l.start).sort((a, b) => b.length - a.length), lines = text.split('\n').map(l => starts.find(s => l.startsWith(s)));
    return list.filter(({ start }) => { const i = lines.indexOf(start); if (i < 0) return false; lines[i] = ''; return true; }).map(l => l.x);
  }
  const grow = t => { t.style.height = 'auto'; t.style.height = Math.min(t.scrollHeight + 2, innerHeight * .5) + 'px'; };
  const tickBox = (yes, change, ...label) => el('label', 'ib-ride', Object.assign(el('input'), { type: 'checkbox', checked: yes, onchange: e => change(e.target.checked) }), span('', ...label));

  function messageForm(r) {
    const p = r.project, d = drafted(r), others = r.items ? [] : (p.board?.items || []).filter(x => x.id !== r.id);
    const old = d.edited && r.items && d.list !== listOf(r), stale = outdated(d, r);
    const area = named(el('textarea', 'ib-text'), 'Message'), warn = el('p', 'ib-warn', old ? 'The list changed after you wrote this. Compare it with the items above, or start again.' : stale ? AGAIN : '');
    warn.setAttribute('role', 'alert');
    area.value = d.text[d.intent] ?? draft(r, d.intent);
    area.addEventListener('input', () => { d.text[d.intent] = area.value; wrote(d, r); d.list = listOf(r); grow(area); warn.textContent = ''; tail(); });
    const again = change => { change(); draw('form'); };
    const fills = () => /What is true:\s*$/.test(area.value); // the note goes where it is asked for
    const extra = () => (d.note && r.note ? fills() ? ' ' + ended(r.note) : `\n\nWhat I know: ${ended(r.note)}` : '') + (d.ride && others.length ? `\n\nI also closed these. Please make ${boardsOf(r, others)} match.\n${settledLines(others)}` : '');
    const body = () => area.value.trimEnd() + extra();
    const more_ = el('pre', 'ib-extra'), tail = () => { more_.textContent = extra().trim(); more_.hidden = !more_.textContent; };
    tail();
    const kinds = named(div('ib-intents', ...intentsOf(r).map(k => active(button('', () => again(() => { d.intent = k; }), INTENT[k]), k === d.intent))), 'Kind of message');
    async function finish() {
      const blank = area.value.match(BLANK)?.[1];
      if (blank && !(d.note && r.note && fills()) || !area.value.trim()) {
        warn.textContent = { 'My answer': 'Write your answer first.', 'What I want you to do': 'Write what you want done first.', 'What is true': r.note ? 'Write what is true first, or add your note.' : 'Write what is true first.' }[blank] || 'The message is empty.';
        return area.focus();
      }
      if (acting || !looked(d, r, warn, area)) return;
      const text = body(), sent = d.text[d.intent];
      if (!await copy(text, area)) { warn.textContent = 'The browser did not allow copying. Select the text and copy it yourself.'; return; }
      const closed = r.items ? stillNamed(text, r.items) : d.ride ? others : [];
      const got = await say(r, 'copy', { text, intent: d.intent, told: closed.map(x => ({ id: x.id, shown: x.shown })) });
      if (!got) { const w = find('.ib-form .ib-warn', box); if (w?.textContent) w.textContent = 'The text is copied. ' + w.textContent; return; }
      if (d.text[d.intent] === sent) { delete d.text[d.intent]; delete d.seen?.[d.intent]; } // you may have typed on meanwhile
      const rest = Object.keys(d.text); // of another kind
      if (rest.length) d.intent = rest.includes(d.intent) ? d.intent : rest[0]; else delete drafts.msg[r.id];
      settle(r, got, `Copied. Paste it into the session of ${p.lead ? 'the lead' : 'an agent'} of ${p.name}`, listed(r));
    }
    const form = named(el('form', 'ib-form',
      div('ib-to', span('ib-dim', 'To'), span('ib-target', el('b', '', p.lead ? 'The lead' : 'An agent'), span('', 'of ' + p.name))),
      kinds.childElementCount > 1 && kinds, area,
      r.note && tickBox(!!d.note, v => again(() => { d.note = v; }), 'Add my note'),
      others.length > 0 && tickBox(!!d.ride, v => again(() => { d.ride = v; }), `Also ask for the board to match ${nth(others.length, 'item', 'items')} you closed`), more_, warn,
      div('ib-acts', button('ib-act ib-go', finish, 'Copy message', key('⌘↵')), button('ib-act ib-plain', back, 'Close', key('Esc')), (old || stale) && button('ib-act ib-plain', () => again(() => { // only this kind of message
        delete d.text[d.intent]; delete d.seen?.[d.intent];
        if (!Object.keys(d.text).length) delete drafts.msg[r.id];
      }), 'Start again')),
      r.can.o && el('p', 'ib-hint', 'This only writes to the agent. To answer the question itself, use Answer in Deck.'),
      el('p', 'ib-hint', `Paste it into the session yourself. Thread does not see if it was sent${listed(r) ? '' : ', so the item is back on your list at the next check'}.`)), 'Message');
    form.addEventListener('submit', e => e.preventDefault());
    form.submitNow = finish;
    return form;
  }
  async function copy(text, area) {
    try { await navigator.clipboard.writeText(text); return true; } catch { /* the older way below */ }
    const t = el('textarea');
    t.value = text;
    document.body.append(t);
    t.select();
    let ok = false;
    try { ok = document.execCommand('copy'); } catch { /* said by the caller */ }
    t.remove();
    area?.focus();
    return ok;
  }
  function fixForm(r) {
    const d = drafts.fix[r.id] || { ...origins(r), text: r.note || '', keep: !!r.keep };
    const touched = () => { wrote(d, r); drafts.fix[r.id] = d; }, stale = outdated(d, r);
    const area = el('textarea', 'ib-text ib-short'), warn = el('p', 'ib-warn', stale ? AGAIN : '');
    area.value = d.text;
    area.placeholder = waits(r) ? 'For example: we settled on 4 dollars on Dec 26' : r.type === 'card' ? 'For example: this was finished on Dec 28' : 'For example: it fails on the older phone';
    warn.setAttribute('role', 'alert');
    area.addEventListener('input', () => { d.text = area.value; warn.textContent = ''; grow(area); touched(); });
    const choice = (keep, name) => el('label', '', Object.assign(el('input'), { type: 'radio', name: 'keep', checked: d.keep === keep, onchange: () => { d.keep = keep; touched(); } }), name);
    const finish = () => { if (!area.value.trim()) { warn.textContent = 'Write what is true, in your own words.'; return area.focus(); } if (looked(d, r, warn, area)) correct(r, area.value.trim(), !!r.sides && d.keep); };
    const where = { Board: 'The board keeps its words until someone changes it there.', 'Deck report': 'Deck still waits for its own answer.' }[r.from] || 'The conversation stays as it is.';
    const form = named(el('form', 'ib-form', el('label', 'ib-label', 'What is actually true?', area), r.sides && named(div('ib-after', choice(false, r.sides[0]), choice(true, r.sides[1])), 'After this'), warn,
      div('ib-acts', button('ib-act ib-go', finish, 'Save', key('⌘↵')), button('ib-act ib-plain', back, 'Close', key('Esc')), stale && button('ib-act ib-plain', () => { delete drafts.fix[r.id]; draw('form'); }, 'Start again')),
      el('p', 'ib-hint', `Your words stay with this item in later checks. ${where}`)), 'Correct');
    form.addEventListener('submit', e => e.preventDefault());
    form.submitNow = finish;
    return form;
  }
  const formOrActions = r => state.form === 'msg' ? messageForm(r) : state.form === 'fix' ? fixForm(r) : actions(r);

  // ---- reading ----
  const voice = (who, r, text, near, last) => div('ib-voice' + (last ? ' ib-newest' : ''), span('ib-who', who, span('ib-date', `${fmtDate(r.date)}${r.clock ? ', ' + stamp(r) : ''}`)), el('p', '', text), near && el('p', 'ib-near', 'Also there: ' + near));
  // Your own part of a message, without what was drafted around it.
  function said(a) {
    if (a.kind === 'fix') return a.note || 'You corrected this. Your words are not kept any more.';
    if (a.kind === 'done') return { 'You confirmed': 'Confirmed.', 'You lifted': 'This no longer applies.' }[a.said] || 'This is done.';
    if (a.kind === 'open') return 'This is still open.';
    if (!a.text) return 'You copied a message.';
    const text = a.text.split('\n\nI also closed these.')[0];
    for (const mark of ['My answer: ', 'What I want you to do: ', 'What is true: ']) if (text.includes(mark)) return 'Copied: ' + text.split(mark).at(-1).trim();
    return 'Copied: ' + text.split('\n\n')[0];
  }
  const bare = t => plain(t).replace(/[.?!…]+$/, '').trim();
  // Everything said about this item, oldest first.
  function voices(r) {
    const x = newest(r), list = r.said.map(y => ['You', y, said(y.act), '']);
    if (x) list.push([x.from, x, x.quote || x.title, x.nearby]);
    list.sort((a, b) => order(b[1], a[1])).splice(0, Math.max(0, list.length - 5));
    if (r.nearby || r.quote && bare(r.quote) !== bare(r.title)) list.unshift([r.from, r, r.quote || r.title, r.nearby]);
    return list.length ? div('ib-voices', ...list.map((v, i) => voice(...v, i === list.length - 1))) : null;
  }
  const evidence = r => [...r.links].filter(x => !x.act).sort(order).reverse();
  function details(r) {
    return div('ib-evidence', ...evidence(r).map(x => el('blockquote', '', el('p', '', x.quote || x.title), x.nearby && el('p', 'ib-near', 'Also there: ' + x.nearby), el('footer', '', origin(x), ' ', button('ib-link', () => historyFor(r.project, x.id, r.id), 'In timeline')))));
  }
  function evidenceButton(r) {
    const shown = timeline ? state.expanded : state.proof, n = evidence(r).length;
    if (!n) return null;
    const b = button('ib-act', toggleEvidence, (shown ? 'Hide ' : 'Show ') + nth(n, 'linked record', 'linked records'), key('↵'));
    b.setAttribute('aria-expanded', String(!!shown));
    return b;
  }
  const title = r => r.type === 'check' ? 'To check: ' + r.title : r.title;
  function relatedStrip(r) {
    if (!r.links.size) return null;
    const few = [r, ...[...r.links].sort(order).slice(0, 4)].sort(order).reverse(), block = div('ib-related', el('h3', '', 'Related history'));
    for (const x of few) block.append(button('ib-history', () => historyFor(r.project, x.id, r.id), span('ib-date', fmtDate(x.date)), marker(x), span('', x === r ? `${source(r)}: this item` : title(x))));
    return block;
  }
  const toHistory = (p, r) => button('ib-act', () => historyFor(p, r?.id), narrow.matches ? 'Timeline' : p.name + ' timeline', key('H'));
  const why = r => [r.why && el('p', 'ib-explain', r.why), r.lines?.length && div('ib-lines', ...r.lines.map(l => el('p', 'ib-hint', l)))];
  function readItem(r) {
    const p = r.project;
    if (r.group === 'cover') return div('ib-copy', el('h2', '', p.need.length ? 'Coverage' : noRequest(p)), el('p', 'ib-explain', p.limit ? view.check ? `${ended(p.limit)} Something could be missing here.` : 'Check now reads what you added.' : 'No gaps were found in what you added.'),
      ...why(r), r.old && el('p', 'ib-explain', r.old), formOrActions(r), !state.form && div('ib-acts', !view.check && checkButton('ib-act ib-go'), toHistory(p)), !state.form && sources(p));
    if (r.items) return div('ib-copy', el('h2', '', r.title), ...why(r), el('ul', 'ib-closed', ...r.items.map(x => el('li', '', button('', () => x.deck ? toDeck(x) : historyFor(p, x.id, x.id), icon(x.deck ? 'link' : 'tick'), span('', x.title), span('ib-dim', x.deck ? 'Open in Deck' : x.note || (x.place ? 'Board of ' + x.place : x.fixed ? 'You corrected it' : 'You said done')))))), formOrActions(r));
    const copy = div('ib-copy', div('ib-top', el('h2', '', r.title), el('p', 'ib-origin', `${r.kind}. ${origin(r)}`)), ...why(r), voices(r), formOrActions(r));
    if (state.form) return copy;
    copy.append(...[relatedStrip(r), div('ib-acts', evidenceButton(r), toHistory(p, r)), state.proof && details(r)].filter(Boolean));
    return copy;
  }
  const sources = p => div('ib-sources', el('h3', '', 'What is read'), ...p.read.map(s => div('', el('p', s.bad ? 'ib-news' : '', el('b', '', s.label), ' ', s.state), ...s.notes.map(n => el('p', 'ib-hint', n)))));
  function marker(r) {
    const kind = status(r), a = r.act || r.said.at(-1)?.act;
    return span('ib-mark ib-' + kind, kind === 'you' ? icon({ done: 'tick', fix: 'pen', copy: 'send', open: 'undo' }[a?.kind] || 'tick') : kind === 'done' ? icon('tick') : null);
  }
  function connected(r) { const a = anchor(); return a && r.project === a.project && (r === a || a.links.has(r)); }
  function timeButton(r) {
    const yes = connected(r), is = r === current;
    const b = button('ib-event', () => go({ ...state, form: '', event: r.id, expanded: is && state.expanded ? '' : '1' }), marker(r), span('ib-event-label', span('ib-cut', title(r)), yes && icon('link')), span('ib-stamp', stamp(r)), span('ib-event-kind ib-cut', r.kind));
    b.dataset.event = r.id;
    if (yes) b.classList.add('ib-linked');
    return active(b, is);
  }
  function timelineList() {
    const list = div('ib-scroll ib-events');
    let date;
    if (!visible.length) list.append(el('p', 'ib-empty', timeline.timeline.length ? 'No records match this filter.' : 'Nothing was read yet.'));
    for (const r of visible) {
      if (date !== r.date) { date = r.date; list.append(el('h3', 'ib-day', fmtDate(date, true))); }
      list.append(timeButton(r));
      if (narrow.matches && r === current && state.expanded) list.append(div('ib-inline', readEvent(r)));
    }
    relaid.disconnect();
    for (const x of [list, ...many('.ib-inline', list)]) relaid.observe(x);
    return list;
  }
  function timeControls() {
    const nav = named(el('nav', 'ib-filters'), 'Timeline filters');
    for (const [id, name] of Object.entries(filters)) {
      const n = id === 'all' ? timeline.timeline.length : timeline.timeline.filter(r => status(r) === id).length;
      if (id !== 'all' && !n) continue;
      const b = button('', () => filter(id), id !== 'all' && span('ib-mark ib-' + id, id === 'done' ? icon('tick') : id === 'you' ? icon('pen') : null), name, num(n));
      b.dataset.filter = id;
      nav.append(active(b, state.filter === id));
    }
    return div('ib-time-controls', div('ib-time-note', checkedLabel()), nav);
  }
  function readEvent(r) {
    const a = r.act, s = subject(r);
    const text = !a ? '' : a.kind === 'copy' ? a.text || 'The text is not kept any more.' : a.kind === 'fix' ? a.note || 'Your words are not kept any more.' : a.kind === 'open' ? 'You brought this back.' : a.said === 'You confirmed' ? 'You confirmed this.' : 'You said so. Nothing else confirms it.';
    // Something that stands for another entry is acted on together with it, so both are shown.
    const both = s !== r && [el('p', 'ib-explain', s.newer === r.id ? `You had closed “${s.title}”, and this speaks against it. What you do here is about both.` : 'The same words are on another board. What you do here is about both.'), voices(s)];
    const copy = div('ib-copy', !narrow.matches && div('ib-top', el('h2', '', r.title), el('p', 'ib-origin', `${r.kind}. ${origin(r)}`)), ...(a ? [el('p', 'ib-explain ib-words', text)] : [...why(r), ...(both || [voices(r)])]));
    if (!a) copy.append(...[formOrActions(s)].filter(Boolean));
    else if (a.last) copy.append(div('ib-acts', button('ib-act', () => undo(a), icon('undo'), 'Undo this', key('Z')), el('p', 'ib-hint', a.kind === 'copy' ? 'This changes Thread only.' : 'The item then stands as it did before.')));
    else copy.append(el('p', 'ib-hint', 'You said something newer about this, so undo that first.'));
    if (state.form) return copy;
    copy.append(...[relatedStrip(r), !a && evidenceButton(r) && div('ib-acts', evidenceButton(r)), !a && state.expanded && details(r)].filter(Boolean));
    return copy;
  }
  function toggleEvidence() {
    if (!current) return;
    if (timeline) return go({ ...state, expanded: state.expanded ? '' : '1' }, false, 'proof');
    if (narrow.matches && !state.detail) return go({ ...state, detail: '1' });
    if (listed(selected) || !evidence(selected).length) return;
    go({ ...state, proof: state.proof ? '' : '1', detail: '1' }, false, 'proof');
  }
  const filter = id => go({ ...state, filter: id, expanded: '', form: '' }, true);

  function toast() {
    if (!notice) return null;
    const n = notice, mine = n.n && records.get('y' + n.n);
    const of = !n.bad && byProject(n.pid), fresh = n !== popped;
    popped = n;
    const node = div('ib-toast' + hue(of) + (n.bad ? ' ib-bad' : '') + (fresh ? ' ib-fresh' : ''), of && span('ib-tile', icon('tick')), span('', n.text), mine?.act.last && button('ib-link', () => undo(mine.act), 'Undo', !current?.act && key('Z')),
      n.to && records.has(n.to) && button('ib-link', () => { const r = records.get(n.to); notice = null; historyFor(r.project, r.id, r.id); }, 'Show it'),
      mine && button('ib-link', () => { notice = null; go(onTimeline(state, mine.project, mine.id, records.get(n.item) && !listed(records.get(n.item)) ? n.item : '')); }, 'Timeline'));
    return node;
  }
  const LOST = 'You typed something that does not fit its item any more. It is not saved';
  function rescue() {
    if (!lost.length) return null;
    return div('ib-toast ib-bad', span('', LOST),
      button('ib-link', async () => { const all = [...lost], ok = await copy(all.join('\n\n')); if (ok) lost = lost.filter(t => !all.includes(t)); notice = { text: ok ? 'Copied what you typed' : 'The browser did not allow copying', bad: !ok }; draw(); }, 'Copy it'),
      button('ib-link', () => { lost = []; draw(); }, 'Forget it'));
  }
  // The button that says so is not there in a narrow window.
  const news = () => checking && narrow.matches ? el('p', 'ib-hint', 'Checking…') : toast();
  function foot() {
    const node = div('ib-foot', rescue(), news()), a = timeline && anchor();
    if (a && a.project === timeline) node.append(button('ib-return-item', () => go(itemsState()), icon('back'), icon('link'), span('ib-cut', 'Related to ', el('b', '', a.title)), span('ib-rel-count', `${visible.filter(connected).length} of ${timeline.timeline.filter(connected).length}`)));
    else if (!timeline && !scope && state.view !== 'gaps') {
      const n = projects.filter(p => p.limit).length;
      if (n && view.check) node.append(button('ib-limit-link', () => home('gaps'), icon('gaps'), `Coverage gaps in ${nth(n, 'project', 'projects')}`));
    }
    if (!narrow.matches) {
      const hint = (k, label) => span('', key(k), label), can = subject(current)?.can || {}, short = { r: 'message', b: 'bring back' };
      node.append(div('ib-keys', visible.length ? hint('J K', 'move') : null, ...['d', 'b', 'e', 'r'].filter(k => can[k]).map(k => hint(k.toUpperCase(), short[k] || can[k].toLowerCase())), current ? hint('H', timeline ? 'items' : 'timeline') : null, hint('A', 'projects')));
    }
    return node;
  }
  function firstRun() {
    return div('ib-lock', el('h1', '', icon('thread'), 'Thread'), el('p', '', 'No project is added yet. Thread reads only what you name, on this computer.'),
      el('pre', '', 'hdeck thread add --name Garden --checkout ~/git/garden'), el('p', '', 'The command shows what will be read and kept, and asks before it saves anything. This page then updates by itself.'), rescue());
  }
  function queue() {
    const list = timeline ? timelineList() : itemList();
    list.dataset.scroll = timeline ? 'time-' + timeline.id + state.filter : scope?.id || state.view;
    const column = div('ib-column ib-queue' + (scope ? ' ib-local' : '') + hue(timeline || scope), navHead(), timeline && timeControls(), list, foot());
    column.setAttribute('role', 'region');
    return named(column, timeline ? timeline.name + ' timeline' : scope ? scope.name + ' items' : views[state.view]);
  }
  // From the record that you came with, the thread runs to each one that belongs to it.
  let woven = '';
  const relaid = new ResizeObserver(() => { if (!locked && view) weave(); });
  function weave() {
    const list = find('.ib-events', box), a = list && anchor(), name = a ? timeline.id + a.id : '', fresh = name !== woven;
    woven = name;
    const rows = a ? many('.ib-linked', list) : [], from = rows.find(b => b.dataset.event === a.id);
    if (!from || rows.length < 2) return;
    const middle = b => b.offsetTop + find('.ib-mark', b).offsetTop + 9, y = middle(from), ends = rows.filter(b => b !== from).map(middle);
    let svg = find('.ib-weave', list); // one that is here only follows its rows
    if (!svg) {
      svg = glyph.cloneNode(false);
      svg.removeAttribute('viewBox');
      svg.setAttribute('class', 'ib-weave' + (fresh ? ' ib-fresh' : ''));
      svg.append(...ends.map(() => glyph.firstElementChild.cloneNode()));
      list.append(svg);
    }
    svg.style.height = Math.max(y, ...ends) + 2 + 'px';
    ends.forEach((to, i) => {
      const out = 53 - Math.min(52, 22 + Math.abs(to - y) / 7);
      svg.children[i].setAttribute('d', `M53 ${y}C${out} ${y} ${out} ${to} 53 ${to}`);
      svg.children[i].setAttribute('pathLength', '1');
    });
  }
  const keepScroll = () => { for (const x of many('[data-scroll]', box)) scroll.set(x.dataset.scroll, x.scrollTop); };
  function putScroll() {
    for (const x of many('[data-scroll]', box)) x.scrollTop = scroll.get(x.dataset.scroll) || 0;
    // What you chose stays in sight, also in the lists that only scroll in a small window.
    for (const x of many(':is(.ib-projects,.ib-filters,.ib-navhead .ib-views) [aria-current]', box)) x.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    const row = find('.ib-scroll button[aria-current]', box);
    if (row) row.scrollIntoView({ block: 'nearest' });
    return row;
  }
  // One lasting place tells a screen reader what the bar below the list says.
  const heard = find('#heard');
  let spoken, popped, rescued = 0;
  function announce() {
    if (spoken === notice && rescued === lost.length) return;
    heard.textContent = [lost.length > rescued && ended(LOST), notice?.text].filter(Boolean).join(' ');
    spoken = notice; rescued = lost.length;
  }
  // A narrow window that shows one item has no other place for news.
  const readerFoot = () => (checking || notice || lost.length > 0) && div('ib-foot', rescue(), news());
  // All but the reader, for what changes while you read or write there.
  function drawAround() {
    announce();
    const column = find('.ib-queue', box), side = find('.ib-rail', box), held = document.activeElement?.closest('.ib-reader') ? document.activeElement : null;
    if (!projects.length || !column && !narrow.matches) return draw();
    keepScroll();
    if (!column) { const reader = find('.ib-reader', box), foot = readerFoot(); find('.ib-foot', reader)?.remove(); if (foot) reader.append(foot); }
    if (side) { const now = rail(); side.replaceWith(now); now.scrollTop = scroll.get('rail') || 0; }
    if (column && find('.ib-form', column)) find('.ib-foot', column)?.replaceWith(foot());
    else if (column) { column.replaceWith(queue()); weave(); const row = putScroll(); if (!held && !dialog.open) row?.focus({ preventScroll: true }); }
  }
  function draw(focus) {
    if (locked || !view) return;
    announce();
    if (!projects.length) return box.replaceChildren(firstRun());
    keepScroll();
    const slim = narrow.matches, onlyReader = slim && !timeline && state.detail && selected, shell = div('ib-deck' + (timeline ? ' ib-time' : ''));
    if (!onlyReader) shell.append(queue());
    if (!slim || onlyReader) {
      const header = timeline ? div('ib-head' + hue(timeline), el('h2', '', current ? fmtDate(current.date, true) : 'Timeline'), current && span('ib-date', stamp(current))) : selected ? heading(selected.project, selected) : div('ib-head');
      const detail = current ? timeline ? readEvent(current) : readItem(current) : div('ib-copy', el('h2', '', view.check ? 'Nothing selected' : 'Not checked yet'), el('p', 'ib-explain', emptyText()), !view.check && div('ib-acts', checkButton('ib-act ib-go')));
      shell.append(div('ib-column ib-reader' + hue(timeline || selected?.project), header, div('ib-scroll ib-read', detail), onlyReader && readerFoot()));
    }
    box.replaceChildren(...(slim ? [shell] : [rail(), shell]));
    weave();
    const row = putScroll(), area = find('.ib-form .ib-text', box);
    if (dialog.open) return;
    if (area) {
      grow(area);
      area.focus({ preventScroll: true });
      area.setSelectionRange(area.value.length, area.value.length);
      find('.ib-form', box).scrollIntoView({ block: 'nearest' });
      return;
    }
    if (focus === 'proof') find('.ib-evidence', box)?.scrollIntoView({ block: 'nearest' });
    const to = row && row.closest('.ib-queue') ? row : find('.ib-main-do, .ib-do button, .ib-copy h2', box);
    if (to) { if (to.tagName === 'H2') to.tabIndex = -1; to.focus({ preventScroll: true }); }
  }

  // ---- dialogs ----
  const dialog = el('dialog', 'ib-dialog');
  document.body.append(dialog);
  function modal(name, content) {
    named(dialog, name);
    dialog.replaceChildren(div('ib-head', el('h2', '', name), div('ib-grow'), button('ib-act', () => dialog.close(), 'Close', key('Esc'))), content);
    if (!dialog.open) dialog.showModal();
  }
  function showProjects() {
    const list = div('ib-picker-list'), here = timeline || scope || selected?.project;
    for (const p of projects) list.append(active(button('ib-choice' + hue(p), () => { dialog.close(); showProject(p); }, tile(p), span('', p.name), span('ib-num', p.need.length ? p.need.length + ' for you' : noRequest(p)), span('ib-reason', subtitle(p))), p === here));
    modal('All projects', list);
    (find('[aria-current]', list) || find('button', list))?.focus();
  }
  function showKeys() {
    const facts = [['D', 'Say it is done, or confirm a report'], ['E', 'Correct it in your words'], ['R', 'Write a message to copy'], ['Z', 'Undo what the page names'], ['B', 'Bring back something closed'], ['O', 'Answer in Deck'], ['⌘ Return', 'Save, or copy the message'], ['G', 'Check now'],
      ['J / K', 'Next or previous row'], ['Return', 'Show the records'], ['H', 'Timeline and back'], ['A', 'Choose a project'], ['← / →', 'Switch views, projects or filters'], ['N / U / F', 'Needs you, Unclear or FYI'], ['C', 'Coverage'], ['Esc', 'Back']];
    modal('Shortcuts', div('ib-tools', narrow.matches && div('ib-acts', !checking && button('ib-act ib-go', () => { dialog.close(); check(); }, 'Check now'), checkedLabel()), el('dl', 'ib-facts', ...facts.flatMap(([a, b]) => [el('dt', '', a), el('dd', '', b)]))));
  }

  // ---- keys ----
  function move(n) {
    const row = visible[Math.max(0, Math.min(visible.length - 1, visible.indexOf(current) + n))];
    if (row && row !== current) go(timeline ? { ...state, event: row.id, expanded: '', form: '' } : { ...state, item: row.id, proof: '', form: '' }, true);
  }
  function across(step) {
    const next = (list, value) => list[(list.indexOf(value) + step + list.length) % list.length];
    notice = null;
    if (timeline) return filter(next(many('[data-filter]', box).map(b => b.dataset.filter), state.filter));
    if (scope) return showProject(next(projects, scope));
    go(lastOf(next(Object.keys(views), state.view)), true);
  }
  document.addEventListener('keydown', e => {
    if (e.isComposing || locked || !view || !projects.length) return;
    const form = find('.ib-form', box);
    if (form && !dialog.open && (e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); if (!e.repeat) form.submitNow(); return; }
    if (e.metaKey || e.altKey || e.ctrlKey) return;
    if (form && !dialog.open && e.key === 'Escape') { e.preventDefault(); return back(); }
    if (e.target.matches('textarea, input')) return;
    const k = e.key.length === 1 ? e.key.toLowerCase() : e.key;
    const step = ['j', 'ArrowDown'].includes(k) ? 1 : ['k', 'ArrowUp'].includes(k) ? -1 : 0;
    if (dialog.open) {
      const choices = many('.ib-choice', dialog);
      if (choices.length && step) { e.preventDefault(); choices[Math.max(0, Math.min(choices.length - 1, choices.indexOf(document.activeElement) + step))].focus(); }
      return;
    }
    if (k === 'Enter' && e.target.closest('a, button, summary') && !e.target.closest('.ib-scroll button[aria-current]')) return;
    const r = subject(current), can = form ? {} : r?.can || {};
    const run = step ? () => move(step) : {
      ...(form || !undoable() ? {} : { z: () => undo() }), ...Object.fromEntries(Object.keys(can).map(x => [x, () => act[x](r)])),
      Enter: toggleEvidence, Escape: back, a: showProjects, g: check, '?': showKeys, ArrowRight: () => across(1), ArrowLeft: () => across(-1), Home: () => move(-visible.length), End: () => move(visible.length),
      n: () => home('need'), u: () => home('unclear'), f: () => home('fyi'), h: () => timeline ? go(itemsState()) : selected && historyFor(selected.project),
      c: () => timeline || scope ? go({ project: (timeline || scope).id, item: (timeline || scope).cover.id, detail: '1' }) : home('gaps'),
    }[k];
    if (!run) return;
    e.preventDefault();
    if (!e.repeat || step) run();
  });
  function sync() {
    if (location.hash.startsWith('#code=')) return location.reload();
    if (locked || !view) return;
    if (dialog.open) dialog.close();
    const query = new URLSearchParams(location.hash.split('?')[1]);
    resolve(Object.fromEntries(keys.map(k => [k, query.get(k)])));
    draw();
  }
  narrow.addEventListener('change', () => draw());
  addEventListener('popstate', sync);
  start();
})();
