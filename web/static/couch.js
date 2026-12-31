// couch.js — remote/keyboard navigation layer, always on.
// The input scheme (arrows move a focus ring, Enter/OK activates natively,
// Backspace/Escape walks back up the UI) works identically on the desktop and
// from a TV remote that emits standard key events (e.g. a Flirc dongle or BT
// remote). There is ONE mode: only the display scale varies (html[data-scale],
// set by the layout bootstrap from the display's physical size). Three things
// are keyed to the tv scale class: auto-focusing a starting element after each
// render (focusFirst) — on a desk it would steal focus for no benefit — keeping
// the remote off links to other sites (leavesHespera, below), and Back climbing
// to the parent page where the breadcrumb is hidden (parentHref).
//
// Back walks up the UI in stages, then navigates:
// dismiss an open overlay/menu → pull focus out of a subtab panel onto its
// menu bar → navigate. Where it navigates depends on the scale: on the TV the
// breadcrumb is hidden, so Back takes its job and climbs one level to the
// page's parent (parentHref); elsewhere the breadcrumb is on screen to go up,
// and Back is a Home shortcut — except on a player or an item page, which
// climb at every scale. Never a history retrace.
//
// Home (the remote's own Home button) skips the ladder entirely: one press goes
// to / from anywhere and leaves the ring on home's logo (#menu-btn).
//
// Overlay contract: an element tagged [data-couch-overlay] that is currently
// visible (any hide mechanism — display:none via class, attribute, or inline
// style all read as not-visible) traps focus inside itself, and Back dismisses
// it instead of navigating by clicking its [data-couch-dismiss] control (so
// "how to close" stays owned by the overlay's own template/handler).
//
// Input modality: the html element carries `using-mouse` while the pointer is
// the active input (cleared on any handled key). CSS uses it to reveal
// mouse-only affordances (the grid-pager chevrons) without showing them to
// remote/keyboard users.
(() => {
  const isTVScale = () => document.documentElement.getAttribute('data-scale') === 'tv';

  // summary is natively focusable (the settings accordion's headers are the
  // page's primary controls) but doesn't match the button/input/etc. list, so
  // without it the remote can't reach or open any accordion card.
  const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';

  const visible = (el) => {
    if (el.offsetParent === null && getComputedStyle(el).position !== 'fixed') return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  };

  // The currently-open overlay, if any: the first visible [data-couch-overlay].
  const openOverlay = () => Array.from(document.querySelectorAll('[data-couch-overlay]')).find(visible) || null;

  // A collapsed <details> keeps its body laid out (modern browsers hide it via
  // content-visibility on ::details-content, not display:none), so its controls
  // still pass the geometric visible() test — but the browser refuses to focus
  // them, which snags the ring. Treat content inside a closed <details> as
  // unreachable (the summary itself stays reachable so the card can be opened).
  const reachable = (el) => {
    if (el.tagName === 'SUMMARY') return true;
    const d = el.closest('details');
    return !d || d.open;
  };

  // ---- Links to other sites, on the TV ----------------------------------------
  // A link or form that opens another site in a new tab strands a TV: the kiosk
  // window has no tab strip, the remote's Back does nothing on someone else's
  // page, and its Home loads the browser's own blank home page there (walked on
  // the Pi 5, 2026-12-05). So at the tv scale they are not in the ring and
  // pressing one does nothing; app.css hides the ones that exist only to go out
  // and shows text links as plain text. Keyed to the attribute, not a list of
  // pages, so a new outside link is covered the day it is written.
  const OUTSIDE = 'a[target="_blank"], form[target="_blank"]';
  const leavesHespera = (el) => isTVScale() && !!(el && el.closest && el.closest(OUTSIDE));
  // Capture on window runs before every document listener — Turbo's, and
  // book_catalog.js's, which would otherwise arm the Downloads pickup for a
  // download the TV cannot make.
  const refuseOutside = (e) => {
    if (!leavesHespera(e.target)) return;
    e.preventDefault();
    e.stopImmediatePropagation();
  };
  window.addEventListener('click', refuseOutside, true);
  window.addEventListener('submit', refuseOutside, true);

  // An explicit tabindex="-1" opts a control out of the ring, as it opts it out
  // of the Tab order. FOCUSABLE's a[href]/button arms match regardless of
  // tabindex, so this is checked separately. Users: the grid pager's ‹ ›
  // (invisible unless the mouse is the input — the ring used to land on the
  // hidden Previous arrow) and the menus' hidden dismiss buttons.
  const optedOut = (el) => el.getAttribute('tabindex') === '-1';

  // Focus candidates are scoped to the open overlay when one is present, so
  // arrows can't drift to the dimmed page behind it; otherwise the whole page.
  const candidates = () => Array.from((openOverlay() || document).querySelectorAll(FOCUSABLE))
    .filter(visible).filter(reachable).filter((el) => !optedOut(el)).filter((el) => !leavesHespera(el));

  const center = (r) => ({ x: r.left + r.width / 2, y: r.top + r.height / 2 });

  // ---- Parked text fields ----------------------------------------------------
  // A text-entry field wants the arrow keys (they move its caret), so for the
  // remote it would be a one-way door — the same problem the engage protocol
  // below solves for selects and sliders, solved the same way. A field the RING
  // walks into (move(), focusFirst) is "parked": focused, caret hidden, arrows
  // pass straight through. Enter, typing anything, or a click puts it into
  // typing mode; Escape/Back while typing parks it again rather than blurring
  // (a blur drops focus to <body>, and the next arrow restarted at the top of
  // the page). A field focused any other way — a click, Tab, a script like the
  // "/" palette, `autofocus` — starts in typing mode exactly as before.
  const TEXT_TYPES = new Set(['text', 'search', 'password', 'email', 'url', 'tel', 'number']);
  const isTextEntry = (el) => !!el && (el.tagName === 'TEXTAREA' || el.isContentEditable ||
    (el.tagName === 'INPUT' && TEXT_TYPES.has(el.type)));
  const PARKED = 'data-couch-parked';
  const isParked = (el) => !!el && !!el.hasAttribute && el.hasAttribute(PARKED);
  const park = (el) => { if (isTextEntry(el)) el.setAttribute(PARKED, ''); };
  const unpark = (el) => { if (isParked(el)) el.removeAttribute(PARKED); };
  // The ring's own way of focusing something.
  const ringFocus = (el) => { el.focus(); if (document.activeElement === el) park(el); };
  document.addEventListener('input', (e) => unpark(e.target), true);   // typed, pasted, IME
  document.addEventListener('mousedown', (e) => unpark(e.target), true); // clicked into it
  document.addEventListener('focusout', (e) => unpark(e.target), true);  // left it

  const focusMoved = (el) => {
    if (!el) return;
    ringFocus(el);
    el.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'smooth' });
  };

  // A dense band-album card grid (the paged browse grids AND the cast/similar/
  // compilation card strips) keeps the Netflix-style spatial behavior below —
  // up/down track the column, left/right the row, with a nearest fallback so
  // every card stays reachable. Everything else (the menu drawer, the
  // stacked home carousels, vertical lists, the player transport, the settings
  // accordion) uses the row-locked model.
  const inGrid = (el) => !!(el && el.closest && el.closest('.band-albums-grid'));

  // An arrow found nothing further that way in its row: say so, and whoever
  // answers it (the menu drawer, menu_drawer.js) prevents the default. Also
  // called by the controllers that own Left on their own element (grid_pager.js,
  // photo_view.js), which load after this file.
  const rowEnd = (dir, repeat) => !document.dispatchEvent(new CustomEvent('couch:row-end',
    { cancelable: true, detail: { dir, repeat: !!repeat, overlay: openOverlay() } }));
  window.HesperaRowEnd = rowEnd;

  // Move the focus ring one step in `dir`. Two regimes:
  //   • Inside a card grid — the original 2D spatial nav: prefer a candidate
  //     whose cross-axis extent overlaps the active element's (same row for
  //     left/right, same column for up/down) ranked by distance along the press
  //     direction; fall back to the nearest item overall so nothing is stranded.
  //   • Everywhere else (the ROW-LOCKED model Dan asked for) — left/right stay
  //     within the current row (no cross-row fallback; a row end is a no-op,
  //     grid_pager owns any real grid edge), and up/down jump to the LEFTMOST
  //     item of the nearest row in that direction.
  const move = (dir, repeat) => {
    const all = candidates();
    if (!all.length) return;
    const active = document.activeElement;
    if (!active || !all.includes(active)) { focusMoved(nearestToLastRing(all)); return; }
    const a = active.getBoundingClientRect();
    const ac = center(a);
    const horizontal = dir === 'left' || dir === 'right';

    if (inGrid(active)) {
      let aligned = null, alignedGap = Infinity;   // overlaps the cross axis
      let nearest = null, nearestScore = Infinity;  // fallback: closest overall
      for (const el of all) {
        if (el === active) continue;
        const r = el.getBoundingClientRect();
        const c = center(r);
        const dx = c.x - ac.x;
        const dy = c.y - ac.y;
        let primary, cross, overlap;
        if (dir === 'left') { if (dx >= -1) continue; primary = -dx; cross = Math.abs(dy); overlap = r.bottom > a.top && r.top < a.bottom; }
        else if (dir === 'right') { if (dx <= 1) continue; primary = dx; cross = Math.abs(dy); overlap = r.bottom > a.top && r.top < a.bottom; }
        else if (dir === 'up') { if (dy >= -1) continue; primary = -dy; cross = Math.abs(dx); overlap = r.right > a.left && r.left < a.right; }
        else { if (dy <= 1) continue; primary = dy; cross = Math.abs(dx); overlap = r.right > a.left && r.left < a.right; }

        const score = primary + cross * 2;
        if (score < nearestScore) { nearestScore = score; nearest = el; }
        if (overlap && primary < alignedGap) { alignedGap = primary; aligned = el; }
      }
      if (!aligned && dir === 'left' && rowEnd(dir, repeat)) return;
      focusMoved(aligned || nearest);
      return;
    }

    if (horizontal) {
      // Nearest same-row (vertically overlapping) candidate in the press
      // direction; no cross-row fallback so the ring stays on this row.
      let best = null, bestGap = Infinity;
      for (const el of all) {
        if (el === active) continue;
        const r = el.getBoundingClientRect();
        if (!(r.bottom > a.top && r.top < a.bottom)) continue; // not the same row
        const dx = center(r).x - ac.x;
        const gap = dir === 'left' ? -dx : dx;
        if (gap <= 1) continue; // not in the press direction
        if (gap < bestGap) { bestGap = gap; best = el; }
      }
      if (!best && rowEnd(dir, repeat)) return;
      focusMoved(best);
      return;
    }

    // Vertical: find the nearest DIFFERENT row in the press direction (the
    // anchor), then focus the leftmost candidate sharing that row's band.
    let anchor = null, anchorGap = Infinity;
    for (const el of all) {
      if (el === active) continue;
      const r = el.getBoundingClientRect();
      if (r.bottom > a.top && r.top < a.bottom) continue; // same row as active — that's left/right's job
      const dy = center(r).y - ac.y;
      const gap = dir === 'up' ? -dy : dy;
      if (gap <= 0) continue; // not in the press direction
      if (gap < anchorGap) { anchorGap = gap; anchor = el; }
    }
    if (!anchor) return; // nothing that way — no-op (grid_pager pages a grid edge)
    const band = anchor.getBoundingClientRect();
    let leftmost = anchor, leftX = band.left;
    for (const el of all) {
      if (el === active || el === anchor) continue;
      const r = el.getBoundingClientRect();
      if (!(r.bottom > band.top && r.top < band.bottom)) continue; // not in the anchor's row
      if (r.left < leftX) { leftX = r.left; leftmost = el; }
    }
    focusMoved(leftmost);
  };

  const DIRS = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' };
  // A remote's "Back"/parent button can arrive as any of these key values
  // depending on the dongle/OS (Flirc, BT, CEC, webOS/Android TV), so catch them
  // all — otherwise the behaviour depends on which code the remote happens to send.
  const BACK_KEYS = new Set(['Backspace', 'Escape', 'BrowserBack', 'GoBack']);
  // Same for a remote's Home button: the Flirc emits Alt+Home (key 'Home'),
  // other dongles send BrowserHome/GoHome. Modifiers are ignored for the same
  // reason — the dongle picks them, not the user.
  const HOME_KEYS = new Set(['Home', 'BrowserHome', 'GoHome']);

  // Where the ring starts on home: the logo (#menu-btn), which opens the drawer of
  // media cards (menu_drawer.js) in one press, with the rows one Down below it.
  const homeStart = () => document.getElementById('menu-btn');

  // The page's parent, for the TV's Back: the breadcrumb's last link (the trail
  // ends at the immediate parent, and it stays in the DOM when CSS hides it), or
  // on a breadcrumb-less player the [data-couch-parent] link its header already
  // shows (episode → season, film → its page, song → Music). Null on a root page.
  const parentHref = () => {
    const crumbs = document.querySelectorAll('.breadcrumb a[href]');
    const link = crumbs.length ? crumbs[crumbs.length - 1] : document.querySelector('a[data-couch-parent][href]');
    return link ? link.getAttribute('href') : null;
  };
  const visit = (href) => {
    if (window.Turbo && typeof window.Turbo.visit === 'function') window.Turbo.visit(href);
    else window.location.href = href;
  };

  // Where the ring last was, in page coordinates. A control that hides, disables
  // or re-renders itself while it holds the ring (a chip's ×, Up Next's Cancel,
  // the jobs table's refresh, a closing picker) drops focus to <body>, and the
  // next arrow would restart at the top of the page. It resumes at the control
  // nearest this point instead.
  let lastRing = null;
  document.addEventListener('focusin', (e) => {
    const el = e.target;
    if (!el || !el.getBoundingClientRect || el === document.body) return;
    const c = center(el.getBoundingClientRect());
    lastRing = { x: c.x + window.scrollX, y: c.y + window.scrollY };
  });
  const nearestToLastRing = (all) => {
    if (!lastRing) return all[0];
    let best = all[0], bestD = Infinity;
    for (const el of all) {
      const c = center(el.getBoundingClientRect());
      const d = Math.hypot(c.x + window.scrollX - lastRing.x, c.y + window.scrollY - lastRing.y);
      if (d < bestD) { bestD = d; best = el; }
    }
    return best;
  };

  // Input-modality tracking: mouse presence reveals mouse-only affordances
  // (html.using-mouse in CSS); any handled key hands control back to the
  // keyboard/remote and hides them again.
  const html = document.documentElement;
  document.addEventListener('mousemove', () => {
    if (!html.classList.contains('using-mouse')) html.classList.add('using-mouse');
  }, { passive: true });
  document.addEventListener('mousedown', () => {
    if (!html.classList.contains('using-mouse')) html.classList.add('using-mouse');
  }, { passive: true });

  // ---- Engage protocol (capture/uncapture) ----------------------------------
  // Any control that wants the arrow keys for itself — a <select> cycling
  // options, an <input type=range> (volume, music seek), or a custom slider
  // tagged [data-couch-capture] (era picker, video scrubber) — would otherwise
  // be a one-way door: arrows adjust it forever and focus can never leave. So
  // capture is EXPLICIT: a merely-focused control is transparent (arrows move
  // focus straight past it); Enter engages it (data-couch-engaged, styled with
  // an accent glow), arrows then act on the control, and Enter/Back or leaving
  // it releases. Custom widgets read the same attribute to gate their own
  // keydown handlers, so couch.js owns the whole protocol.
  const isEngageable = (el) => !!el && !!el.tagName &&
    (el.tagName === 'SELECT' || (el.tagName === 'INPUT' && el.type === 'range') ||
      (el.matches && el.matches('[data-couch-capture]')));
  const isEngaged = (el) => !!el && !!el.hasAttribute && el.hasAttribute('data-couch-engaged');
  const isSelect = (el) => !!el && el.tagName === 'SELECT';

  // An engaged <select> is being PREVIEWED with the arrows, and the browser fires
  // a `change` on every step. For the app each of those is a real commit — the
  // media player re-opens a playback session per change, and a burn-in subtitle
  // restarts a server-side transcode — so arrowing from Off to the third track
  // would fire three of them, none of them wanted. Swallow the per-step change
  // while engaged and re-emit ONE at release: the arrows preview, Enter/Back
  // commits. Selects only — a range's per-step change is the whole point (volume
  // tracks the arrow live; the music seek bar seeks on it).
  let engagedValue = null; // the engaged select's value at engage time
  document.addEventListener('change', (e) => {
    if (isSelect(e.target) && isEngaged(e.target)) e.stopPropagation();
  }, true);

  const release = (el) => {
    el.removeAttribute('data-couch-engaged'); // first: the re-emit below must not be swallowed
    if (isSelect(el) && el.isConnected && engagedValue !== null && el.value !== engagedValue) {
      el.dispatchEvent(new Event('change', { bubbles: true })); // commit the preview
    }
    engagedValue = null;
  };
  // Leaving an engaged control by any means (click elsewhere, Turbo swap,
  // widget blur-after-pick) releases it.
  document.addEventListener('focusout', (e) => {
    if (isEngaged(e.target)) release(e.target);
  });

  document.addEventListener('keydown', (e) => {
    const target = e.target;
    // Arrows must keep editing text; back keys are exempted from text fields
    // only. Text-ENTRY inputs only — a range/checkbox is an INPUT too, but has
    // no caret and takes the engage protocol / normal focus moves instead.
    const typing = isTextEntry(target) && !isParked(target);
    // Backspace inside any text field is always an edit, parked or not — never
    // a Back press that leaves the page under the user's fingers.
    if (e.key === 'Backspace' && isTextEntry(target)) return;

    if (e.key in DIRS) {
      if (typing) return; // native arrows (caret / spinner)
      if (isEngageable(target) && isEngaged(target)) return; // engaged: the control owns the arrows
      html.classList.remove('using-mouse');
      e.preventDefault(); // also stops an unengaged select/range from adjusting
      move(DIRS[e.key], e.repeat);
      return;
    }
    // Enter on a parked field: start typing (and don't submit its form — the
    // user hasn't typed anything yet). The next Enter submits as usual.
    if (e.key === 'Enter' && isParked(target)) {
      html.classList.remove('using-mouse');
      e.preventDefault();
      unpark(target);
      return;
    }
    if (e.key === 'Enter' && isEngageable(target)) {
      html.classList.remove('using-mouse');
      e.preventDefault(); // keep Enter from submitting an enclosing form
      if (isEngaged(target)) release(target);
      else {
        engagedValue = isSelect(target) ? target.value : null; // the value the preview starts from
        target.setAttribute('data-couch-engaged', '');
      }
      return;
    }
    // Enter toggles a checkbox like OK on a remote would — natively it triggers
    // the enclosing form's implicit submission instead (Space toggles, but a
    // remote has no Space).
    if (e.key === 'Enter' && target && target.tagName === 'INPUT' && (target.type === 'checkbox' || target.type === 'radio')) {
      e.preventDefault();
      target.click();
      return;
    }
    // Escape-family keys while typing stop typing: the field is parked, keeping
    // the ring, so the next arrow moves on from here and the next Back walks
    // the usual ladder. (Backspace returned above: it keeps deleting.)
    if (typing && (e.key === 'Escape' || e.key === 'BrowserBack' || e.key === 'GoBack')) {
      html.classList.remove('using-mouse');
      e.preventDefault();
      park(target);
      return;
    }
    // Home goes straight to the landing page and lands the ring on its Menu
    // button, from anywhere and in one press — no ladder, unlike Back. An open
    // overlay is dismissed on the way out rather than left floating over home.
    // Skipped while typing (Home moves the caret) and on an engaged control
    // (it owns its keys until released).
    if (HOME_KEYS.has(e.key) && !typing && !isEngaged(target)) {
      html.classList.remove('using-mouse');
      e.preventDefault();
      const overlay = openOverlay();
      if (overlay) {
        const dismiss = overlay.querySelector('[data-couch-dismiss]');
        if (dismiss) dismiss.click();
      }
      // Already home: no navigation (it would stack a duplicate history entry) —
      // just move the ring, which is the whole point of the press. Otherwise the
      // Turbo visit lands there and focusFirst anchors the button.
      if (window.location.pathname === '/') {
        const start = homeStart();
        if (start) start.focus();
        return;
      }
      visit('/');
      return;
    }
    // Back on an engaged control releases it; the NEXT press moves/navigates.
    if (BACK_KEYS.has(e.key) && isEngaged(target)) {
      html.classList.remove('using-mouse');
      e.preventDefault();
      release(target);
      return;
    }
    if (BACK_KEYS.has(e.key) && !typing) {
      // Off the TV, native fullscreen owns Escape: exiting fullscreen must not
      // also navigate. On the TV Escape IS the remote's Back, so it climbs as
      // always (app-root fullscreen survives the Turbo visit). The other back
      // keys climb at every scale — left alone, BrowserBack in fullscreen
      // retraced history.
      if (document.fullscreenElement && e.key === 'Escape' && !isTVScale()) return;
      html.classList.remove('using-mouse');
      e.preventDefault();
      goBack();
    }
    // Enter / OK is left to native behavior (activates links and buttons).
  });

  // The Back ladder past the guards: dismiss an open overlay, else pull focus
  // out of a subtab panel, else navigate.
  // When a back key last went down — read at window capture, ahead of every
  // handler, since a player's scan cancel stops the key before the ladder.
  let lastBack = 0;
  window.addEventListener('keydown', (e) => { if (BACK_KEYS.has(e.key)) lastBack = Date.now(); }, true);
  function goBack() {
    const overlay = openOverlay();
    if (overlay) {
      const dismiss = overlay.querySelector('[data-couch-dismiss]');
      if (dismiss) dismiss.click();
      return; // dismiss the overlay instead of leaving the page
    }
    // Stage 2 (subtab pages): pull focus out of the content panel onto its
    // menu bar — the remote-Back way OUT of a grid whose ↑ pages instead of
    // leaving (grid_pager.js). Second press then goes back.
    const active = document.activeElement;
    if (active && active.closest && active.closest('.subtab-panel')) {
      const menu = document.querySelector('.subtab.active') || document.querySelector('.subtab');
      if (menu) { menu.focus(); return; }
    }
    // Terminal stage. EVERY back key reaches this, Escape included, so the
    // remote behaves the same whatever keycode the dongle emits. On the TV it
    // climbs to the parent (the hidden breadcrumb's job) and only a page with
    // no parent goes Home; elsewhere it is a Home shortcut, the breadcrumb
    // being on screen to go up — except on a player (a page whose header marks
    // its parent link) or an item page (its trail carries data-couch-climb: a
    // book, a film, a show, a picture, a camera), which climbs at every scale:
    // leaving an episode lands on its season and leaving a textbook on
    // Textbooks, not Home (Dan, 2026-12-21). Turbo.visit keeps the
    // persistent audio player alive. Already on Home → no-op, so repeated
    // presses don't stack Home entries — and nothing here ever calls
    // history.back(), which is what made the v0.25.5 parent climb ping-pong.
    if (window.location.pathname === '/') return;
    const climb = isTVScale() || !!document.querySelector('a[data-couch-parent][href], .breadcrumb[data-couch-climb]');
    visit((climb && parentHref()) || '/');
  }

  // On the TV the browser may take the remote's Escape for itself to leave
  // fullscreen and never deliver the keydown — then leaving fullscreen IS the
  // Back press. Not when the app's own full-screen button left it
  // (window.__hesperaFsSelfExit, layout.html), when a Back key was just
  // handled (the keydown arrived after all), or while the page unloads (a full
  // page load such as Up Next's also leaves fullscreen).
  let unloading = false;
  window.addEventListener('beforeunload', () => { unloading = true; });
  document.addEventListener('fullscreenchange', () => {
    if (document.fullscreenElement || !isTVScale() || unloading) return;
    const now = Date.now();
    if (now - lastBack < 1500 || now - (window.__hesperaFsSelfExit || 0) < 1500) return;
    goBack();
  });

  // TV-scale only: land focus somewhere sensible after each render so the
  // remote always has a starting point. On the desktop this would steal focus
  // on every page load for no benefit — there, the first arrow press engages
  // navigation instead (move()'s no-active branch focuses it). turbo:load
  // fires on the initial load and after every Turbo visit; the keydown listener
  // above is added once and queries the live DOM, so it keeps working across
  // visits without re-binding.
  // ---- The ring comes back after a form that reloads the page ---------------
  // A POST that redirects back to the same page (playlist Move up/down) is a
  // full Turbo render: focus lands on <body> and the ring would start over.
  // A submit button tagged data-couch-return="<key>" is remembered, and the
  // next render of the same page puts the ring back on the button carrying
  // that key (the moved row's same button: the key travels with the row).
  const RETURN_KEY = 'hespera.couchReturn';
  const here = () => location.pathname + location.search;
  document.addEventListener('submit', (e) => {
    const s = e.submitter;
    const key = s && s.getAttribute && s.getAttribute('data-couch-return');
    if (!key) return;
    try { sessionStorage.setItem(RETURN_KEY, JSON.stringify({ page: here(), key })); } catch (err) { /* not remembered */ }
  }, true);
  const takeReturn = () => {
    let r = null;
    try {
      r = JSON.parse(sessionStorage.getItem(RETURN_KEY) || 'null');
      sessionStorage.removeItem(RETURN_KEY); // one render only, wherever it lands
    } catch (err) { return null; }
    if (!r || r.page !== here() || typeof r.key !== 'string') return null;
    return Array.from(document.querySelectorAll('[data-couch-return]'))
      .find((el) => el.getAttribute('data-couch-return') === r.key) || null;
  };

  const focusFirst = () => {
    const back = takeReturn();
    if (back && !html.classList.contains('using-mouse')) {
      ringFocus(back);
      if (back.scrollIntoView) back.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      return;
    }
    // Never fight an anchor another controller already set (the media players
    // focus their play/pause button at boot). Today couch.js's listener runs
    // first so this is a no-op, but the guard makes the outcome independent of
    // turbo:load listener order. A fresh Turbo body swap always starts with
    // focus on <body>, so ordinary pages are unaffected.
    const ae = document.activeElement;
    if (ae && ae !== document.body && ae !== document.documentElement) return;
    // A page with a subtab bar (Music / TV / Movies) lands the ring on its
    // active tab — arriving from a home card starts you on "Recent", not
    // whatever control happens to be first in the content. Gated on input
    // MODALITY, not display scale: "using a remote" is true on a 32″ TV at the
    // `large` scale too, and using-mouse persists on <html> across Turbo body
    // swaps, so a mouse-driven visit is never focus-stolen while any
    // keyboard/remote-driven one gets its anchor. This runs before subtabs.js
    // restores a remembered tab (couch.js loads first), so the server-rendered
    // default tab is what gets the ring.
    const tab = document.querySelector('.subtab.active') || document.querySelector('.subtab');
    if (tab && !html.classList.contains('using-mouse')) { tab.focus(); return; }
    // The home dashboard has no subtab bar; its logo is the way to
    // everything — anchor the ring there for a keyboard/remote start
    // at ANY scale (elsewhere only tv scale auto-focuses content, so a desk mouse
    // user isn't stolen from every load). Modality-gated like the subtab branch, so
    // a mouse user returning home mid-session is never focus-stolen.
    const isHome = location.pathname === '/';
    if (isHome ? html.classList.contains('using-mouse') : !isTVScale()) return;
    if (isHome) {
      const start = homeStart();
      if (start) { start.focus(); return; }
    }
    const all = candidates();
    if (!all.length) return;
    // Prefer the first control INSIDE the content (<main>) over the shell chrome
    // that precedes it in the DOM (the floating now-playing / resume chips) and
    // the breadcrumb — otherwise the ring lands on a chip or a crumb rather than
    // the page's own controls, and the remote user arrow-hunts into content. The
    // chips and breadcrumb stay reachable by arrowing to them. Fall back to the
    // old first-non-breadcrumb, then anything.
    const main = document.querySelector('main');
    const inContent = (el) => !!main && main.contains(el) && !el.closest('.breadcrumb');
    const first = all.find(inContent) || all.find((el) => !el.closest('.breadcrumb')) || all[0];
    ringFocus(first);
  };
  document.addEventListener('turbo:load', focusFirst);
})();
