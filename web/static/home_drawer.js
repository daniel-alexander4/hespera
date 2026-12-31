// home_drawer.js — home's media cards, in a drawer that slides in from the left
// (Dan, 2026-12-31). It opens when the mouse touches the window's left edge, on
// the remote's Left with nothing further left in the row, and from the Menu
// button (a phone has neither).
//
// It must not cover the rows' ‹ arrows (carousel.js) when someone is going for
// one. So the edge is only the outermost EDGE_PX, which lies outside every ‹,
// the mouse has to stay there a moment, and longer when it is level with a ‹ it
// may have overshot. Holding Left to run back along a row stops at the row's
// start; opening takes a press of its own.
//
// Open, it is a couch.js overlay: the ring stays inside it and Back presses its
// Close. Listeners are on document, once; the drawer is looked up per event, so
// Turbo swaps need no re-binding.
(() => {
  const EDGE_PX = 8;         // a ‹ starts about 24px in, at the smallest scale
  const EDGE_MS = 120;       // passing through isn't asking
  const NEAR_ARROW_MS = 450; // level with a ‹
  const LEAVE_MS = 250;      // the mouse left the drawer
  const SLIDE_MS = 180;      // app.css .home-drawer's transition

  const root = () => document.getElementById('home-drawer');
  const isOpen = (el) => !!el && !el.hidden && el.classList.contains('is-open');
  const expanded = (on) => {
    const btn = document.getElementById('home-menu-btn');
    if (btn) btn.setAttribute('aria-expanded', String(on));
  };

  let cameFrom = null; // where the ring was, for closing
  let entered = false; // the mouse has been over the open drawer
  let edgeTimer = 0, leaveTimer = 0, hideTimer = 0;
  const forget = (t) => { clearTimeout(t); return 0; };

  // ring: bring the remote's ring in; a mouse opening leaves it where it was.
  const open = (ring) => {
    const el = root();
    edgeTimer = forget(edgeTimer);
    if (!el || isOpen(el)) return;
    hideTimer = forget(hideTimer);
    el.hidden = false;
    void el.offsetWidth; // lay it out off-screen first, or it doesn't slide
    el.classList.add('is-open');
    expanded(true);
    entered = !ring;
    cameFrom = null;
    const card = ring && el.querySelector('a.card');
    if (card) {
      cameFrom = document.activeElement;
      card.focus({ preventScroll: true }); // it is still off-screen
    }
  };

  // now: no slide, for a page about to be left or cached.
  const close = (now) => {
    const el = root();
    edgeTimer = forget(edgeTimer);
    leaveTimer = forget(leaveTimer);
    if (!el || el.hidden) return;
    el.classList.remove('is-open');
    expanded(false);
    if (el.contains(document.activeElement)) {
      const back = cameFrom && document.contains(cameFrom) && cameFrom !== document.body
        ? cameFrom : document.getElementById('home-menu-btn');
      if (back) back.focus({ preventScroll: true });
    }
    hideTimer = forget(hideTimer);
    if (now) el.hidden = true;
    else hideTimer = setTimeout(() => { el.hidden = true; }, SLIDE_MS);
  };

  const levelWithArrow = (y) => Array.from(document.querySelectorAll('.carousel-chevron-prev.is-shown'))
    .some((b) => { const r = b.getBoundingClientRect(); return y >= r.top && y <= r.bottom; });

  document.addEventListener('mousemove', (e) => {
    const el = root();
    if (!el) return;
    if (isOpen(el)) {
      if (e.clientX <= el.querySelector('.home-drawer-panel').getBoundingClientRect().right) {
        entered = true;
        leaveTimer = forget(leaveTimer);
      } else if (entered && !leaveTimer) {
        leaveTimer = setTimeout(() => close(), LEAVE_MS);
      }
      return;
    }
    if (e.clientX >= EDGE_PX || e.buttons) { edgeTimer = forget(edgeTimer); return; }
    if (edgeTimer || document.querySelector('[data-couch-overlay]:not([hidden], .hidden)')) return;
    edgeTimer = setTimeout(() => open(false), levelWithArrow(e.clientY) ? NEAR_ARROW_MS : EDGE_MS);
  }, { passive: true });
  // The mouse went out of the window through the edge.
  document.documentElement.addEventListener('mouseleave', () => { edgeTimer = forget(edgeTimer); });

  // couch.js: an arrow found nothing further that way in the row.
  document.addEventListener('couch:row-end', (e) => {
    const el = root();
    if (!el) return;
    if (e.detail.dir === 'left' && !e.detail.overlay) open(true);
    else if (e.detail.dir === 'right' && e.detail.overlay === el) close();
  });

  document.addEventListener('click', (e) => {
    const t = e.target;
    if (!t || !t.closest) return;
    if (t.closest('#home-menu-btn')) open(true);
    else if (t.closest('[data-home-drawer-close]')) close();
  });
  // Something else took the focus (the "/" search): get out of its way.
  document.addEventListener('focusin', (e) => {
    const el = root();
    if (isOpen(el) && !el.contains(e.target)) close(true);
  });
  // A saved copy of home, shown again on Back, must not have the drawer open.
  document.addEventListener('turbo:before-cache', () => close(true));
  document.addEventListener('turbo:before-render', () => close(true));
})();
