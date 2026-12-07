// book_cover.js — two small things for adding books.
//
// 1. A spinner on every Books upload button (.sheet-upload-form). The form is a
//    plain multipart post (data-turbo="false"); while the files go up the
//    button shows a spinner and "Adding…", and a second press does nothing.
//    The button is aria-disabled, never disabled: Chrome drops a focused
//    disabled control's ring on the TV. A page brought back from the
//    back/forward cache gets its button back.
//
// 2. The cover page (#bookCovers, book_cover.html): each PDF's first pages,
//    drawn with the reader's pdf.js when its section scrolls into view, one
//    book at a time. A page picked is drawn again larger and POSTed to
//    /books/cover as a JPEG, which the server scales and keeps as the cover.
//    Only the ranges pdf.js needs are fetched (disableAutoFetch), so a 500 MB
//    textbook costs its first pages, not the whole file.
//
// window.hesperaPdfjsLoader replaces the pdf.js load in the jsdom tests, as in
// pdf_reader.js.
(() => {
  'use strict';
  if (window.__hesperaBookCoverBound) return;
  window.__hesperaBookCoverBound = true;

  // --- upload spinner --------------------------------------------------------
  document.addEventListener('submit', (e) => {
    const form = e.target;
    if (!(form instanceof HTMLFormElement) || !form.classList.contains('sheet-upload-form')) return;
    if (form.dataset.busy) { e.preventDefault(); return; }
    form.dataset.busy = '1';
    const btn = form.querySelector('[type=submit]');
    if (!btn) return;
    btn.dataset.label = btn.innerHTML;
    btn.setAttribute('aria-disabled', 'true');
    btn.innerHTML = '<span class="free-spinner" aria-hidden="true"></span> Adding&hellip;';
  });
  window.addEventListener('pageshow', (e) => {
    if (!e.persisted) return;
    document.querySelectorAll('.sheet-upload-form[data-busy]').forEach((form) => {
      delete form.dataset.busy;
      const btn = form.querySelector('[type=submit]');
      if (btn && btn.dataset.label != null) {
        btn.innerHTML = btn.dataset.label;
        btn.removeAttribute('aria-disabled');
      }
    });
  });

  // --- cover page ------------------------------------------------------------
  const THUMB_PX = 160; // page thumbnail width, CSS px
  const COVER_PX = 960; // the page sent back: its longer side
  let libPromise = null;
  let teardown = null;

  const loadLib = (root) => {
    if (typeof window.hesperaPdfjsLoader === 'function') return window.hesperaPdfjsLoader();
    if (!libPromise) {
      libPromise = (async () => {
        const lib = await import(root.dataset.pdfjs);
        lib.GlobalWorkerOptions.workerSrc = root.dataset.pdfjsWorker;
        return { lib };
      })();
      libPromise.catch(() => { libPromise = null; });
    }
    return libPromise;
  };

  function boot() {
    const root = document.getElementById('bookCovers');
    if (!root || root.__hesperaCoverBooted) return;
    root.__hesperaCoverBooted = true;
    const pages = Math.max(1, parseInt(root.dataset.pages, 10) || 5);
    let alive = true;
    const urls = [];
    const tasks = new Set();
    const queue = [];
    let running = false;

    const open = async (id) => {
      const { lib } = await loadLib(root);
      const task = lib.getDocument({ url: `/book/file/${id}`, disableAutoFetch: true, disableStream: true });
      tasks.add(task);
      try {
        return { doc: await task.promise, task };
      } catch (err) {
        tasks.delete(task);
        throw err;
      }
    };
    const close = ({ doc, task }) => {
      tasks.delete(task);
      try { doc.destroy(); } catch (e) { /* already gone */ }
    };
    const draw = async (doc, n, width, maxSide) => {
      const page = await doc.getPage(n);
      const base = page.getViewport({ scale: 1 });
      const scale = width ? width / base.width : maxSide / Math.max(base.width, base.height);
      const viewport = page.getViewport({ scale });
      const canvas = document.createElement('canvas');
      canvas.width = Math.ceil(viewport.width);
      canvas.height = Math.ceil(viewport.height);
      const ctx = canvas.getContext('2d');
      // White paper under the page: a PDF page is often transparent.
      if (ctx && ctx.fillRect) { ctx.fillStyle = '#fff'; ctx.fillRect(0, 0, canvas.width, canvas.height); }
      await page.render({ canvasContext: ctx, viewport }).promise;
      const blob = await new Promise((res) => canvas.toBlob(res, 'image/jpeg', width ? 0.8 : 0.9));
      if (page.cleanup) page.cleanup();
      return { blob, ratio: `${base.width} / ${base.height}` };
    };

    const status = (sec, html) => {
      const el = sec.querySelector('[data-cover-status]');
      if (el) el.innerHTML = html;
    };

    const pick = async (sec, id, n, btn) => {
      if (sec.dataset.busy) return;
      sec.dataset.busy = '1';
      sec.querySelectorAll('.cover-pick').forEach((b) => b.setAttribute('aria-disabled', 'true'));
      status(sec, '<span class="free-spinner" aria-hidden="true"></span> Saving the cover&hellip;');
      let opened = null;
      try {
        opened = await open(id);
        const { blob } = await draw(opened.doc, n, 0, COVER_PX);
        if (!alive) return;
        if (!blob) throw new Error('the page could not be drawn');
        const body = new FormData();
        body.append('id', String(id));
        body.append('page', String(n));
        body.append('image', blob, `page-${n}.jpg`);
        const res = await fetch('/books/cover', { method: 'POST', body, credentials: 'same-origin' });
        let data = {};
        try { data = await res.json(); } catch (e) { /* not JSON */ }
        if (!alive) return;
        if (!res.ok || !data.ok) {
          status(sec, '');
          sec.querySelector('[data-cover-status]').textContent = data.error || "Couldn't save the cover.";
          return;
        }
        sec.querySelectorAll('.cover-pick').forEach((b) => b.setAttribute('aria-pressed', b === btn ? 'true' : 'false'));
        const img = sec.querySelector('[data-cover-current]');
        const ph = sec.querySelector('[data-cover-ph]');
        if (img) { img.src = `${data.cover}?v=${Date.now()}`; img.hidden = false; }
        if (ph) ph.hidden = true;
        status(sec, '');
        sec.querySelector('[data-cover-status]').textContent = `Page ${n} is the cover.`;
      } catch (err) {
        if (alive) {
          status(sec, '');
          sec.querySelector('[data-cover-status]').textContent = "Couldn't save the cover.";
          console.warn('book_cover: save failed', err);
        }
      } finally {
        if (opened) close(opened);
        delete sec.dataset.busy;
        sec.querySelectorAll('.cover-pick').forEach((b) => b.removeAttribute('aria-disabled'));
      }
    };

    const show = async (sec) => {
      const id = parseInt(sec.dataset.coverBook, 10);
      const row = sec.querySelector('[data-cover-pages]');
      if (!id || !row) return;
      let opened = null;
      try {
        opened = await open(id);
        if (!alive) return;
        const n = Math.min(pages, opened.doc.numPages || 0);
        for (let p = 1; p <= n; p++) {
          const { blob, ratio } = await draw(opened.doc, p, THUMB_PX * Math.min(window.devicePixelRatio || 1, 2), 0);
          if (!alive) return;
          if (!blob) continue;
          const url = URL.createObjectURL(blob);
          urls.push(url);
          const btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'cover-pick';
          btn.setAttribute('aria-pressed', 'false');
          btn.dataset.page = String(p);
          const img = document.createElement('img');
          img.alt = '';
          img.src = url;
          img.style.aspectRatio = ratio;
          const label = document.createElement('span');
          label.textContent = `Page ${p}`;
          btn.append(img, label);
          btn.addEventListener('click', () => pick(sec, id, p, btn));
          row.append(btn);
        }
        status(sec, n ? 'Pick a page for the cover.' : 'This PDF has no pages to show.');
      } catch (err) {
        if (!alive) return;
        status(sec, '');
        sec.querySelector('[data-cover-status]').textContent = "Couldn't open this PDF.";
        console.warn('book_cover: open failed', err);
      } finally {
        if (opened) close(opened);
      }
    };

    const pump = async () => {
      if (running) return;
      running = true;
      try {
        while (alive && queue.length) await show(queue.shift());
      } finally {
        running = false;
      }
    };
    const want = (sec) => {
      if (sec.dataset.coverQueued) return;
      sec.dataset.coverQueued = '1';
      queue.push(sec);
      pump();
    };

    const sections = Array.from(root.querySelectorAll('[data-cover-book]'));
    let io = null;
    if (typeof window.IntersectionObserver === 'function') {
      io = new window.IntersectionObserver((entries) => {
        entries.forEach((en) => {
          if (en.isIntersecting) { io.unobserve(en.target); want(en.target); }
        });
      }, { rootMargin: '400px 0px' });
      sections.forEach((s) => io.observe(s));
    } else {
      sections.forEach(want);
    }

    teardown = () => {
      alive = false;
      if (io) io.disconnect();
      queue.length = 0;
      tasks.forEach((t) => { try { t.destroy(); } catch (e) { /* gone */ } });
      tasks.clear();
      urls.splice(0).forEach((u) => URL.revokeObjectURL(u));
      teardown = null;
    };
  }

  document.addEventListener('turbo:load', boot);
  document.addEventListener('turbo:before-cache', () => { if (teardown) teardown(); });
})();
