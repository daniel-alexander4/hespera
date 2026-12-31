// book_reader.js — the EPUB/CBZ reading surface (#bookReader). A PDF gets only
// the zoom group here; pdf_reader.js owns everything else. Boots on turbo:load like the
// other controllers and tears its listeners down on turbo:before-cache.
//
// EPUB: one spine document at a time in a sandboxed same-origin iframe (its
// relative hrefs resolve against /book/asset/{id}/... natively), laid out as
// pages; Prev/Next (or ←/→ on the focused stage) turn pages and cross chapter
// boundaries, and the position inside a chapter is a 0..1 fraction.
// CBZ: an image sequence; Prev/Next (or ←/→ on the focused stage) step pages.
//
// Progress beacons mirror media_player.js's reportProgress: 15s throttle,
// flush on step/unload/before-cache, completed reported ONLY when this session
// reached the end (the server upsert is earn-only, MAX(completed)).
(() => {
  'use strict';
  if (window.__hesperaBookReaderBound) return;
  window.__hesperaBookReaderBound = true;

  let teardown = null;

  // Zoom (comics and PDF) — nib's group: Zoom out, the level (press it for
  // 100%), Zoom in, Fit width, Fit page. #bookReader's data-fit is "page"
  // (the whole page, nothing to scroll — on the TV the only way to see all of
  // a tall comic page, since ↑/↓ move the remote's ring), "width" (fills the
  // width and scrolls) or "zoom" (a level the reader chose). The fit is one
  // setting per device, shared by every book; a zoom level lasts the page.
  //
  // A comic's level is its size on screen against the image's own pixels, and
  // this file sets it. A PDF's belongs to pdf_reader.js: it is told
  // hespera:book-fit / hespera:book-zoom and answers hespera:book-scale.
  const FIT_KEY = 'hespera.bookFit';
  const ZOOM_STEP = 1.15;
  const ZOOM_MIN = 0.25;
  const ZOOM_MAX = 5;
  const storedFit = () => {
    try { return localStorage.getItem(FIT_KEY) === 'width' ? 'width' : 'page'; } catch (e) { return 'page'; }
  };
  let zoomTeardown = null;
  function bootZoom(root) {
    const $ = (id) => document.getElementById(id);
    const pct = $('bookZoomPct');
    if (!pct) return;
    const isPDF = root.dataset.kind === 'pdf';
    const img = $('bookPage');
    const stage = $('bookStage');
    let scale = 1;

    const mark = () => {
      const fit = root.dataset.fit;
      [['bookFitPage', 'page'], ['bookFitWidth', 'width']].forEach(([id, f]) => {
        const b = $(id);
        if (!b) return;
        b.setAttribute('aria-pressed', fit === f ? 'true' : 'false');
        b.classList.toggle('is-on', fit === f);
      });
      pct.textContent = `${Math.round(scale * 100)}%`;
    };
    // A comic page: at a zoom level its width is set; at a fit the CSS sizes
    // it and the level is read back.
    const sizeImg = () => {
      if (isPDF || !img) return;
      if (root.dataset.fit === 'zoom') {
        if (img.naturalWidth) img.style.width = `${Math.round(img.naturalWidth * scale)}px`;
      } else {
        img.style.width = '';
        if (img.naturalWidth && img.clientWidth) scale = img.clientWidth / img.naturalWidth;
      }
      mark();
    };
    const setFit = (fit, remember) => {
      root.dataset.fit = fit;
      if (remember) {
        try { localStorage.setItem(FIT_KEY, fit); } catch (e) { /* private mode: this page only */ }
        if (stage) { stage.scrollTop = 0; stage.scrollLeft = 0; }
      }
      if (isPDF) root.dispatchEvent(new CustomEvent('hespera:book-fit', { detail: fit }));
      sizeImg();
      mark();
    };
    // The point under (x, y) — the stage's middle for the buttons — stays put.
    const zoomTo = (s, x, y) => {
      s = Math.min(Math.max(s, ZOOM_MIN), ZOOM_MAX);
      root.dataset.fit = 'zoom';
      if (isPDF) {
        root.dispatchEvent(new CustomEvent('hespera:book-zoom', { detail: { scale: s, x, y } }));
        mark();
        return;
      }
      if (!img || !img.naturalWidth || !stage) { scale = s; mark(); return; }
      const r = stage.getBoundingClientRect();
      const px = x === undefined ? stage.clientWidth / 2 : x - r.left;
      const py = y === undefined ? stage.clientHeight / 2 : y - r.top;
      const was = img.getBoundingClientRect();
      const fx = was.width ? (r.left + px - was.left) / was.width : 0.5;
      const fy = was.height ? (r.top + py - was.top) / was.height : 0.5;
      scale = s;
      sizeImg();
      const now = img.getBoundingClientRect();
      stage.scrollLeft += now.left + fx * now.width - (r.left + px);
      stage.scrollTop += now.top + fy * now.height - (r.top + py);
    };
    const zoomBy = (f, x, y) => zoomTo(scale * f, x, y);

    const on = [];
    const listen = (el, ev, fn, opts) => { if (el) { el.addEventListener(ev, fn, opts); on.push([el, ev, fn, opts]); } };
    listen($('bookZoomIn'), 'click', () => zoomBy(ZOOM_STEP));
    listen($('bookZoomOut'), 'click', () => zoomBy(1 / ZOOM_STEP));
    listen(pct, 'click', () => zoomTo(1));
    listen($('bookFitWidth'), 'click', () => setFit('width', true));
    listen($('bookFitPage'), 'click', () => setFit('page', true));
    listen(root, 'hespera:book-scale', (e) => { scale = Number(e.detail) || scale; mark(); });
    if (img) listen(img, 'load', sizeImg);
    // Ctrl +/−/0 and Ctrl+wheel (a trackpad pinch arrives as one) zoom the
    // page, not the whole app window.
    listen(window, 'keydown', (e) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
      if (e.key === '=' || e.key === '+') { e.preventDefault(); zoomBy(ZOOM_STEP); }
      else if (e.key === '-') { e.preventDefault(); zoomBy(1 / ZOOM_STEP); }
      else if (e.key === '0') { e.preventDefault(); setFit('width', true); }
    });
    listen(stage, 'wheel', (e) => {
      if (!(e.ctrlKey || e.metaKey)) return;
      e.preventDefault();
      e.stopPropagation(); // not a page turn
      if (e.deltaY) zoomBy(e.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP, e.clientX, e.clientY);
    }, { passive: false, capture: true });
    let resizeObs = null;
    if (!isPDF && stage && typeof ResizeObserver === 'function') {
      resizeObs = new ResizeObserver(() => { if (root.dataset.fit !== 'zoom') sizeImg(); });
      resizeObs.observe(stage);
    }
    zoomTeardown = () => {
      on.forEach(([el, ev, fn, opts]) => el.removeEventListener(ev, fn, opts));
      if (resizeObs) resizeObs.disconnect();
      zoomTeardown = null;
    };
    setFit(storedFit(), false);
  }

  // Make EPUB: while nib works, ask /book/epub every 3 s and swap the line
  // for Open EPUB (or the reason) when it ends. Never a reload: a PDF with
  // unsaved marks would lose them.
  let epubTeardown = null;
  const EPUB_POLL_MS = 3000;
  function bootEPUB() {
    const status = document.getElementById('bookEpubStatus');
    if (!status || !status.dataset.bookEpub) return;
    let timer = null;
    let stopped = false;
    const stop = () => { stopped = true; clearTimeout(timer); epubTeardown = null; };
    const again = () => { if (!stopped) timer = setTimeout(tick, EPUB_POLL_MS); };
    function tick() {
      fetch('/book/epub?id=' + encodeURIComponent(status.dataset.bookEpub), { headers: { Accept: 'application/json' } })
        .then((r) => (r.ok ? r.json() : null))
        .then((st) => {
          if (stopped) return;
          if (!st || st.state === 'making') { again(); return; }
          if (st.state === 'done' && st.epub) {
            const a = document.createElement('a');
            a.className = 'btn';
            a.id = 'bookEpubLink';
            a.href = '/book/reader?id=' + st.epub;
            a.textContent = 'Open EPUB';
            status.replaceWith(a);
          } else if (st.state === 'failed') {
            status.textContent = "Couldn't make an EPUB: " + (st.error || '');
          } else {
            status.textContent = "The EPUB wasn't made.";
          }
          // Terminal: nothing schedules another poll.
        })
        .catch(again);
    }
    epubTeardown = stop;
    again();
  }

  function boot() {
    const root = document.getElementById('bookReader');
    if (!root || !root.dataset.kind) return;
    // Boot once per page: a direct load fires both the ready-state boot below
    // and Turbo's turbo:load, and a second controller on the same element
    // doubled every listener and every progress beacon. A Turbo visit brings
    // a new #bookReader, so the next page still boots.
    if (root.__hesperaBooted) return;
    root.__hesperaBooted = true;
    bootZoom(root);
    bootEPUB();
    if (root.dataset.kind === 'pdf') return; // pdf_reader.js owns everything else

    const bookID = parseInt(root.dataset.bookId, 10) || 0;
    const kind = root.dataset.kind;
    let entries = [];
    try { entries = JSON.parse(root.dataset.entries || '[]'); } catch (e) { entries = []; }
    if (!bookID || !entries.length) return;

    const assetBase = `/book/asset/${bookID}/`;
    const frame = document.getElementById('bookFrame');
    const pageImg = document.getElementById('bookPage');
    const stage = document.getElementById('bookStage');
    const posLabel = document.getElementById('bookPos');
    const prevBtn = document.getElementById('bookPrevBtn');
    const nextBtn = document.getElementById('bookNextBtn');

    let idx = Math.min(Math.max(parseInt(root.dataset.startIndex, 10) || 0, 0), entries.length - 1);
    let restoreFraction = parseFloat(root.dataset.startFraction) || 0;
    let lastReport = 0;
    let lastBody = ''; // the newest save
    let reachedEnd = false;
    let laidOut = false; // the EPUB chapter in the frame is laid out at its place
    const dropStartParam = window.hesperaStartParam();
    let reportOnLoad = false; // a chapter change reports once the new chapter is laid out

    // A comic's neighbours in its series (the server sends them only for
    // comics): paging past either end carries on into them — forward from the
    // next episode's first page, back onto the previous one's last page.
    const prevBook = parseInt(root.dataset.prevBook, 10) || 0;
    const nextBook = parseInt(root.dataset.nextBook, 10) || 0;
    let leaving = false; // one crossing per page, however fast the keys repeat
    const openBook = (id, at) => {
      if (leaving) return;
      leaving = true;
      report(true); // this episode's place (and its completion) before it goes
      const url = `/book/reader?id=${id}&${at}=1`;
      if (window.Turbo && typeof window.Turbo.visit === 'function') window.Turbo.visit(url);
      else window.location.assign(url);
    };

    // ---- EPUB pages ----------------------------------------------------------
    // Each chapter is laid out as pages: the parent injects a style sheet into
    // the (same-origin, script-less) frame that gives the body the frame's
    // height and flows it into columns, so the overflow runs sideways and a
    // page is exactly one frame width (body padding PAD each side + a column
    // gap of 2*PAD makes the stride equal the width). Wide frames get more than
    // one column per page so lines stay a readable length. A chapter that
    // can't be paged (no <body>, e.g. an SVG spine item, or a fixed-layout
    // document — those carry a viewport <meta>) stays a scrolling chapter.
    // The text and its margins follow the display scale (Settings -> This
    // screen): app.css gives the frame element a font size of 16px times the
    // scale, 16px being the size a book is written for. The book's own root and
    // body sizes are multiplied by it rather than replaced, so a book that sets
    // either keeps its proportions; at scale 1 neither is touched.
    let textScale = 1;
    let ownRoot = 16; // the chapter's own sizes, read before the page style goes in
    let ownBody = 16;
    const PAD = 40;          // px at scale 1, horizontal page margin; the column gap is twice it
    const PAD_V = 28;        // px at scale 1, top and bottom margin
    const MIN_COL_EM = 26;   // a column is at least this many ems wide: two on a 1080p TV
    const padH = () => Math.round(PAD * textScale);
    const padV = () => Math.round(PAD_V * textScale);
    let paged = false;
    let page = 0;
    let pages = 1;
    let anchor = null; // a live Range at the top of the current page: what a resize keeps on screen

    const frameDoc = () => {
      try { return (frame && frame.contentDocument) || null; } catch (e) { return null; }
    };
    const scroller = (d) => d.scrollingElement || d.documentElement;

    const pageCSS = (n) => `
html { height: 100% !important; overflow: hidden !important;${textScale === 1 ? '' : ` font-size: ${ownRoot * textScale}px !important;`} }
body { position: relative !important; margin: 0 !important; padding: ${padV()}px ${padH()}px !important;${textScale === 1 ? '' : ` font-size: ${ownBody * textScale}px !important;`} height: 100% !important;
  box-sizing: border-box !important; width: auto !important; max-width: none !important;
  column-count: ${n} !important; column-gap: ${2 * padH()}px !important; column-fill: auto !important;
  overflow-wrap: break-word; }
img, video { max-width: 100% !important; max-height: calc(100vh - ${2 * padV()}px) !important;
  object-fit: contain; break-inside: avoid; }
svg { max-width: 100% !important; max-height: calc(100vh - ${2 * padV()}px) !important; }
table, pre { max-width: 100%; }
pre { white-space: pre-wrap !important; }
#hespera-pages-end { position: absolute !important; top: 0 !important; width: 1px !important; height: 1px !important;
  margin: 0 !important; padding: 0 !important; visibility: hidden !important; }`;

    // Lay the loaded chapter out as pages (or leave it scrolling) and measure.
    const layout = () => {
      const d = frameDoc();
      paged = false;
      if (!d || !d.body || d.querySelector('meta[name="viewport"]')) return;
      const view = d.defaultView || window;
      textScale = (parseFloat(window.getComputedStyle(frame).fontSize) || 16) / 16;
      let style = d.getElementById('hespera-pages');
      if (!style) {
        ownRoot = parseFloat(view.getComputedStyle(d.documentElement).fontSize) || 16;
        ownBody = parseFloat(view.getComputedStyle(d.body).fontSize) || 16;
        style = d.createElementNS(d.documentElement.namespaceURI || 'http://www.w3.org/1999/xhtml', 'style');
        style.setAttribute('id', 'hespera-pages');
        (d.head || d.documentElement).appendChild(style);
      }
      const width = scroller(d).clientWidth;
      const cols = Math.max(1, Math.floor(width / (MIN_COL_EM * ownBody * textScale + 2 * padH())));
      style.textContent = pageCSS(cols);
      paged = true;
      measure();
    };
    // Count the pages, then pad the chapter out to whole pages. The last page
    // is usually only partly filled, and the browser won't scroll past the end
    // of the content — so without the marker the last page could never be
    // shown, and Next could never reach the next chapter.
    const measure = () => {
      const d = frameDoc();
      if (!d || !d.body) return;
      let end = d.getElementById('hespera-pages-end');
      if (!end) {
        end = d.createElementNS(d.documentElement.namespaceURI || 'http://www.w3.org/1999/xhtml', 'div');
        end.setAttribute('id', 'hespera-pages-end');
        end.setAttribute('aria-hidden', 'true');
      }
      d.body.appendChild(end); // last, so a re-measure after a resize starts clean
      end.style.left = '0px';
      const se = scroller(d);
      const w = se.clientWidth;
      // The small tolerance keeps a rounding sliver from counting as a page.
      pages = w > 0 ? Math.max(1, Math.ceil(se.scrollWidth / w - 0.01)) : 1;
      end.style.left = `${pages * w - 1}px`;
    };
    // The text at the top-left of the page on screen, as a live Range (it
    // follows its text through any re-layout). Chromium/WebKit only; without
    // it a resize falls back to the fraction.
    const topOfPage = (d) => {
      if (typeof d.caretRangeFromPoint !== 'function') return null;
      const r = d.caretRangeFromPoint(padH() + 2, padV() + 2);
      if (!r || !r.startContainer || r.startContainer.nodeType !== 3) return null;
      const len = r.startContainer.length;
      if (r.startOffset < len) r.setEnd(r.startContainer, r.startOffset + 1); // a collapsed range has no box
      return r;
    };
    const pageOf = (d, range) => {
      const rect = range.getBoundingClientRect();
      const se = scroller(d);
      const w = se.clientWidth;
      if (!rect || w <= 0 || (rect.width === 0 && rect.height === 0)) return null;
      return Math.floor((rect.left + se.scrollLeft) / w);
    };
    const goTo = (p, keepAnchor) => {
      page = Math.min(Math.max(p, 0), pages - 1);
      const d = frameDoc();
      if (d && paged) {
        scroller(d).scrollLeft = page * scroller(d).clientWidth;
        if (!keepAnchor) anchor = topOfPage(d);
      }
      show(false);
    };

    const fraction = () => {
      if (kind !== 'epub') return 0;
      if (!laidOut) return restoreFraction; // where it is about to open, not page 1 of nothing
      if (paged) return pages > 1 ? page / (pages - 1) : 0;
      const d = frameDoc();
      if (!d || !d.documentElement) return 0;
      const el = d.documentElement;
      const span = el.scrollHeight - el.clientHeight;
      return span > 0 ? Math.min(1, Math.max(0, el.scrollTop / span)) : 0;
    };

    // The end of the book: the last chapter's last page (a fraction test can
    // never pass on a one-page last chapter, whose fraction is always 0).
    const atBookEnd = () => idx === entries.length - 1 &&
      (kind !== 'epub' || (paged ? page >= pages - 1 : fraction() > 0.98));

    const report = (force, unloading) => {
      const now = Date.now();
      if (!force && now - lastReport < 15000) return;
      if (atBookEnd()) reachedEnd = true;
      const body = JSON.stringify({
        book_id: bookID, spine_index: idx, scroll_fraction: fraction(), completed: reachedEnd,
      });
      if (unloading && body === lastBody) return;
      lastReport = now;
      lastBody = body;
      if (navigator.sendBeacon) {
        navigator.sendBeacon('/book/reading-progress', new Blob([body], { type: 'application/json' }));
      } else {
        fetch('/book/reading-progress', { method: 'POST', body, headers: { 'Content-Type': 'application/json' } });
      }
      dropStartParam();
    };

    // Prev/Next are dimmed at the ends, never `disabled`: Chrome blurs a
    // focused control the moment it becomes disabled, which would drop the
    // remote's ring to <body> on the last page of every book.
    const setOff = (btn, off) => { if (btn) btn.setAttribute('aria-disabled', off ? 'true' : 'false'); };

    // Update the label and buttons; with load=true also load the chapter/page.
    const show = (load) => {
      const atStart = idx <= 0 && (!paged || page <= 0);
      const atEnd = idx >= entries.length - 1 && (!paged || page >= pages - 1);
      setOff(prevBtn, atStart && !prevBook);
      setOff(nextBtn, atEnd && !nextBook);
      root.dataset.page = String(page);
      root.dataset.pages = String(pages);
      if (posLabel) {
        if (kind !== 'epub') posLabel.textContent = `${idx + 1} / ${entries.length}`;
        else {
          const chapter = `Chapter ${idx + 1} of ${entries.length}`;
          posLabel.textContent = paged && pages > 1 ? `${chapter} · Page ${page + 1} of ${pages}` : chapter;
        }
      }
      if (!load) return;
      if (kind === 'epub' && frame) {
        laidOut = false;
        frame.src = assetBase + entries[idx];
      } else if (pageImg) {
        pageImg.src = assetBase + entries[idx];
        if (stage) stage.scrollTop = 0;
      }
    };

    // Move one chapter (EPUB) or one image (CBZ). toEnd opens the chapter on
    // its last page — what Prev means when it crosses back over a boundary.
    const step = (delta, toEnd) => {
      const next = idx + delta;
      if (next < 0) { if (prevBook) openBook(prevBook, 'end'); return; }
      if (next >= entries.length) { if (nextBook) openBook(nextBook, 'begin'); return; }
      report(true); // flush the position we're leaving
      idx = next;
      restoreFraction = toEnd ? 1 : 0;
      page = 0;
      pages = 1;
      paged = false;
      anchor = null;
      show(true);
      if (kind === 'epub') reportOnLoad = true; // the new chapter's place is known once it's laid out
      else report(true);
    };

    // One page forward or back; at a chapter's edge, into the next/previous one.
    const turn = (delta) => {
      if (kind === 'epub' && paged) {
        const p = page + delta;
        if (p >= 0 && p < pages) { goTo(p); report(false); return; }
      }
      step(delta, delta < 0 && kind === 'epub');
    };

    const TURN_KEYS = { ArrowRight: 1, ArrowLeft: -1, PageDown: 1, PageUp: -1 };
    const keyDelta = (e) => (e.key === ' ' ? (e.shiftKey ? -1 : 1) : TURN_KEYS[e.key] || 0);

    // ←/→ (and PageUp/PageDown/Space) on the focused stage turn pages. Handled
    // here — the stage's listener runs before couch.js's document one — and
    // consumed so the remote's arrows turn the page instead of moving the ring.
    // ↑/↓ stay couch's: they take the ring up to Prev/Next.
    const onStageKey = (e) => {
      const d = keyDelta(e);
      if (!d) return;
      e.preventDefault();
      e.stopPropagation();
      turn(d);
    };

    // Inside the frame (after a click into the text): the same keys, and the
    // wheel turns one page per gesture — a gesture ends after a short quiet
    // spell, so a trackpad's stream of events doesn't flick through a chapter.
    let lastWheel = 0;
    // A key pressed inside the frame never reaches this page's document, so
    // the back keys are handed on to it: couch.js's Back (to the shelf the
    // book is listed on) works after a click into the text too.
    const BACK_KEYS = ['Escape', 'Backspace', 'BrowserBack', 'GoBack'];
    const onFrameKey = (e) => {
      if (BACK_KEYS.includes(e.key)) {
        e.preventDefault();
        document.dispatchEvent(new KeyboardEvent('keydown', { key: e.key, bubbles: true, cancelable: true }));
        return;
      }
      if (!paged) return; // a scrolling chapter keeps its native keys
      onStageKey(e);
    };
    const onFrameWheel = (e) => {
      if (!paged) return;
      e.preventDefault();
      const now = Date.now();
      const fresh = now - lastWheel > 250;
      lastWheel = now;
      if (!fresh) return;
      const d = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : e.deltaY;
      if (d) turn(d > 0 ? 1 : -1);
    };
    // Anything else that scrolls the frame (an in-chapter link, find-in-page)
    // lands mid-page; snap to the page that holds the target.
    const onFrameScroll = () => {
      const d = frameDoc();
      if (paged && d) {
        const se = scroller(d);
        const w = se.clientWidth;
        if (w > 0 && Math.abs(se.scrollLeft - page * w) > 2) {
          goTo(Math.floor((se.scrollLeft + 2) / w));
        }
      }
      report(false);
    };

    const onFrameLoad = () => {
      const d = frameDoc();
      if (!d) return;
      layout();
      if (paged) {
        goTo(Math.round(restoreFraction * (pages - 1)));
      } else {
        // A scrolling chapter: restore the stored scroll, as before paging.
        if (restoreFraction > 0 && d.documentElement) {
          const el = d.documentElement;
          el.scrollTop = restoreFraction * (el.scrollHeight - el.clientHeight);
        }
        show(false);
      }
      restoreFraction = 0;
      laidOut = true;
      d.addEventListener('scroll', onFrameScroll, { passive: true });
      d.addEventListener('keydown', onFrameKey);
      d.addEventListener('wheel', onFrameWheel, { passive: false });
      if (reportOnLoad) { reportOnLoad = false; report(true); }
    };
    if (frame) frame.addEventListener('load', onFrameLoad);

    // A resize re-measures and keeps the same place in the chapter.
    let resizeObs = null;
    if (frame && typeof ResizeObserver === 'function') {
      resizeObs = new ResizeObserver(() => {
        if (!paged) return;
        const f = fraction();
        const held = anchor;
        layout();
        if (!paged) return;
        const d = frameDoc();
        const p = held && d ? pageOf(d, held) : null;
        if (p !== null) goTo(p, true); // the same words stay on screen
        else goTo(Math.round(f * (pages - 1)));
      });
      resizeObs.observe(frame);
    }

    const onPrev = () => turn(-1);
    const onNext = () => turn(1);
    if (prevBtn) prevBtn.addEventListener('click', onPrev);
    if (nextBtn) nextBtn.addEventListener('click', onNext);
    if (stage) stage.addEventListener('keydown', onStageKey);

    // pagehide as well as beforeunload, which iPhones never fire; where both do,
    // the second has nothing new to say.
    const onUnload = () => report(true, true);
    window.addEventListener('beforeunload', onUnload);
    window.addEventListener('pagehide', onUnload);

    teardown = () => {
      report(true);
      window.removeEventListener('beforeunload', onUnload);
      window.removeEventListener('pagehide', onUnload);
      if (frame) frame.removeEventListener('load', onFrameLoad);
      if (resizeObs) resizeObs.disconnect();
      if (prevBtn) prevBtn.removeEventListener('click', onPrev);
      if (nextBtn) nextBtn.removeEventListener('click', onNext);
      if (stage) stage.removeEventListener('keydown', onStageKey);
      teardown = null;
    };

    show(true);
    if (stage) stage.focus();
  }

  document.addEventListener('turbo:load', boot);
  // before-render too: Turbo skips before-cache after a non-GET form submit.
  const leave = () => { if (teardown) teardown(); if (zoomTeardown) zoomTeardown(); if (epubTeardown) epubTeardown(); };
  document.addEventListener('turbo:before-cache', leave);
  document.addEventListener('turbo:before-render', leave);
  if (document.readyState !== 'loading') boot();
  else document.addEventListener('DOMContentLoaded', boot, { once: true });
})();
