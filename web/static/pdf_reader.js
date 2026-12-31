// pdf_reader.js — the PDF reading surface (#bookReader[data-kind=pdf]), on
// nib's vendored pdf.js (web/static/vendor/pdfjs: pdfjs-dist 6.1.200 with
// nib's two marked patches). Boots on turbo:load like the other controllers
// and tears down on turbo:before-cache.
//
// What it does, and the nib pieces it follows:
// - Pages: pdf.js's PDFViewer in the focusable #bookStage. Zoom is nib's
//   group, owned by book_reader.js (the buttons, Ctrl +/−/0, Ctrl+wheel, the
//   per-device fit): it fires hespera:book-fit ("page" = one whole page at a
//   time, "width" = the pages fill the width and scroll) or hespera:book-zoom
//   (a level, kept at a point as nib's zoomAt does), and this file answers
//   every scale change with hespera:book-scale so the level shows. Prev/Next and ←/→/PageUp/PageDown/Space on the stage turn
//   pages; ↑/↓ stay couch.js's, which takes the ring up to the toolbar.
// - Resume: the page goes through the same /book/reading-progress beacon as
//   EPUB and comics (spine_index = page - 1), 15 s throttle plus a flush on
//   leave; completed is reported only once this session reaches the last page.
// - Search (PDFFindController) and Contents (the document's outline).
// - Pages: nib's page sidebar (nib web/app.js buildThumbnails) — a thumbnail
//   per page, the current one marked, a click goes there. Each renders only
//   when it scrolls into the sidebar's view, one at a time, into a small JPEG
//   (a 1,300-page textbook would otherwise hold 1,300 canvases). Pages shows
//   and hides it, remembered per device; the TV hides it (.not-tv), where it
//   would be one more stop between the toolbar and the page.
// - Markup: pdf.js's own highlight / draw / text-box editors, the ones nib's
//   toolbar drives (nib web/app.js setTool). Save serializes the document with
//   saveDocument() and POSTs it to /book/save, which writes it into the file —
//   where nib, and every other PDF reader, finds it. The page's file version
//   rides along; a 412 means the file changed since this page opened it, and
//   the reader offers to save anyway rather than overwriting silently.
//   Leaving the reader with unsaved markup saves it first; closing the window
//   with it asks.
//
// pdf.js is two ES modules loaded with import() the first time a PDF opens
// (pdf_viewer.mjs reads globalThis.pdfjsLib, so pdf.min.mjs comes first).
// window.hesperaPdfjsLoader replaces that load in the jsdom tests.
(() => {
  'use strict';
  if (window.__hesperaPdfReaderBound) return;
  window.__hesperaPdfReaderBound = true;

  const BASE = '/static/vendor/pdfjs/';
  let teardown = null;
  let libPromise = null;

  const loadLib = (root) => {
    if (typeof window.hesperaPdfjsLoader === 'function') return window.hesperaPdfjsLoader();
    if (!libPromise) {
      libPromise = (async () => {
        const lib = await import(root.dataset.pdfjs);
        const viewer = await import(root.dataset.pdfjsViewer);
        lib.GlobalWorkerOptions.workerSrc = root.dataset.pdfjsWorker;
        return { lib, viewer };
      })();
      libPromise.catch(() => { libPromise = null; }); // a failed load may be retried on the next page
    }
    return libPromise;
  };

  function boot() {
    const root = document.getElementById('bookReader');
    if (!root || root.dataset.kind !== 'pdf' || root.__hesperaPdfBooted) return;
    root.__hesperaPdfBooted = true;

    const $ = (id) => document.getElementById(id);
    const bookID = parseInt(root.dataset.bookId, 10) || 0;
    const stage = $('bookStage');
    const pagesEl = $('pdfPages');
    if (!bookID || !stage || !pagesEl) return;
    const posLabel = $('bookPos');
    const prevBtn = $('bookPrevBtn');
    const nextBtn = $('bookNextBtn');
    const findBtn = $('pdfFindBtn');
    const findForm = $('pdfFind');
    const findQ = $('pdfFindQ');
    const findPrev = $('pdfFindPrev');
    const findCount = $('pdfFindCount');
    const outlineBtn = $('pdfOutlineBtn');
    const outline = $('pdfOutline');
    const outlineList = $('pdfOutlineList');
    const outlineClose = $('pdfOutlineClose');
    const saveBtn = $('pdfSaveBtn');
    const saveAnyway = $('pdfSaveAnyway');
    const statusEl = $('pdfStatus');
    const statusText = $('pdfStatusText');
    const fallback = $('pdfFallback');
    const toolBtns = Array.from(root.querySelectorAll('[data-pdf-tool]'));
    const thumbs = $('pdfThumbs');
    const thumbList = $('pdfThumbList');
    const thumbsBtn = $('pdfThumbsBtn');

    // A Turbo snapshot of this page keeps the last visit's rendered pages and
    // outline; the viewer builds its own.
    pagesEl.textContent = '';
    if (outlineList) outlineList.textContent = '';
    if (thumbList) thumbList.textContent = '';

    let alive = true;
    let lib = null;
    let V = null;
    let bus = null;
    let link = null;
    let viewer = null;
    let loadingTask = null;
    let pdfDoc = null;
    let numPages = 0;
    let loadedLength = 0; // bytes pdf.js loaded: every save is these plus an appended update
    let pageNum = Math.max(0, parseInt(root.dataset.startIndex, 10) || 0) + 1;
    let ready = false;
    const dropStartParam = window.hesperaStartParam();
    let tool = null;
    let dirty = false;
    let saving = null;
    let leaving = false;
    let version = root.dataset.fileVersion || '';
    let lastReport = 0;
    let lastBody = ''; // the newest save
    let reachedEnd = false;
    let lastQuery = '';
    let resizeObs = null;
    let thumbObs = null;
    const thumbURLs = [];

    const setStatus = (text, { anyway = false, fallbackLink = false } = {}) => {
      if (!statusEl) return;
      statusEl.hidden = !text;
      if (statusText) statusText.textContent = text || '';
      if (saveAnyway) saveAnyway.hidden = !anyway;
      if (fallback) fallback.hidden = !fallbackLink;
    };
    // Dimmed, never `disabled`: Chrome blurs a focused control the moment it
    // becomes disabled, which would drop the remote's ring to <body>.
    const setOff = (btn, off) => { if (btn) btn.setAttribute('aria-disabled', off ? 'true' : 'false'); };
    const setDirty = (on) => {
      dirty = on;
      setOff(saveBtn, !on);
      if (saveBtn) saveBtn.classList.toggle('is-on', on);
    };

    const show = () => {
      setOff(prevBtn, pageNum <= 1);
      setOff(nextBtn, !numPages || pageNum >= numPages);
      if (posLabel) posLabel.textContent = numPages ? `Page ${pageNum} of ${numPages}` : '';
    };

    const report = (force, unloading) => {
      if (!ready) return;
      const now = Date.now();
      if (!force && now - lastReport < 15000) return;
      if (numPages && pageNum >= numPages) reachedEnd = true;
      const body = JSON.stringify({ book_id: bookID, spine_index: pageNum - 1, scroll_fraction: 0, completed: reachedEnd });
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

    let zoomed = false; // a chosen level: a resize leaves it alone
    const fit = () => {
      if (!ready || zoomed) return;
      const page = root.dataset.fit !== 'width';
      viewer.scrollMode = page ? V.ScrollMode.PAGE : V.ScrollMode.VERTICAL;
      viewer.currentScaleValue = page ? 'page-fit' : 'page-width';
    };

    const goTo = (n) => {
      if (!ready) return;
      viewer.currentPageNumber = Math.min(Math.max(n, 1), numPages);
    };
    const turn = (d) => goTo(pageNum + d);

    const TURN_KEYS = { ArrowRight: 1, ArrowLeft: -1, PageDown: 1, PageUp: -1 };
    // Only while the stage itself has focus: a key typed into a text box, or
    // an arrow nudging a selected mark, belongs to pdf.js.
    const onStageKey = (e) => {
      if (e.target !== stage) return;
      const d = e.key === ' ' ? (e.shiftKey ? -1 : 1) : TURN_KEYS[e.key] || 0;
      if (!d) return;
      e.preventDefault();
      e.stopPropagation();
      turn(d);
    };

    // ---- markup ---------------------------------------------------------------
    const setTool = (name) => {
      if (!ready) return;
      const next = tool === name ? null : name;
      try {
        viewer.annotationEditorMode = { mode: next ? lib.AnnotationEditorType[next] : lib.AnnotationEditorType.NONE };
      } catch (err) {
        // pdf.js turns the editor off for a PDF whose permissions forbid it.
        setStatus("This PDF doesn't allow markup.");
        return;
      }
      tool = next;
      toolBtns.forEach((b) => {
        const on = b.dataset.pdfTool === tool;
        b.setAttribute('aria-pressed', on ? 'true' : 'false');
        b.classList.toggle('is-on', on);
      });
    };

    // Resolves true once the file on disk holds the markup.
    const save = (overwrite) => {
      if (saving) return saving;
      if (!ready || !dirty) return Promise.resolve(true);
      saving = (async () => {
        setStatus('Saving…');
        try {
          if (!loadedLength) loadedLength = (await pdfDoc.getDownloadInfo()).length;
          const bytes = await pdfDoc.saveDocument();
          // pdf.js saves incrementally — the file as loaded, then an update —
          // so only the update travels (handlers_books_save.go). Posting the
          // whole PDF cost the tab ~15x the file's size: a 476 MB textbook
          // was killed by the OOM killer. Save anyway replaces a file someone
          // else changed, whose start isn't what was loaded: whole PDF.
          let q = `id=${bookID}&v=${encodeURIComponent(version)}`;
          let body = bytes;
          if (overwrite) q += '&overwrite=1';
          else if (loadedLength > 0 && bytes.length > loadedLength) {
            q += `&base=${loadedLength}`;
            body = bytes.subarray(loadedLength);
          } else {
            setStatus("Couldn't save: the saved document is shorter than the one loaded.");
            return false;
          }
          const res = await fetch(`/book/save?${q}`, {
            method: 'POST', body, headers: { 'Content-Type': overwrite ? 'application/pdf' : 'application/octet-stream' },
          });
          let reply = {};
          try { reply = await res.json(); } catch (e) { reply = {}; }
          if (res.status === 412) {
            setStatus('This file changed after you opened it. Saving now would replace those changes.', { anyway: true });
            return false;
          }
          if (!res.ok) {
            setStatus(reply.message || "Couldn't save.");
            return false;
          }
          if (reply.version) version = reply.version;
          setDirty(false);
          setStatus('');
          return true;
        } catch (err) {
          setStatus(`Couldn't save: ${(err && err.message) || err}`);
          return false;
        }
      })().finally(() => { saving = null; });
      return saving;
    };

    // ---- search -----------------------------------------------------------------
    const find = (previous) => {
      if (!ready || !findQ) return;
      const query = findQ.value.trim();
      if (!query) { if (findCount) findCount.textContent = ''; return; }
      bus.dispatch('find', {
        source: null, type: query === lastQuery ? 'again' : '', query,
        caseSensitive: false, entireWord: false, highlightAll: true, findPrevious: !!previous, matchDiacritics: false,
      });
      lastQuery = query;
    };
    const showCount = (state, matches) => {
      if (!findCount) return;
      if (matches && matches.total > 0) findCount.textContent = `${matches.current} of ${matches.total}`;
      else if (state === V.FindState.NOT_FOUND) findCount.textContent = 'Not found';
    };

    // ---- contents -----------------------------------------------------------------
    const closeOutline = (focus) => {
      if (!outline || outline.hidden) return;
      outline.hidden = true;
      if (outlineBtn) outlineBtn.setAttribute('aria-expanded', 'false');
      if (focus) focus.focus();
    };
    const buildOutline = (items, into) => {
      for (const item of items) {
        const li = document.createElement('li');
        if (item.dest) {
          const b = document.createElement('button');
          b.type = 'button';
          b.className = 'pdf-outline-item';
          b.textContent = item.title || '';
          b.addEventListener('click', () => {
            link.goToDestination(item.dest);
            closeOutline(stage);
          });
          li.appendChild(b);
        } else {
          const span = document.createElement('span');
          span.textContent = item.title || '';
          li.appendChild(span);
        }
        if (item.items && item.items.length) {
          const ol = document.createElement('ol');
          buildOutline(item.items, ol);
          li.appendChild(ol);
        }
        into.appendChild(li);
      }
    };

    // ---- pages sidebar ----------------------------------------------------------------
    const THUMB_KEY = 'hespera.pdfThumbs';
    const THUMB_PX = 150; // nib's thumbnail width
    const thumbQueue = [];
    let thumbBusy = false;
    let thumbCanvas = null;

    const thumbAt = (n) => (thumbList ? thumbList.children[n - 1] : null);
    // The current page's thumbnail, marked and kept in the sidebar's view —
    // by its own scrollTop, so the window never scrolls with it.
    const markThumb = () => {
      if (!thumbList) return;
      const prev = thumbList.querySelector('.pdf-thumb.is-current');
      if (prev) { prev.classList.remove('is-current'); prev.removeAttribute('aria-current'); }
      const li = thumbAt(pageNum);
      const b = li && li.firstElementChild;
      if (!b) return;
      b.classList.add('is-current');
      b.setAttribute('aria-current', 'page');
      if (!thumbs || thumbs.hidden) return;
      const top = li.offsetTop;
      const bottom = top + li.offsetHeight;
      if (top < thumbs.scrollTop) thumbs.scrollTop = top;
      else if (bottom > thumbs.scrollTop + thumbs.clientHeight) thumbs.scrollTop = bottom - thumbs.clientHeight;
    };

    const renderThumbs = async () => {
      if (thumbBusy) return;
      thumbBusy = true;
      try {
        while (alive && thumbQueue.length) {
          const n = thumbQueue.shift();
          const li = thumbAt(n);
          const img = li && li.querySelector('img');
          if (!img) continue;
          const page = await pdfDoc.getPage(n);
          if (!alive) return;
          const base = page.getViewport({ scale: 1 });
          const dpr = Math.min(window.devicePixelRatio || 1, 2);
          const viewport = page.getViewport({ scale: (THUMB_PX * dpr) / base.width });
          if (!thumbCanvas) thumbCanvas = document.createElement('canvas');
          thumbCanvas.width = Math.ceil(viewport.width);
          thumbCanvas.height = Math.ceil(viewport.height);
          const ctx = thumbCanvas.getContext('2d');
          await page.render({ canvasContext: ctx, viewport }).promise;
          if (!alive) return;
          const blob = await new Promise((res) => thumbCanvas.toBlob(res, 'image/jpeg', 0.8));
          if (!alive || !blob) continue;
          const url = URL.createObjectURL(blob);
          thumbURLs.push(url);
          img.style.aspectRatio = `${base.width} / ${base.height}`;
          img.src = url;
          page.cleanup();
        }
      } catch (err) {
        if (alive) console.warn('pdf_reader: a page thumbnail failed', err);
      } finally {
        thumbBusy = false;
      }
    };
    const wantThumb = (n) => {
      thumbQueue.push(n);
      renderThumbs();
    };

    const buildThumbs = async () => {
      if (!thumbList || !thumbs) return;
      // Every placeholder takes page 1's shape until its own page renders.
      let ratio = '1 / 1.294';
      try {
        const first = (await pdfDoc.getPage(1)).getViewport({ scale: 1 });
        ratio = `${first.width} / ${first.height}`;
      } catch (e) { /* keep the letter-size guess */ }
      if (!alive) return;
      const frag = document.createDocumentFragment();
      for (let n = 1; n <= numPages; n++) {
        const li = document.createElement('li');
        const b = document.createElement('button');
        b.type = 'button';
        b.className = 'pdf-thumb';
        b.dataset.page = String(n);
        b.setAttribute('aria-label', `Page ${n}`);
        const img = document.createElement('img');
        img.className = 'pdf-thumb-img';
        img.alt = '';
        img.style.aspectRatio = ratio;
        const num = document.createElement('span');
        num.textContent = String(n);
        b.append(img, num);
        li.appendChild(b);
        frag.appendChild(li);
      }
      thumbList.appendChild(frag);
      if (typeof IntersectionObserver === 'function') {
        thumbObs = new IntersectionObserver((entries) => {
          for (const e of entries) {
            if (!e.isIntersecting) continue;
            thumbObs.unobserve(e.target);
            wantThumb(parseInt(e.target.dataset.page, 10));
          }
        }, { root: thumbs, rootMargin: '400px 0px' });
        thumbList.querySelectorAll('.pdf-thumb').forEach((b) => thumbObs.observe(b));
      } else {
        for (let n = 1; n <= numPages; n++) wantThumb(n);
      }
      markThumb();
    };

    const showThumbs = (on) => {
      if (!thumbs) return;
      thumbs.hidden = !on;
      if (thumbsBtn) thumbsBtn.setAttribute('aria-pressed', on ? 'true' : 'false');
      if (on) markThumb();
    };
    try { showThumbs(window.localStorage.getItem(THUMB_KEY) !== '0'); } catch (e) { showThumbs(true); }

    // ---- listeners ------------------------------------------------------------------
    const onPrev = () => turn(-1);
    const onNext = () => turn(1);
    const onFit = () => { zoomed = false; fit(); };
    // nib's zoomAt (web/app.js): the point under (x, y) — the stage's middle
    // for the buttons — is held as a fraction of its page, pdf.js rescales,
    // and the view moves by however far that fraction now is from where it was.
    const onZoom = (e) => {
      if (!ready) return;
      const d = e.detail || {};
      const r = stage.getBoundingClientRect();
      const x = d.x === undefined ? r.left + stage.clientWidth / 2 : Math.min(Math.max(d.x, r.left), r.left + stage.clientWidth);
      const y = d.y === undefined ? r.top + stage.clientHeight / 2 : Math.min(Math.max(d.y, r.top), r.top + stage.clientHeight);
      const at = document.elementFromPoint ? document.elementFromPoint(x, y) : null;
      const under = at && at.closest ? at.closest('.page') : null;
      const pv = viewer.getPageView ? viewer.getPageView(viewer.currentPageNumber - 1) : null;
      const div = under && stage.contains(under) ? under : pv && pv.div;
      const was = div ? div.getBoundingClientRect() : null;
      zoomed = true;
      viewer.currentScale = d.scale;
      if (!was || !was.width || !was.height) return;
      const now = div.getBoundingClientRect();
      stage.scrollLeft += now.left + (x - was.left) / was.width * now.width - x;
      stage.scrollTop += now.top + (y - was.top) / was.height * now.height - y;
    };
    const onTool = (e) => setTool(e.currentTarget.dataset.pdfTool);
    const onSave = () => { if (dirty) save(false); };
    const onSaveAnyway = () => save(true);
    const onFindBtn = () => {
      if (!findForm) return;
      findForm.hidden = !findForm.hidden;
      findBtn.setAttribute('aria-expanded', findForm.hidden ? 'false' : 'true');
      if (!findForm.hidden && findQ) findQ.focus();
    };
    const onFindSubmit = (e) => { e.preventDefault(); find(false); };
    const onFindPrev = () => find(true);
    const onOutlineBtn = () => {
      if (!outline) return;
      if (!outline.hidden) { closeOutline(outlineBtn); return; }
      outline.hidden = false;
      outlineBtn.setAttribute('aria-expanded', 'true');
      const first = outline.querySelector('button.pdf-outline-item');
      if (first) first.focus();
    };
    const onOutlineClose = () => closeOutline(outlineBtn);
    const onThumbsBtn = () => {
      const on = thumbs ? thumbs.hidden : false;
      showThumbs(on);
      try { window.localStorage.setItem(THUMB_KEY, on ? '1' : '0'); } catch (e) { /* not remembered */ }
    };
    const onThumbClick = (e) => {
      const b = e.target.closest('.pdf-thumb');
      if (b) goTo(parseInt(b.dataset.page, 10));
    };
    // Leaving with unsaved markup: hold the visit, save, then go. A failed
    // save keeps the page, with the reason on screen.
    const onBeforeVisit = (e) => {
      if (!dirty || leaving) return;
      e.preventDefault();
      const url = e.detail && e.detail.url;
      save(false).then((ok) => {
        if (!ok || !url) return;
        leaving = true;
        if (window.Turbo && typeof window.Turbo.visit === 'function') window.Turbo.visit(url);
        else window.location.assign(url);
      });
    };
    // A confirmed delete (confirm.js lets only the OK'd submit through) takes
    // the file away: unsaved marks have nowhere to go, and saving them on the
    // way out would fail and hold the page.
    const onDeleteSubmit = (e) => {
      if (e.target && e.target.matches && e.target.matches('form[data-book-delete]')) setDirty(false);
    };
    const onUnload = (e) => {
      report(true, true);
      if (dirty) { e.preventDefault(); e.returnValue = ''; }
    };
    // iPhones never fire beforeunload; where both do, the second has nothing new
    // to say.
    const onPageHide = () => report(true, true);

    if (prevBtn) prevBtn.addEventListener('click', onPrev);
    if (nextBtn) nextBtn.addEventListener('click', onNext);
    stage.addEventListener('keydown', onStageKey);
    root.addEventListener('hespera:book-fit', onFit);
    root.addEventListener('hespera:book-zoom', onZoom);
    toolBtns.forEach((b) => b.addEventListener('click', onTool));
    if (saveBtn) saveBtn.addEventListener('click', onSave);
    if (saveAnyway) saveAnyway.addEventListener('click', onSaveAnyway);
    if (findBtn) findBtn.addEventListener('click', onFindBtn);
    if (findForm) findForm.addEventListener('submit', onFindSubmit);
    if (findPrev) findPrev.addEventListener('click', onFindPrev);
    if (outlineBtn) outlineBtn.addEventListener('click', onOutlineBtn);
    if (outlineClose) outlineClose.addEventListener('click', onOutlineClose);
    if (thumbsBtn) thumbsBtn.addEventListener('click', onThumbsBtn);
    if (thumbList) thumbList.addEventListener('click', onThumbClick);
    document.addEventListener('turbo:before-visit', onBeforeVisit);
    root.addEventListener('submit', onDeleteSubmit);
    window.addEventListener('beforeunload', onUnload);
    window.addEventListener('pagehide', onPageHide);
    setDirty(false);
    show();

    teardown = () => {
      alive = false;
      report(true);
      if (prevBtn) prevBtn.removeEventListener('click', onPrev);
      if (nextBtn) nextBtn.removeEventListener('click', onNext);
      stage.removeEventListener('keydown', onStageKey);
      root.removeEventListener('hespera:book-fit', onFit);
      root.removeEventListener('hespera:book-zoom', onZoom);
      toolBtns.forEach((b) => b.removeEventListener('click', onTool));
      if (saveBtn) saveBtn.removeEventListener('click', onSave);
      if (saveAnyway) saveAnyway.removeEventListener('click', onSaveAnyway);
      if (findBtn) findBtn.removeEventListener('click', onFindBtn);
      if (findForm) findForm.removeEventListener('submit', onFindSubmit);
      if (findPrev) findPrev.removeEventListener('click', onFindPrev);
      if (outlineBtn) outlineBtn.removeEventListener('click', onOutlineBtn);
      if (outlineClose) outlineClose.removeEventListener('click', onOutlineClose);
      if (thumbsBtn) thumbsBtn.removeEventListener('click', onThumbsBtn);
      if (thumbList) thumbList.removeEventListener('click', onThumbClick);
      if (thumbObs) thumbObs.disconnect();
      thumbQueue.length = 0;
      // Drop the images' src first: Turbo copies the page for its snapshot
      // after this runs, and a copied <img> would load a revoked URL.
      root.querySelectorAll('img[src^="blob:"]').forEach((i) => i.removeAttribute('src'));
      thumbURLs.forEach((u) => URL.revokeObjectURL(u));
      document.removeEventListener('turbo:before-visit', onBeforeVisit);
      root.removeEventListener('submit', onDeleteSubmit);
      window.removeEventListener('beforeunload', onUnload);
      window.removeEventListener('pagehide', onPageHide);
      if (resizeObs) resizeObs.disconnect();
      // A visit Turbo could not hold (history Back) still saves: the window
      // lives on across a Turbo visit, so the upload finishes. The document
      // goes only once nothing is reading it.
      const pending = dirty ? save(false) : (saving || Promise.resolve());
      // pdf.js 6 frees a document through its loading task; the document
      // itself has no destroy().
      pending.finally(() => { if (loadingTask) loadingTask.destroy(); });
      teardown = null;
    };

    loadLib(root).then(async (mods) => {
      if (!alive) return;
      lib = mods.lib;
      V = mods.viewer;
      bus = new V.EventBus();
      link = new V.PDFLinkService({
        eventBus: bus, externalLinkTarget: V.LinkTarget.BLANK, externalLinkRel: 'noopener noreferrer nofollow',
      });
      const findController = new V.PDFFindController({ eventBus: bus, linkService: link });
      viewer = new V.PDFViewer({
        container: stage,
        viewer: pagesEl,
        eventBus: bus,
        linkService: link,
        findController,
        l10n: new V.GenericL10n('en-US'),
        annotationMode: lib.AnnotationMode.ENABLE_FORMS,
        annotationEditorMode: lib.AnnotationEditorType.NONE,
        imageResourcesPath: `${BASE}images/`,
        // pdf.js's own default palette (its AppOptions.highlightEditorColors).
        // Without one, creating a highlight throws in pdf.js
        // (getNonHCMColorName reads a null map) and leaves a half-made mark.
        annotationEditorHighlightColors: 'yellow=#FFFF98,green=#53FFBC,blue=#80EBFF,pink=#FFCBE6,red=#FF4F5F',
      });
      link.setViewer(viewer);

      bus.on('pagesinit', () => {
        if (!alive) return;
        ready = true;
        fit();
        goTo(pageNum);
        show();
      });
      bus.on('pagechanging', (e) => {
        pageNum = e.pageNumber;
        show();
        markThumb();
        if (numPages && pageNum >= numPages) report(true); // the end is earned now, not 15 s later
        else report(false);
      });
      bus.on('scalechanging', (e) => {
        root.dispatchEvent(new CustomEvent('hespera:book-scale', { detail: e.scale }));
      });
      bus.on('updatefindmatchescount', (e) => showCount(null, e.matchesCount));
      bus.on('updatefindcontrolstate', (e) => showCount(e.state, e.matchesCount));

      loadingTask = lib.getDocument({
        url: `/book/file/${bookID}`,
        cMapUrl: `${BASE}cmaps/`,
        cMapPacked: true,
        wasmUrl: new URL(`${BASE}wasm/`, document.baseURI).href,
      });
      const doc = await loadingTask.promise;
      if (!alive) { loadingTask.destroy(); return; }
      pdfDoc = doc;
      numPages = doc.numPages;
      doc.getDownloadInfo().then((info) => { loadedLength = info.length; }, () => {});
      doc.annotationStorage.onSetModified = () => setDirty(true);
      viewer.setDocument(doc);
      link.setDocument(doc, null);

      if (typeof ResizeObserver === 'function') {
        resizeObs = new ResizeObserver(() => fit());
        resizeObs.observe(stage);
      }
      buildThumbs().catch((err) => { if (alive) console.warn('pdf_reader: no page sidebar', err); });
      doc.getOutline().then((items) => {
        if (!alive || !items || !items.length || !outlineList || !outlineBtn) return;
        buildOutline(items, outlineList);
        outlineBtn.hidden = false;
      }).catch(() => { /* no contents: the button stays hidden */ });
    }).catch((err) => {
      if (!alive) return;
      console.warn('pdf_reader: could not open the PDF', err);
      setStatus(`This PDF couldn't be shown here (${(err && err.message) || err}).`, { fallbackLink: true });
    });

    stage.focus();
  }

  document.addEventListener('turbo:load', boot);
  // before-render too: Turbo skips before-cache after a non-GET form submit.
  document.addEventListener('turbo:before-cache', () => { if (teardown) teardown(); });
  document.addEventListener('turbo:before-render', () => { if (teardown) teardown(); });
  if (document.readyState !== 'loading') boot();
  else document.addEventListener('DOMContentLoaded', boot, { once: true });
})();
