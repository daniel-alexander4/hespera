// book_cover.js — two small things for adding books.
//
// 1. A spinner on every Books upload button (.sheet-upload-form). The form is a
//    plain multipart post (data-turbo="false"); while the files go up the
//    button shows a spinner and "Adding…", and a second press does nothing.
//    The button is aria-disabled, never disabled: Chrome drops a focused
//    disabled control's ring on the TV. A page brought back from the
//    back/forward cache gets its button back.
//
// 2. The cover page (#bookCovers, book_cover.html). A PDF's first pages are
//    drawn with the reader's pdf.js when its section scrolls into view, one
//    book at a time; a page picked is drawn again larger and POSTed to
//    /books/cover as a JPEG. Only the ranges pdf.js needs are fetched
//    (disableAutoFetch), so a 500 MB textbook costs its first pages, not the
//    whole file. A comic's pages and an EPUB's pictures are already on the
//    page (server-rendered buttons naming the file inside the book); a pick
//    POSTs the name. Any book takes an uploaded picture, and Remove the chosen
//    cover hands it back to the cover job. The server scales whatever it gets
//    and keeps it as the cover.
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
    // pdf.js 6 frees a document through its loading task; the document
    // itself has no destroy().
    const close = ({ task }) => {
      tasks.delete(task);
      try { task.destroy(); } catch (e) { /* already gone */ }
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

    const statusEl = (sec) => sec.querySelector('[data-cover-status]');
    const status = (sec, html) => { const el = statusEl(sec); if (el) el.innerHTML = html; };
    const say = (sec, text) => { const el = statusEl(sec); if (el) el.textContent = text; };
    const picks = (sec) => sec.querySelectorAll('.cover-pick');

    // One door for every save: a drawn PDF page, a page or picture inside the
    // book (entry), an uploaded picture, or a reset. `make` builds the form
    // (and may draw first); btn is the pick to mark, if any.
    const save = async (sec, make, btn, done) => {
      if (sec.dataset.busy) return;
      sec.dataset.busy = '1';
      const controls = sec.querySelectorAll('.cover-pick, [data-cover-upload], [data-cover-reset]');
      controls.forEach((b) => b.setAttribute('aria-disabled', 'true'));
      status(sec, '<span class="free-spinner" aria-hidden="true"></span> Saving the cover&hellip;');
      try {
        const body = await make();
        if (!alive) return;
        body.append('id', sec.dataset.coverBook);
        const res = await fetch('/books/cover', { method: 'POST', body, credentials: 'same-origin' });
        let data = {};
        try { data = await res.json(); } catch (e) { /* not JSON */ }
        if (!alive) return;
        if (!res.ok || !data.ok) {
          say(sec, data.error || "Couldn't save the cover.");
          return;
        }
        picks(sec).forEach((b) => b.setAttribute('aria-pressed', b === btn ? 'true' : 'false'));
        const img = sec.querySelector('[data-cover-current]');
        const ph = sec.querySelector('[data-cover-ph]');
        const reset = sec.querySelector('[data-cover-reset]');
        if (data.cover) {
          if (img) { img.src = `${data.cover}?v=${Date.now()}`; img.hidden = false; }
          if (ph) ph.hidden = true;
          if (reset) reset.hidden = false;
        } else {
          // Reset: the cover job makes the book's own again in the background.
          if (img) { img.removeAttribute('src'); img.hidden = true; }
          if (ph) ph.hidden = false;
          if (reset) reset.hidden = true;
        }
        say(sec, done);
      } catch (err) {
        if (alive) {
          say(sec, "Couldn't save the cover.");
          console.warn('book_cover: save failed', err);
        }
      } finally {
        delete sec.dataset.busy;
        controls.forEach((b) => b.removeAttribute('aria-disabled'));
      }
    };

    // A PDF page: drawn again larger and sent as a JPEG.
    const pick = (sec, id, n, btn) => save(sec, async () => {
      let opened = null;
      try {
        opened = await open(id);
        const { blob } = await draw(opened.doc, n, 0, COVER_PX);
        if (!blob) throw new Error('the page could not be drawn');
        const body = new FormData();
        body.append('page', String(n));
        body.append('image', blob, `page-${n}.jpg`);
        return body;
      } finally {
        if (opened) close(opened);
      }
    }, btn, `Page ${n} is the cover.`);

    const onClick = (e) => {
      const t = e.target instanceof Element ? e.target : null;
      const sec = t && t.closest('[data-cover-book]');
      if (!sec) return;
      const entryBtn = t.closest('.cover-pick[data-entry]');
      if (entryBtn) {
        const label = (entryBtn.querySelector('span') || entryBtn).textContent.trim();
        save(sec, async () => { const b = new FormData(); b.append('entry', entryBtn.dataset.entry); return b; },
          entryBtn, `${label} is the cover.`);
        return;
      }
      if (t.closest('[data-cover-upload]')) {
        if (sec.dataset.busy) return;
        const file = sec.querySelector('[data-cover-file]');
        if (file) file.click();
        return;
      }
      if (t.closest('[data-cover-reset]')) {
        save(sec, async () => { const b = new FormData(); b.append('reset', '1'); return b; }, null,
          'The chosen cover is gone. The book shows its own cover again once Hespera has made it.');
      }
    };
    const onChange = (e) => {
      const input = e.target;
      if (!(input instanceof HTMLInputElement) || !input.matches('[data-cover-file]')) return;
      const sec = input.closest('[data-cover-book]');
      const f = input.files && input.files[0];
      if (!sec || !f) return;
      save(sec, async () => { const b = new FormData(); b.append('image', f, f.name); return b; }, null,
        'Your picture is the cover.').finally(() => { input.value = ''; });
    };
    root.addEventListener('click', onClick);
    root.addEventListener('change', onChange);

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
        say(sec, "Couldn't open this PDF.");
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

    const sections = Array.from(root.querySelectorAll('[data-cover-book][data-cover-kind="pdf"]'));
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
      root.removeEventListener('click', onClick);
      root.removeEventListener('change', onChange);
      if (io) io.disconnect();
      queue.length = 0;
      tasks.forEach((t) => { try { t.destroy(); } catch (e) { /* gone */ } });
      tasks.clear();
      // Drop the images' src first: Turbo copies the page for its snapshot
      // after this runs, and a copied <img> would load a revoked URL.
      root.querySelectorAll('img[src^="blob:"]').forEach((i) => i.removeAttribute('src'));
      urls.splice(0).forEach((u) => URL.revokeObjectURL(u));
      teardown = null;
    };
  }

  document.addEventListener('turbo:load', boot);
  document.addEventListener('turbo:before-cache', () => { if (teardown) teardown(); });
})();
