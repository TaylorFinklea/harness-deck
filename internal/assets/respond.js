/* harness-deck report page — posts the user's answers to interactive blocks
   (ask / decision / approval) back to the server, which records them in
   responses.json beside the report. window.HD_REPORT carries {project, run}.

   A control is a button with class "hd-respond" and data-block; it carries
   either data-value (choice/yes-no/approval) or data-input (the id of a text
   field to read). On success the page reloads so the block re-renders in its
   recorded-answer state, unless that would take what is filled in elsewhere. */
(function () {
  'use strict';

  var R = window.HD_REPORT || {};
  if (!R.project || !R.run) return; // standalone render — no server to post to

  // A link from Thread names the question that it is for. The server refuses the answer if
  // the report asks something else by now.
  var thread = new URLSearchParams(window.location.search).get('thread');

  // The panel names the question as this page shows it. The server refuses an answer to
  // words that changed since.
  function post(btn, value, note, values) {
    var panel = btn.closest('[data-asked]');
    var body = { block: btn.dataset.block, value: value, note: note || '', asked: panel ? panel.dataset.asked : '' };
    if (values && values.length) body.values = values;
    return fetch('/r/' + encodeURIComponent(R.project) + '/' +
        encodeURIComponent(R.run) + '/respond' + (thread === null ? '' : '?thread=' + encodeURIComponent(thread)), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    }).then(function (resp) {
      if (resp.ok) return;
      return resp.text().then(function (why) {
        var err = new Error('HTTP ' + resp.status);
        if (resp.status === 409) err.why = why.trim();
        throw err;
      });
    });
  }

  // filled says if a field holds something that a reload would take. live.js asks too.
  function filled(field) {
    return field.type === 'checkbox' ? field.checked : field.value.trim() !== '';
  }
  window.HDDrafts = function () {
    return Array.prototype.some.call(document.querySelectorAll('.hd-input, .hd-check'), filled);
  };

  // lock keeps an answer as it is while it is on its way. The text field keeps its focus.
  function lock(panel, on) {
    panel.querySelectorAll('.hd-respond, .hd-check').forEach(function (e) { e.disabled = on; });
    panel.querySelectorAll('.hd-input').forEach(function (e) { e.readOnly = on; });
  }

  // empty clears what was sent. Firefox fills the fields again by their order when the page is
  // loaded anew, so the note and the ticks would come back in another question, also if their
  // own fields were taken off the page before.
  function empty(panel) {
    panel.querySelectorAll('.hd-input').forEach(function (e) { e.value = ''; });
    panel.querySelectorAll('.hd-check').forEach(function (e) { e.checked = false; });
  }

  // showSaved puts a saved answer in the place of its controls, without a reload.
  function showSaved(panel, controls, answer, note) {
    var line = document.createElement('div'), value = document.createElement('b');
    line.className = 'ask-answered';
    line.setAttribute('role', 'status');
    value.textContent = answer;
    line.append('▸ saved ', value, note ? ' — ' + note : '');
    if (controls.contains(document.activeElement)) document.activeElement.blur(); // Safari says nothing of a field that is removed
    controls.replaceWith(line);
    var link = document.querySelector('.open-asks-list a[href="#' + panel.id + '"]');
    if (!link) return;
    link.closest('li').remove();
    document.querySelector('.open-asks-count').textContent =
      document.querySelectorAll('.open-asks-list li').length + ' unanswered';
  }

  // send keeps what was typed on the page until the answer is saved. If it is not, a line
  // under the controls says why. The buttons keep their own words, because Y and N look there.
  function send(btn, value, note, values) {
    var panel = btn.closest('.panel'), own = btn.innerHTML;
    var line = panel && panel.querySelector('.ask-failed');
    if (line) line.textContent = '';
    if (panel) lock(panel, true); else btn.disabled = true;
    btn.textContent = 'recording…';
    post(btn, value, note, values).then(function () {
      var controls = panel && panel.querySelector('.ask-controls');
      var field = document.activeElement; // a reload would send what is typed next to the keys
      var writing = field && field.matches('.hd-input') && panel && !panel.contains(field);
      if (panel) empty(panel);
      if (controls && (writing || window.HDDrafts())) showSaved(panel, controls, values ? values.join(', ') : value, note);
      else window.HDReload(true);
    }).catch(function (err) {
      btn.innerHTML = own;
      if (panel) lock(panel, false); else btn.disabled = false;
      if (line) line.textContent = 'Not saved. ' + (err.why || 'Try again.');
      console.error('harness-deck: respond failed', err);
    });
  }

  document.addEventListener('click', function (e) {
    var btn = e.target.closest('.hd-respond');
    if (!btn || btn.disabled) return;

    var panel = btn.closest('.panel');
    var noteEl = panel ? panel.querySelector('.hd-note') : null;
    var note = noteEl ? noteEl.value.trim() : '';

    // Multi-select path: collect checked .hd-check inputs within the panel.
    if (btn.dataset.multi) {
      var checked = panel ? panel.querySelectorAll('.hd-check:checked') : [];
      var values = [];
      checked.forEach(function (cb) { values.push(cb.value); });
      if (!values.length) {
        // Nothing checked — focus the first checkbox as a hint.
        var first = panel ? panel.querySelector('.hd-check') : null;
        if (first) first.focus();
        return;
      }
      send(btn, '', note, values);
      return;
    }

    // Single-value path (choice / yesno / text / decision / approval).
    var value = btn.dataset.value || '';
    if (btn.dataset.input) {
      var field = document.getElementById(btn.dataset.input);
      value = field ? field.value.trim() : '';
      if (!value) { if (field) field.focus(); return; }
    }

    send(btn, value, note);
  });
})();
