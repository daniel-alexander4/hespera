// status_info.js — a status pill's popup (internal/web/status_info.go).
//
// Any [data-pill-info] (a card's or row's pills, the show page header's pill
// button) opens #pill-modal (layout shell) with the fragment GET <its URL>
// renders. A pill inside a card's <a> is clicked before the link: capture
// phase, preventDefault + stopPropagation, so the card isn't followed. The
// modal is a couch overlay — Back clicks its Close (data-couch-dismiss) — and
// closing hands the ring back to what opened it.
//
// Same shape as confirm.js: window-guarded, document listeners bound once,
// the live DOM queried per event (the modal is re-rendered closed with every
// Turbo body swap).
(() => {
  if (window.__hesperaPillInfo) return;
  window.__hesperaPillInfo = true;

  const $ = (id) => document.getElementById(id);
  let opener = null;
  let seq = 0; // a newer open wins over a slower earlier fetch

  const close = () => {
    const m = $('pill-modal');
    if (m) m.classList.add('hidden');
    const o = opener;
    opener = null;
    if (o && o.isConnected) o.focus();
  };

  const open = async (el) => {
    const m = $('pill-modal');
    const body = $('pill-body');
    if (!m || !body) return;
    // The ring goes back to the focusable thing the pill sits in: the
    // header's button itself, or the card link around a card's pills.
    opener = el.closest('a[href], button') || el;
    const mine = ++seq;
    body.textContent = 'Loading…';
    m.classList.remove('hidden');
    const c = $('pill-close');
    if (c) c.focus();
    try {
      const r = await fetch(el.getAttribute('data-pill-info'), { headers: { Accept: 'text/html' } });
      if (mine !== seq) return;
      if (!r.ok) throw new Error(String(r.status));
      body.innerHTML = await r.text();
    } catch (err) {
      if (mine === seq) body.textContent = "Couldn't load the details.";
    }
  };

  document.addEventListener('click', (e) => {
    const t = e.target && e.target.closest ? e.target : null;
    if (!t) return;
    const pill = t.closest('[data-pill-info]');
    if (pill && !t.closest('#pill-modal')) {
      e.preventDefault();
      e.stopPropagation();
      open(pill);
      return;
    }
    if (t.closest('#pill-close') || t === $('pill-modal')) close();
  }, true);

  const hide = () => {
    const m = $('pill-modal');
    if (m) m.classList.add('hidden');
    opener = null;
  };
  document.addEventListener('turbo:before-cache', hide);
  document.addEventListener('turbo:before-render', hide);
})();
