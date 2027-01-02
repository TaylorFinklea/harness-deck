// Keyboard triage. Lets a power user clear an inbox of asks/decisions/
// approvals without touching the mouse: the first unanswered block is
// auto-focused on load, digit keys pick options, y/n are shortcuts,
// Enter submits the highlighted choice, Tab skips ahead. The respond
// handler reloads the page after each submission, which naturally moves
// focus to the next unanswered block — so the inner loop is just
// "press digit, page reloads, press digit, …" until everything is
// answered.
//
// Coexists with vim-nav: only acts when (a) no input is focused and
// (b) VimNav reports NORMAL mode. Triage does not register its own
// vim-nav mode; it is just a contextual interpretation of normal keys
// when an unanswered ask is in focus.
(function () {
  // unansweredBlocks returns the .panel elements that still carry
  // active .ask-controls (i.e. response buttons haven't been replaced
  // by .ask-answered yet, by a reload or in place). Order matches document order.
  function unansweredBlocks() {
    var ctrls = document.querySelectorAll('.panel .ask-controls');
    var out = [];
    ctrls.forEach(function (c) {
      var panel = c.closest('.panel');
      if (panel) out.push(panel);
    });
    return out;
  }

  function buttons(panel) {
    return Array.prototype.slice.call(panel.querySelectorAll('.hd-respond'));
  }

  function input(panel) {
    // Only the text-mode ask's input is a navigable slot — NOT the optional
    // .hd-note field (which also carries .hd-input) on choice/yesno/decision/
    // approval panels. Matching .hd-input here would make `i` focus the note
    // and treat it as the primary input slot.
    return panel.querySelector('.ask-text-input');
  }

  /* activeItemIdx — which navigable slot on the focused panel is the
     "current" choice. For most asks this walks the response buttons.
     For text-mode asks the slot list is [input, submitButton] so h/l
     bounces between "type" and "send." Enter resolves to "focus input"
     or "click button" depending on which slot is active.

     Tracked in closure (not DOM) so re-renders don't lose it. */
  var activeItemIdx = 0;
  var shown = performance.now();

  // items returns the navigable slots for a panel. For a text-mode ask
  // (input + single submit button) the input is slot 0 and the button
  // is slot 1, so the natural arrival point is the input itself.
  function items(panel) {
    if (!panel) return [];
    var inp = input(panel);
    var btns = buttons(panel);
    if (inp && btns.length === 1 && btns[0].dataset.input) {
      return [inp, btns[0]];
    }
    return btns;
  }

  function setActiveItem(panel, idx) {
    if (!panel) return;
    var els = items(panel);
    if (!els.length) return;
    // Clamp without wrap — wrap on a 2-option ask feels disorienting;
    // explicit bounds make h/l visibly stop at the ends.
    idx = Math.max(0, Math.min(els.length - 1, idx));
    activeItemIdx = idx;
    els.forEach(function (e, i) {
      var on = i === idx;
      if (e.tagName === 'INPUT') e.classList.toggle('hd-item-active', on);
      else e.classList.toggle('hd-btn-active', on);
    });
    // Enter would press a button that kept the focus, and not the highlighted one.
    var own = document.activeElement;
    if (own && own.matches('.hd-respond') && own !== els[idx]) own.blur();
  }

  // release takes the focus from everything outside a question. Keys would still go to a
  // button or a field that kept it, and not to the question that is highlighted.
  function release(panel) {
    var own = document.activeElement;
    if (own && own !== document.body && !own.closest('#vim-prompt, [role="dialog"]') && !(panel && panel.contains(own))) own.blur();
  }

  function arm(panel) {
    document.querySelectorAll('.panel.ask-focused').forEach(function (p) {
      p.classList.remove('ask-focused');
    });
    document.querySelectorAll('.hd-btn-active').forEach(function (b) {
      b.classList.remove('hd-btn-active');
    });
    document.querySelectorAll('.hd-item-active').forEach(function (b) {
      b.classList.remove('hd-item-active');
    });
    release(panel);
    if (!panel) return;
    panel.classList.add('ask-focused');
    // Reset the highlighted slot to the first whenever the focused
    // panel changes. For a text-mode ask the first slot is the input
    // itself, so the natural next action is `i` (or `Enter`) to start
    // typing. For other modes it's option 1.
    setActiveItem(panel, Math.max(0, items(panel).indexOf(document.activeElement)));
  }

  function setFocus(panel) {
    arm(panel);
    if (!panel) return;
    // Scroll the focused panel into view without yanking the page if
    // it's already on-screen. Match the actual sticky chrome height,
    // including wrapped actions on phones.
    var r = panel.getBoundingClientRect();
    var inset = HDDom.chromeHeight() + 16;
    if (r.top < inset || r.bottom > window.innerHeight - 40) {
      window.scrollTo({ top: window.scrollY + r.top - inset, behavior: 'auto' });
    }
  }

  function focusedPanel() {
    return document.querySelector('.panel.ask-focused');
  }

  // viewport is the part of the page that is shown, which is smaller if it is zoomed in.
  function viewport() {
    return window.visualViewport || { offsetLeft: 0, offsetTop: 0, width: window.innerWidth, height: window.innerHeight, scale: 1 };
  }

  // between gives the top and the end of what the header and the status bar leave free of it.
  function between() {
    var bar = document.getElementById('status'), view = viewport(), end = view.offsetTop + view.height;
    return [Math.max(HDDom.chromeHeight(), view.offsetTop), bar ? Math.min(bar.getBoundingClientRect().top, end) : end];
  }

  // seen says if all of a control is in view, or at least its middle: not under the header or
  // the status bar, and not outside a page that is zoomed in.
  function seen(el, middle) {
    el = el.closest('label') || el;
    var box = el.getBoundingClientRect(), x = (box.left + box.right) / 2, y = (box.top + box.bottom) / 2;
    var view = viewport(), dx = middle ? 0 : box.width / 2 - 1, dy = middle ? 0 : box.height / 2 - 1;
    return [[x - dx, y], [x + dx, y], [x, y - dy], [x, y + dy]].every(function (at) {
      var inside = at[0] >= view.offsetLeft && at[0] <= view.offsetLeft + view.width &&
        at[1] >= view.offsetTop && at[1] <= view.offsetTop + view.height;
      var hit = inside && document.elementFromPoint(at[0], at[1]);
      return !!hit && el.contains(hit);
    });
  }

  // goOn gives the keys to another question if theirs is answered, or if nothing of it is in
  // view and it has no focus. That key answers nothing yet.
  function goOn() {
    var own = focusedPanel(), open = unansweredBlocks();
    if (!own || !open.length) return false;
    var done = open.indexOf(own) < 0, place = own.getBoundingClientRect(), free = between();
    if (!done && (own.contains(document.activeElement) || (place.bottom > free[0] && place.top < free[1]))) return false;
    var other = open.filter(function (panel) {
      return Array.from(panel.querySelectorAll('.hd-respond, .hd-check, .ask-text-input')).some(function (e) { return seen(e); });
    })[0];
    if (other) arm(other);
    else if (done) moveFocus(1);
    return !!other || done;
  }

  // mayPress is asked before a key presses a control. What is not in view is not pressed: the
  // page goes there, and the next key answers. A page that was just loaded takes none: it
  // loads anew after an answer, and nobody has read the next question.
  var tooLarge = null; // a control that does not fit, so its middle has to do
  function mayPress(el) {
    if (performance.now() - shown < 400) return false;
    if (seen(el) || (el === tooLarge && seen(el, true))) return true;
    var own = el.closest('.panel'), free = between();
    if (own !== focusedPanel()) arm(own);
    var face = el.closest('label') || el, box = face.getBoundingClientRect();
    window.scrollBy({ top: (box.top + box.bottom - free[0] - free[1]) / 2, behavior: 'auto' });
    if (!seen(el) && viewport().scale > 1) face.scrollIntoView({ block: 'center', inline: 'center' });
    tooLarge = seen(el) ? null : el;
    return false;
  }

  // A click without a pointer comes from a key: from one of the keys below, or from Enter or
  // Space on a button that has the focus, or from a screen reader. So all of them pass here.
  document.addEventListener('click', function (e) {
    var btn = e.detail === 0 && e.target.closest && e.target.closest('.hd-respond');
    if (!btn) return;
    if (!mayPress(btn)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      return;
    }
    // Brief visual confirmation. The respond handler reloads on
    // success, so this flash is mostly seen on slow networks or when
    // the action errors out.
    btn.classList.add('hd-btn-firing');
    setTimeout(function () { btn.classList.remove('hd-btn-firing'); }, 200);
  }, true);

  function moveFocus(dir) {
    var asks = unansweredBlocks();
    if (!asks.length) return;
    var cur = focusedPanel();
    var i = cur ? asks.indexOf(cur) : -1;
    var next = asks[((i + dir) + asks.length) % asks.length];
    if (!cur && dir < 0) next = asks[asks.length - 1];
    if (cur && i < 0) { // answered in place, so go on from there
      var above = asks.filter(function (p) { return p.compareDocumentPosition(cur) & Node.DOCUMENT_POSITION_FOLLOWING; }).length;
      next = asks[(dir > 0 ? above : above - 1 + asks.length) % asks.length];
    }
    setFocus(next);
  }

  // isMultiPanel returns true when the focused panel is a multi-select ask
  // (has .hd-check checkboxes — distinct from choice/yesno/text panels).
  function isMultiPanel(p) {
    return !!(p && p.querySelector('.hd-check'));
  }

  // toggleCheckN toggles the Nth .hd-check in the panel (1-indexed).
  function toggleCheckN(p, n) {
    if (!p) return false;
    var checks = Array.prototype.slice.call(p.querySelectorAll('.hd-check'));
    if (n < 1 || n > checks.length) return false;
    if (!mayPress(checks[n - 1])) return true;
    if (!checks[n - 1].disabled) checks[n - 1].checked = !checks[n - 1].checked; // not while it is saved
    return true;
  }

  // pickByIndex selects the Nth response button (1-indexed) of the
  // focused panel and clicks it. On a multi panel, digits toggle checkboxes
  // instead of auto-submitting.
  function pickByIndex(n) {
    var p = focusedPanel();
    if (!p) return false;
    if (isMultiPanel(p)) {
      return toggleCheckN(p, n);
    }
    var btns = buttons(p);
    if (n < 1 || n > btns.length) return false;
    btns[n - 1].click();
    return true;
  }

  // pickByValue clicks the one button that records exactly one of `vals`. Used by y and n,
  // which must never guess: in "Yes, deploy now" there is a "no" as well.
  function pickByValue(vals) {
    var p = focusedPanel();
    if (!p) return false;
    var hits = buttons(p).filter(function (b) { return vals.indexOf((b.dataset.value || '').trim().toLowerCase()) >= 0; });
    if (hits.length !== 1) return false;
    hits[0].click();
    return true;
  }

  // submitFocused — Enter outside a field. Three paths:
  //   0. Multi panel:                               click the [data-multi] submit button.
  //   1. Highlighted slot is the input (NORMAL):    focus the input,
  //      enter INSERT — symmetric to `i`.
  //   2. Highlighted slot is a button:              click it.
  function submitFocused() {
    var p = focusedPanel();
    if (!p) return;
    // Multi-select: Enter always fires the submit button, regardless of slot.
    if (isMultiPanel(p)) {
      var multiBtn = p.querySelector('.hd-respond[data-multi]');
      if (multiBtn) multiBtn.click();
      return;
    }
    var els = items(p);
    if (!els.length) return;
    var el = els[activeItemIdx] || els[0];
    if (el.tagName === 'INPUT') {
      if (!mayPress(el)) return;
      el.focus();
      el.select();
      return;
    }
    el.click();
  }

  // step moves the highlight.
  function step(dir) {
    var p = focusedPanel();
    if (!p || items(p).length < 2) return false;
    setActiveItem(p, activeItemIdx + dir);
    var own = document.activeElement; // Enter would still press this one
    if (own && own !== items(p)[activeItemIdx] && own.matches('button, a[href], summary')) own.blur();
    return true;
  }

  function focusInput() {
    var p = focusedPanel();
    if (!p) return false;
    var inp = input(p);
    if (!inp) return false;
    inp.focus();
    inp.select();
    return true;
  }

  function inIgnoredTarget(e) {
    var t = e.target;
    if (!t) return false;
    var tag = t.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || t.isContentEditable) {
      // Inputs swallow keys except Esc, which we still want to handle
      // to defocus the input and the ask.
      return e.key !== 'Escape';
    }
    return false;
  }

  document.addEventListener('keydown', function (e) {
    if (e.isComposing || e.keyCode === 229 || HDDialog.isOpen()) return; // 229: Safari, for a word that is confirmed
    // A key that is held down answers once.
    if (e.repeat && (focusedPanel() || e.target.matches('.hd-respond')) &&
        (e.key === 'Enter' || (/^[yn1-9]$/.test(e.key) && !HDDom.shortcutTarget(e.target, e.key)))) {
      e.preventDefault();
      return;
    }
    if (e.key === ' ' && e.target.matches('.hd-check') && !mayPress(e.target)) {
      e.preventDefault();
      return;
    }
    var plain = !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey;
    // Tab out of a written note stays with its question, so that Y answers that one and sends
    // the note. The next Tab goes on.
    if (plain && e.key === 'Tab' && e.target.matches('.hd-note') && e.target.value.trim()) {
      e.preventDefault();
      e.target.blur();
      return;
    }
    if (plain && e.key === 'Enter' && e.target.matches('.ask-text-input')) {
      e.preventDefault();
      e.target.closest('.panel').querySelector('.hd-respond[data-input]').click();
      return;
    }
    if (inIgnoredTarget(e)) return;
    if (e.key !== 'Escape' && HDDom.shortcutTarget(e.target, e.key)) return;
    // Esc always passes through the mode-check so it can clear the
    // ask-focused highlight (and blur a focused input as a fallback).
    // Without this, INSERT mode would lock triage out of its own Esc
    // handler.
    if (window.VimNav && VimNav.getMode && VimNav.getMode() !== 'NORMAL' && e.key !== 'Escape') return;

    // Allow modifier-only keystrokes (Cmd+R, etc.) to pass through.
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === 'n' && window.VimNav && VimNav.searching && VimNav.searching()) return; // next match
    if (/^(Enter|[yn1-9])$/.test(e.key) && goOn()) {
      e.preventDefault();
      return;
    }

    switch (e.key) {
      case 'Enter':
        if (focusedPanel()) { submitFocused(); e.preventDefault(); }
        return;
      case 'Tab': {
        if (!unansweredBlocks().length) return;
        moveFocus(e.shiftKey ? -1 : 1);
        e.preventDefault();
        return;
      }
      case 'h':
        if (step(-1)) e.preventDefault();
        return;
      case 'l':
        if (step(1)) e.preventDefault();
        return;
      case 'Escape': {
        // Two-stage Esc:
        //   1. INSERT (input focused)  → blur the input, leave the ask
        //      focused. The input remains the "active" slot so the
        //      next l/Enter walks naturally to the submit button.
        //      Mode flips back to NORMAL via the focusout listener.
        //   2. NORMAL (no input focused) → defocus the ask entirely.
        var inFocused = document.activeElement && document.activeElement.tagName === 'INPUT';
        if (inFocused) {
          document.activeElement.blur();
          // Don't clear ask-focused — first Esc just exits INSERT.
          return;
        }
        arm(null);
        return;
      }
      case 'i':
        // `i` focuses the text input on the current ask (enter INSERT).
        // `a` used to be an alias here but now means "archive this
        // report" page-wide (matches the inbox row binding); dropping
        // the alias clears the conflict.
        if (focusInput()) e.preventDefault();
        return;
      case 'w': {
        // What the question said when it was answered before.
        var wp = focusedPanel(), then = wp && wp.querySelector('.ask-then summary');
        if (then) { then.click(); e.preventDefault(); }
        return;
      }
      case 'y': {
        var yp = focusedPanel();
        if (yp && isMultiPanel(yp)) return; // digits/y/n don't auto-submit multi
        if (pickByValue(['yes', 'approved'])) e.preventDefault();
        return;
      }
      case 'n': {
        var np = focusedPanel();
        if (np && isMultiPanel(np)) return; // digits/y/n don't auto-submit multi
        if (pickByValue(['no', 'changes-requested'])) e.preventDefault();
        return;
      }
    }

    // Digit keys 1-9 pick the Nth response option. Skip 0 so it stays
    // available for vim's column-start convention.
    if (e.key >= '1' && e.key <= '9') {
      if (pickByIndex(parseInt(e.key, 10))) e.preventDefault();
    }
  });

  /* Swap the text-input's placeholder based on focus so it tells the
     user what to do in each mode:
       blurred + active slot:  "hit Enter to start typing"
       focused (INSERT):       "Enter to submit · Esc to exit"
     Falls back to whatever the server-rendered placeholder was if the
     data-placeholder-* attributes are missing (defensive). */
  document.addEventListener('focusin', function (e) {
    var t = e.target;
    if (!t || !t.classList || !t.classList.contains('ask-text-input')) return;
    if (t.dataset.placeholderFocus) t.placeholder = t.dataset.placeholderFocus;
  });
  document.addEventListener('focusout', function (e) {
    var t = e.target;
    if (!t || !t.classList || !t.classList.contains('ask-text-input')) return;
    if (t.dataset.placeholderBlur) t.placeholder = t.dataset.placeholderBlur;
  });

  // The keys follow the owner: they answer the question that was clicked, that has the focus, or
  // that a search or a jump went to. Safari focuses no button on a click, so clicks count too.
  function follow(e) {
    var panel = e.target.closest && e.target.closest('.panel');
    if (!panel || !panel.querySelector('.ask-controls')) return;
    if (panel !== focusedPanel()) arm(panel);
    release(panel);
    var slot = items(panel).indexOf(e.target.closest('.hd-respond, .ask-text-input'));
    if (slot >= 0) setActiveItem(panel, slot);
  }
  ['click', 'focusin', 'vim:goto'].forEach(function (name) { document.addEventListener(name, follow); });

  // A link to a question, in the open-asks banner or the contents, gives it the keys. At one that
  // is answered no question has them, because Y would answer another one than the owner went to.
  // The browser scrolls there by itself, and so knows where Back has to return to.
  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('a[href^="#"]');
    if (!a || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return; // this page stays where it is
    var panel = questionAt(a.getAttribute('href'));
    if (panel !== undefined) arm(panel);
  });

  var block = new URLSearchParams(location.search).get('block');
  function questionOf(id) {
    return unansweredBlocks().filter(function (panel) { return panel.dataset.blockId === id; })[0] || null;
  }

  // questionAt gives the question at a place on the page, null if it is answered, and undefined
  // if that place is no question.
  function questionAt(hash) {
    var panel = document.getElementById(hash.slice(1));
    if (!panel || !panel.matches('.panel[data-block-id]')) return undefined;
    return panel.querySelector('.ask-controls') ? panel : null;
  }

  // Back and Forward go to a question as a link does. Back at the address without one, the keys
  // go to the question that a notification opened, or to none.
  function atHash() {
    var panel = location.hash ? questionAt(location.hash) : questionOf(block);
    if (panel === undefined) return;
    if (panel !== focusedPanel()) arm(panel);
    release(panel);
  }
  window.addEventListener('hashchange', atHash);

  // respond.js loads the page anew after an answer, and live.js when the report changed. The
  // browser leaves the page where it was. After an answer the first open question has the keys,
  // whatever the address says. After a change they stay with their question if it says the same
  // as before.
  var KEPT = 'hd-question';
  window.HDReload = function (answered) {
    if (!answered && document.querySelector('.hd-respond:disabled')) return; // an answer is on its way
    var panel = focusedPanel();
    try {
      sessionStorage.setItem(KEPT, JSON.stringify([location.href, panel && panel.dataset.blockId, panel && panel.dataset.asked, activeItemIdx, !!answered]));
    } catch (err) { /* then the first question has the keys */ }
    location.reload();
  };
  function kept() {
    try {
      var was = JSON.parse(sessionStorage.getItem(KEPT));
      sessionStorage.removeItem(KEPT);
      // If that load failed, it says nothing of a page that is opened later, also by the same link.
      var how = performance.getEntriesByType('navigation')[0];
      return was && was[0] === location.href && how && how.type === 'reload' ? was : null;
    } catch (err) { return null; }
  }

  // Notification links use the stable block ID. Never arm a different
  // question if the requested block has been answered or removed.
  var was = kept();
  if (was && !was[4]) {
    var same = questionOf(was[1]);
    if (same && same.dataset.asked === was[2]) {
      arm(same);
      setActiveItem(same, was[3]);
    }
  } else if (!was && !location.hash && block !== null) {
    var target = Array.from(document.querySelectorAll('#content > .panel[data-block-id]'))
      .find(function (panel) { return panel.dataset.blockId === block; });
    if (target) {
      target.tabIndex = -1;
      target.focus({ preventScroll: true });
      target.scrollIntoView({ block: 'start' });
      if (target.querySelector('.ask-controls')) setFocus(target);
    }
  } else if (was || !location.hash) {
    var asks = unansweredBlocks();
    if (asks.length) (was ? arm : setFocus)(asks[0]); // after an answer the page stays where it is
  } else {
    atHash();
  }
})();
