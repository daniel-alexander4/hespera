// confirm.js — the app's own "are you sure?" overlay for destructive forms.
//
// A form opts in declaratively:
//   <form method="post" … data-confirm="Delete this playlist?"
//         data-confirm-detail="The songs themselves are untouched."
//         data-confirm-ok="Delete">
// Submitting it opens #confirm-modal (layout shell) instead of posting; the
// ring lands on Cancel, so the remote's Enter/OK on the default focus cancels
// and Back dismisses (Cancel is the overlay's data-couch-dismiss). Only the
// overlay's own OK re-submits the form, once, through requestSubmit — so Turbo
// handles it exactly like an ordinary submit.
//
// Replaces the browser's confirm(), whose dialog puts OK in focus: on a TV a
// single Enter confirmed the delete.
//
// Same pattern as playlist_picker.js / search.js: the modal is re-rendered
// closed with every Turbo body swap, the document-level listeners are bound
// once (window-guarded) and query the live DOM per event.
(() => {
  if (window.__hesperaConfirm) return;
  window.__hesperaConfirm = true;

  const $ = (id) => document.getElementById(id);
  const modal = () => $('confirm-modal');

  let pending = null; // { form, submitter } while the overlay is open
  let passing = null; // the form being re-submitted after OK: let it through

  const resubmit = (form, submitter) => {
    if (!form.isConnected) return;
    passing = form;
    try {
      if (typeof form.requestSubmit === 'function') {
        form.requestSubmit(submitter && submitter.form === form ? submitter : undefined);
      } else {
        form.submit();
      }
    } finally {
      passing = null; // a submit that never dispatched (validation) leaves no hole open
    }
  };

  const hide = () => {
    const m = modal();
    if (m) m.classList.add('hidden');
  };

  const open = (form, submitter) => {
    const m = modal();
    const question = form.getAttribute('data-confirm') || 'Are you sure?';
    if (!m) {
      // No shell overlay on this page: never skip the question.
      if (window.confirm(question)) resubmit(form, submitter);
      return;
    }
    pending = { form, submitter };
    const title = $('confirm-title');
    const detail = $('confirm-detail');
    const ok = $('confirm-ok');
    if (title) title.textContent = question;
    if (detail) {
      const text = form.getAttribute('data-confirm-detail') || '';
      detail.textContent = text;
      detail.hidden = !text;
    }
    if (ok) ok.textContent = form.getAttribute('data-confirm-ok') || 'OK';
    m.classList.remove('hidden');
    const cancel = $('confirm-cancel');
    if (cancel) cancel.focus(); // the ring starts on the safe choice
  };

  const cancel = () => {
    const p = pending;
    pending = null;
    hide();
    if (!p) return;
    // Hand the ring back to what opened the overlay, not <body>.
    const back = (p.submitter && p.submitter.isConnected && p.submitter) ||
      (p.form.isConnected && p.form.querySelector('button, [type="submit"]'));
    if (back) back.focus();
  };

  const confirmed = () => {
    const p = pending;
    if (!p) return; // a second OK (double click, key repeat) finds nothing to send
    pending = null;
    hide();
    resubmit(p.form, p.submitter);
  };

  document.addEventListener('submit', (e) => {
    const form = e.target;
    if (!form || !form.matches || !form.matches('form[data-confirm]')) return;
    if (passing === form) return; // the overlay's own OK
    e.preventDefault();
    e.stopImmediatePropagation(); // Turbo never sees the unconfirmed submit
    open(form, e.submitter || null);
  }, true);

  document.addEventListener('click', (e) => {
    const t = e.target;
    if (!t || !t.closest) return;
    // `pending` is the one record of an open question: confirmed() and
    // cancel() each spend it, so a second OK has nothing to send.
    if (t.closest('#confirm-ok')) { confirmed(); return; }
    if (t.closest('#confirm-cancel') || t === modal()) cancel();
  });

  // A visit away while the overlay is open drops the question.
  document.addEventListener('turbo:before-render', () => { pending = null; });
})();
