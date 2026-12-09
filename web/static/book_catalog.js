// book_catalog.js — Books → Free books, Textbooks, Sheet music and Comics, and
// Audiobooks → Free audiobooks.
//
// Add happens in place: the card's button turns into "Adding…" and then into a
// "✓ Read" link to the book ("✓ Listen" where the form says
// data-free-done="Listen"), with no page reload (a reload would lose the
// scroll position and the remote's place in the grid). "Add all" walks the
// list's cards one at a time, so the user watches each one land and
// gutenberg.org gets one request at a time. Without JS the same forms post and
// redirect back.
//
// Loaded once from the layout shell. Listeners are delegated and bound once
// (window-guarded) so they cover cards the grid pager inserts and survive Turbo
// body swaps; the pending-catalog poll is per page and torn down on
// turbo:before-cache.

(function () {
  if (window.__hesperaBookCatalog) return;
  window.__hesperaBookCatalog = true;

  const icon = (name) => {
    const tpl = document.querySelector('[data-free-icon="' + name + '"]');
    return tpl ? tpl.innerHTML : '';
  };

  // Busy is shown with aria-disabled, never the disabled property: Chrome blurs
  // a focused control the moment it is disabled, which drops the remote's ring
  // to <body> mid-add (the next arrow press then restarts at the top of the
  // page). The in-flight guard is form.dataset.busy.
  function setBusy(btn, busy) {
    if (busy) btn.setAttribute('aria-disabled', 'true');
    else btn.removeAttribute('aria-disabled');
  }

  // Turn a card's Add form into the finished state. The ring moves to the new
  // link if it was on the button — removing the focused element would drop
  // focus to <body> too.
  function markDone(form, href, hadFocus) {
    const link = document.createElement('a');
    link.className = 'btn free-add is-done';
    link.href = href;
    link.innerHTML = icon('check');
    link.appendChild(document.createTextNode(' ' + (form.dataset.freeDone || 'Read')));
    const err = form.parentElement && form.parentElement.querySelector('.free-add-error');
    if (err) err.remove();
    form.replaceWith(link);
    if (hadFocus) link.focus();
    return link;
  }

  function showError(form, msg) {
    const btn = form.querySelector('button');
    setBusy(btn, false);
    btn.textContent = 'Retry';
    const err = form.parentElement && form.parentElement.querySelector('.free-add-error');
    if (err) {
      err.textContent = msg;   // textContent — never inject a server message as HTML
      err.hidden = false;
    }
  }

  // A refusal pressing again can't change (the server says final): the button
  // stays — so the remote's ring stays on it — but reads "Can't add" and the
  // form is spent, so it never posts again.
  function showFinal(form, msg) {
    const btn = form.querySelector('button');
    btn.textContent = 'Can’t add';
    btn.setAttribute('aria-disabled', 'true');
    form.dataset.final = '1';
    const err = form.parentElement && form.parentElement.querySelector('.free-add-error');
    if (err) {
      err.textContent = msg;   // textContent — never inject a server message as HTML
      err.hidden = false;
    }
  }

  // addOne posts one card's form; resolves true when the book is in the library.
  async function addOne(form) {
    if (form.dataset.busy || form.dataset.final) return false;
    form.dataset.busy = '1';
    const hadFocus = form.contains(document.activeElement);
    const btn = form.querySelector('button');
    setBusy(btn, true);
    btn.textContent = 'Adding…';
    try {
      const res = await fetch(form.action, {
        method: 'POST',
        headers: { Accept: 'application/json' },
        body: new URLSearchParams(new FormData(form)),
      });
      let data = null;
      try { data = await res.json(); } catch (_) {}
      if (res.ok && data && data.ok) {
        markDone(form, data.href, hadFocus || form.contains(document.activeElement));
        return true;
      }
      if (data && data.final) {
        showFinal(form, data.message || 'This can’t be added.');
        return false;
      }
      showError(form, (data && data.message) || 'Couldn’t add this book.');
    } catch (_) {
      showError(form, 'Couldn’t reach Hespera.');
    } finally {
      delete form.dataset.busy;
    }
    return false;
  }

  // Capture phase, so this runs before Turbo's bubble-phase submit handling and
  // its preventDefault keeps Turbo from navigating.
  document.addEventListener('submit', (e) => {
    const form = e.target.closest && e.target.closest('form[data-free-add]');
    if (!form) return;
    e.preventDefault();
    addOne(form);
  }, true);

  document.addEventListener('click', async (e) => {
    const btn = e.target.closest && e.target.closest('[data-free-add-all]');
    if (!btn || btn.dataset.busy) return;
    const forms = Array.from(document.querySelectorAll('form[data-free-add]'));
    if (!forms.length) return;
    btn.dataset.busy = '1';
    setBusy(btn, true);
    let ok = 0, failed = 0;
    for (let i = 0; i < forms.length; i++) {
      btn.textContent = 'Adding ' + (i + 1) + ' of ' + forms.length + '…';
      if (await addOne(forms[i])) ok++; else failed++;
    }
    btn.textContent = failed ? 'Added ' + ok + ' · ' + failed + ' failed' : 'Added ' + ok;
  });

  // A select whose change applies at once (language, target library). couch.js
  // emits a single change when the remote releases the select, so this fires
  // once per real choice.
  document.addEventListener('change', (e) => {
    const sel = e.target;
    if (!sel.matches || !sel.matches('select[data-free-autosubmit]') || !sel.form) return;
    if (sel.form.requestSubmit) sel.form.requestSubmit(); else sel.form.submit();
  });

  // A cover Gutenberg doesn't have: show the book icon instead of a broken image.
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (!img.matches || !img.matches('img[data-free-cover]')) return;
    img.hidden = true;
    const ph = img.nextElementSibling;
    if (ph) ph.hidden = false;
  }, true);

  // "Getting the catalog…": poll until it is ready, then open the page. The
  // attribute names the status URL (Sheet music's catalog has its own); a bare
  // attribute is Free books'.
  let pollTimer = null;
  function initPending() {
    clearTimeout(pollTimer);
    const pending = document.querySelector('[data-free-pending]');
    if (!pending) return;
    const statusURL = pending.getAttribute('data-free-pending') || '/books/free/status';
    const poll = async () => {
      try {
        const res = await fetch(statusURL, { headers: { Accept: 'application/json' } });
        const s = await res.json();
        if (!pending.isConnected) return; // the page went while the reply was in flight
        // A course add reports how far it has got; say so in place.
        const progress = document.querySelector('[data-free-progress]');
        if (progress && s.progress) progress.textContent = s.progress;
        if (s.ready || !s.pending) {
          if (window.Turbo) window.Turbo.visit(location.href, { action: 'replace' });
          else location.reload();
          return;
        }
      } catch (_) {}
      if (pending.isConnected) pollTimer = setTimeout(poll, 2000);
    };
    pollTimer = setTimeout(poll, 1500);
  }
  document.addEventListener('turbo:load', initPending);
  document.addEventListener('turbo:before-cache', () => clearTimeout(pollTimer));
  document.addEventListener('turbo:before-render', () => clearTimeout(pollTimer)); // before-cache is skipped after a non-GET submit

  // Downloads made in the user's own browser (IMSLP, CPDL, the comic
  // archives — sites that only let a person download). Following one of
  // those links (data-incoming="<kind>") tells Hespera to watch the Downloads
  // folder for that tab; the "Just added" tray (#incoming) then refreshes in
  // place while the watch lasts, and whenever the page comes back into view.
  function arm(kind) {
    if (!kind) return;
    const body = new URLSearchParams({ kind });
    let sent = false;
    try { sent = navigator.sendBeacon && navigator.sendBeacon('/books/incoming/arm', body); } catch (_) {}
    if (!sent) fetch('/books/incoming/arm', { method: 'POST', body, keepalive: true }).catch(() => {});
    const tray = document.getElementById('incoming');
    if (tray) { tray.dataset.armed = '1'; scheduleTray(); }
  }
  document.addEventListener('click', (e) => {
    const a = e.target.closest && e.target.closest('a[data-incoming]');
    if (a) arm(a.dataset.incoming);
  }, true);
  document.addEventListener('submit', (e) => {
    const f = e.target.closest && e.target.closest('form[data-incoming]');
    if (f) arm(f.dataset.incoming);
  }, true);

  let trayTimer = null;
  async function refreshTray() {
    clearTimeout(trayTimer);
    const tray = document.getElementById('incoming');
    if (!tray) return;
    try {
      const res = await fetch('/books/incoming?kind=' + encodeURIComponent(tray.dataset.incomingKind || ''));
      if (res.ok) {
        const tpl = document.createElement('template');
        tpl.innerHTML = (await res.text()).trim();   // Hespera's own escaped template
        const next = tpl.content.firstElementChild;
        // Never swap the tray out from under the remote's ring.
        const live = document.getElementById('incoming');
        if (next && next.id === 'incoming' && live && !live.contains(document.activeElement)) live.replaceWith(next);
      }
    } catch (_) {}
    scheduleTray();
  }
  function scheduleTray() {
    clearTimeout(trayTimer);
    const tray = document.getElementById('incoming');
    if (!tray || tray.dataset.armed !== '1' || document.hidden) return;
    trayTimer = setTimeout(refreshTray, 3000);
  }
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshTray(); });
  window.addEventListener('focus', () => refreshTray());
  document.addEventListener('turbo:load', scheduleTray);
  document.addEventListener('turbo:before-cache', () => clearTimeout(trayTimer));
  document.addEventListener('turbo:before-render', () => clearTimeout(trayTimer));
})();
