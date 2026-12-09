// photo_slideshow.js — the Photos / Museum art slideshow (/photos/slideshow).
//
// The page carries the list (#slideshowData, server-built in the grid's order)
// and the index to start at; this turns the slides. Options are per device in
// localStorage['hespera.slideshow'] (the bookFit / skip_auto precedent): how
// long each picture stays, the order (the list's or a shuffle), the effect
// (fade, pan and zoom, none), how a picture fills the screen, captions, and
// whether it starts over at the end. An effect picked here wins over the
// desktop's reduce-motion setting.
//
// Remote/keyboard: the stage's keydown runs before couch.js's document
// listener (the photo_view seam) — ←/→ step, Enter/Space pause, ↓ puts the
// ring on the bar's Play/Pause. The stage covers the whole window, so couch
// would count it as one more control in the bar's row (←/→ along the bar
// would land on it); it is tabindex=-1, out of couch's ring, and ↑ from the
// bar (on a control that isn't engaged) hands focus back to it here. Back is
// couch's (the bar's Exit link carries data-couch-parent). The bar hides after
// IDLE_MS with no key or mouse move, playing or paused, wherever the ring is:
// a ring in the bar goes back to the stage (whose keys still step and pause,
// and ↓ brings the bar back onto Play/Pause). It waits while a control is
// engaged, the pointer rests on the bar, or a select's popup is open. A screen wake lock is held while playing so the display doesn't
// sleep on a picture frame; everything is torn down before Turbo caches the
// page.
(() => {
  const KEY = 'hespera.slideshow';
  const DEFAULTS = { interval: '8', order: 'list', effect: 'fade', fit: 'contain', captions: 'on', repeat: 'on' };
  const CHOICES = {
    interval: ['3', '5', '8', '10', '15', '30', '60', '300'],
    order: ['list', 'shuffle'],
    effect: ['fade', 'zoom', 'none'],
    fit: ['contain', 'cover'],
    captions: ['on', 'off'],
    repeat: ['on', 'off'],
  };
  const IDLE_MS = 3000;

  const loadOptions = () => {
    let saved = {};
    try { saved = JSON.parse(window.localStorage.getItem(KEY) || '{}') || {}; } catch (_) { saved = {}; }
    const out = {};
    for (const k of Object.keys(DEFAULTS)) {
      const v = String(saved[k] ?? '');
      out[k] = CHOICES[k].includes(v) ? v : DEFAULTS[k];
    }
    return out;
  };
  const saveOptions = (o) => { try { window.localStorage.setItem(KEY, JSON.stringify(o)); } catch (_) { /* private mode */ } };

  // A pan-and-zoom move for one picture, as the transforms it starts and ends
  // on (--kb-from / --kb-to, read by the slideshow-zoom keyframes): in towards
  // a point, out from one, or a pan across at a held zoom — each picture its
  // own, so the show doesn't make the same move over and over.
  const ZOOM = 1.25;
  const kenBurns = (rand = Math.random) => {
    const dx = ((rand() * 2 - 1) * 6).toFixed(2);
    const dy = ((rand() * 2 - 1) * 4).toFixed(2);
    const rest = 'scale(1) translate(0%, 0%)';
    const near = `scale(${ZOOM}) translate(${dx}%, ${dy}%)`;
    const kind = Math.floor(rand() * 3);
    if (kind === 0) return [rest, near];
    if (kind === 1) return [near, rest];
    return [`scale(${ZOOM}) translate(${dx}%, ${dy}%)`, `scale(${ZOOM}) translate(${-dx}%, ${-dy}%)`];
  };

  // Fisher-Yates over the indices, with `first` moved to the front so the
  // picture the user started from is still the first one shown.
  const shuffled = (n, first) => {
    const a = Array.from({ length: n }, (_, i) => i);
    for (let i = n - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1));
      [a[i], a[j]] = [a[j], a[i]];
    }
    const at = a.indexOf(first);
    if (at > 0) [a[0], a[at]] = [a[at], a[0]];
    return a;
  };

  let teardown = null;

  const boot = () => {
    if (teardown) { teardown(); teardown = null; }
    const root = document.getElementById('slideshow');
    const stage = document.getElementById('slideshowStage');
    const dataEl = document.getElementById('slideshowData');
    if (!root || !stage || !dataEl) return;
    let slides = [];
    try { slides = JSON.parse(dataEl.textContent || '[]') || []; } catch (_) { slides = []; }
    if (!slides.length) return;

    const imgs = stage.querySelectorAll('.slideshow-img');
    const nameEl = stage.querySelector('.slideshow-name');
    const creditEl = stage.querySelector('.slideshow-credit');
    const pausedEl = stage.querySelector('.slideshow-paused');
    const bar = document.getElementById('slideshowBar');
    const posEl = bar.querySelector('.slideshow-pos');
    const toggleBtn = bar.querySelector('[data-slide="toggle"]');
    const form = bar.querySelector('.slideshow-options');

    const opts = loadOptions();
    for (const k of Object.keys(opts)) if (form.elements[k]) form.elements[k].value = opts[k];

    let startIdx = Math.min(Math.max(parseInt(root.dataset.start, 10) || 0, 0), slides.length - 1);
    // A shuffle not begun from a chosen picture starts anywhere, not on the
    // list's first one every time.
    if (opts.order === 'shuffle' && !root.hasAttribute('data-picked')) startIdx = Math.floor(Math.random() * slides.length);
    let order = [];
    let pos = 0; // position in `order`
    const buildOrder = (current) => {
      order = opts.order === 'shuffle' ? shuffled(slides.length, current)
        : Array.from({ length: slides.length }, (_, i) => i);
      pos = order.indexOf(current);
    };
    buildOrder(startIdx);

    let front = 0; // which <img> is showing
    let timer = null;
    let playing = true;
    let stopped = false; // reached the end with "At the end: Stop"
    let lock = null;
    let idleTimer = null;
    let preload = null;
    let alive = true;

    const src = (i) => '/photos/full/' + slides[i].id;

    const applyLook = () => {
      root.dataset.fit = opts.fit;
      root.dataset.effect = opts.effect;
      root.dataset.captions = opts.captions;
      root.style.setProperty('--slide-secs', opts.interval + 's');
    };

    // The picture's own number in the list, so a shuffle shows as numbers
    // that jump about (its place in the shuffled order would count 1, 2, 3
    // and look exactly like "In order").
    const showPos = () => {
      posEl.textContent = (order[pos] + 1) + ' / ' + slides.length + (opts.order === 'shuffle' ? ' · shuffled' : '');
    };

    const show = () => {
      const i = order[pos];
      const s = slides[i];
      const next = imgs[1 - front];
      const cur = imgs[front];
      // Restart the pan and zoom on the incoming picture with a move of its
      // own. The outgoing one keeps is-moving, so it carries on moving while
      // it fades out instead of snapping back to its rest size.
      next.classList.remove('is-on', 'is-moving');
      void next.offsetWidth;
      const [from, to] = kenBurns();
      next.style.setProperty('--kb-from', from);
      next.style.setProperty('--kb-to', to);
      next.src = src(i);
      next.alt = s.name || '';
      next.classList.add('is-on', 'is-moving');
      cur.classList.remove('is-on');
      front = 1 - front;
      nameEl.textContent = s.name || '';
      creditEl.textContent = s.credit || s.when || '';
      showPos();
      // Warm the next picture so the change is instant.
      if (slides.length > 1) {
        preload = new window.Image();
        preload.src = src(order[(pos + 1) % order.length]);
      }
    };

    const releaseLock = () => {
      if (lock) { lock.release().catch(() => {}); lock = null; }
    };
    const takeLock = () => {
      if (lock || !playing || document.visibilityState !== 'visible') return;
      const wl = window.navigator.wakeLock;
      if (!wl || typeof wl.request !== 'function') return;
      wl.request('screen').then((l) => {
        if (!playing || !alive) { l.release().catch(() => {}); return; }
        lock = l;
        lock.addEventListener('release', () => { if (lock === l) lock = null; });
      }).catch(() => {});
    };

    const schedule = () => {
      clearTimeout(timer);
      timer = null;
      if (!playing) return;
      timer = setTimeout(() => step(1, true), Number(opts.interval) * 1000);
    };

    const setPlaying = (on) => {
      playing = on;
      root.classList.toggle('is-paused', !on);
      pausedEl.hidden = on;
      toggleBtn.setAttribute('aria-label', on ? 'Pause' : 'Play');
      if (on) { if (stopped) { stopped = false; step(1, false); } takeLock(); } else releaseLock();
      schedule();
      wake();
    };

    // step moves by d; `auto` is the timer's own advance, which stops at the
    // end when "At the end: Stop" is chosen (a press always wraps).
    function step(d, auto) {
      let p = pos + d;
      if (p >= order.length) {
        if (auto && opts.repeat === 'off') { stopped = true; setPlaying(false); return; }
        // A shuffle deals a fresh order for the next round.
        if (opts.order === 'shuffle') order = shuffled(slides.length, -1);
        p = 0;
      } else if (p < 0) p = order.length - 1;
      pos = p;
      show();
      schedule();
    }

    // The bar hides after IDLE_MS with no input, playing or paused. What
    // holds it up: an engaged control (moving focus off it would commit the
    // select's preview), the pointer resting on the bar, a select's popup open.
    let overBar = false;
    let popupOpen = false;
    const hide = () => {
      const a = document.activeElement;
      if (overBar || popupOpen || (a && a.hasAttribute && a.hasAttribute('data-couch-engaged'))) { wake(); return; }
      // The ring can't stay on a control nobody can see: the stage takes it
      // (its keys step and pause; ↓ wakes the bar onto Play/Pause).
      if (bar.contains(a)) stage.focus();
      root.classList.add('is-idle');
    };
    function wake() {
      root.classList.remove('is-idle');
      clearTimeout(idleTimer);
      idleTimer = setTimeout(hide, IDLE_MS);
    }

    const onKey = (e) => {
      wake();
      if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
        e.preventDefault();
        e.stopPropagation();
        step(e.key === 'ArrowRight' ? 1 : -1, false);
      } else if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        e.stopPropagation();
        setPlaying(!playing);
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        e.stopPropagation();
        toggleBtn.focus();
      }
    };
    // ↑ leaves the bar only from its top row: at the TV scale the options
    // wrap to a second row, and ↑ from there is couch's (to the transport).
    const rowAbove = (t) => {
      const top = t.getBoundingClientRect().top;
      return [...bar.querySelectorAll('a, button, select')].some((el) => {
        const r = el.getBoundingClientRect();
        return r.bottom > 0 && r.bottom <= top;
      });
    };
    const onBarKey = (e) => {
      if (e.key !== 'ArrowUp' || e.target.hasAttribute('data-couch-engaged') || rowAbove(e.target)) return;
      e.preventDefault();
      e.stopPropagation();
      stage.focus();
    };
    const onDocKey = () => wake();
    const onMove = () => wake();
    const onClick = (e) => {
      const b = e.target.closest && e.target.closest('[data-slide]');
      if (!b) return;
      const what = b.dataset.slide;
      if (what === 'toggle') setPlaying(!playing);
      else step(what === 'next' ? 1 : -1, false);
    };
    const onStageClick = () => setPlaying(!playing);
    const onEnter = () => { overBar = true; wake(); };
    const onLeave = () => { overBar = false; wake(); };
    // A mouse press on a select opens its popup, which the page can't see:
    // the bar stays until it is picked from or left.
    const onDown = (e) => { popupOpen = !!(e.target.closest && e.target.closest('select')); wake(); };
    const onPopupDone = () => { if (popupOpen) { popupOpen = false; wake(); } };
    const onChange = (e) => {
      const k = e.target.name;
      if (!(k in DEFAULTS) || !CHOICES[k].includes(e.target.value)) return;
      opts[k] = e.target.value;
      saveOptions(opts);
      applyLook();
      if (k === 'order') { buildOrder(order[pos]); showPos(); }
      if (k === 'interval') schedule();
    };
    const onVisible = () => { if (document.visibilityState === 'visible') takeLock(); };

    stage.addEventListener('keydown', onKey);
    bar.addEventListener('keydown', onBarKey);
    stage.addEventListener('click', onStageClick);
    document.addEventListener('keydown', onDocKey, true);
    document.addEventListener('mousemove', onMove);
    bar.addEventListener('click', onClick);
    form.addEventListener('change', onChange);
    form.addEventListener('change', onPopupDone);
    form.addEventListener('focusout', onPopupDone);
    bar.addEventListener('mouseenter', onEnter);
    bar.addEventListener('mouseleave', onLeave);
    bar.addEventListener('mousedown', onDown);
    document.addEventListener('visibilitychange', onVisible);

    applyLook();
    show();
    if (!document.documentElement.classList.contains('using-mouse')) stage.focus();
    teardown = () => {
      alive = false;
      clearTimeout(timer);
      clearTimeout(idleTimer);
      releaseLock();
      stage.removeEventListener('keydown', onKey);
      bar.removeEventListener('keydown', onBarKey);
      stage.removeEventListener('click', onStageClick);
      document.removeEventListener('keydown', onDocKey, true);
      document.removeEventListener('mousemove', onMove);
      bar.removeEventListener('click', onClick);
      form.removeEventListener('change', onChange);
      form.removeEventListener('change', onPopupDone);
      form.removeEventListener('focusout', onPopupDone);
      bar.removeEventListener('mouseenter', onEnter);
      bar.removeEventListener('mouseleave', onLeave);
      bar.removeEventListener('mousedown', onDown);
      document.removeEventListener('visibilitychange', onVisible);
    };
    setPlaying(true);
  };

  const stop = () => { if (teardown) { teardown(); teardown = null; } };
  if (window.__hesperaSlideshowBound) return;
  window.__hesperaSlideshowBound = true;
  document.addEventListener('turbo:load', boot);
  document.addEventListener('turbo:before-cache', stop);
  document.addEventListener('turbo:before-render', stop);
})();
