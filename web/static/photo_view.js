// photo_view.js — the full-screen photo viewer's remote/keyboard navigation.
//
// ←/→ move to the previous/next photo under the grid's filter + order context
// (server-computed hrefs on #photoView). The listener sits on the focused
// container element, so it fires in the bubble phase BEFORE couch.js's
// document-level listener (the grid_pager.js seam) and stops propagation —
// otherwise couch would spend the arrows on spatial focus moves. Back
// (Escape) stays couch's: on the TV it climbs to the breadcrumb's parent (the
// grid, with its filter), elsewhere it goes Home. Arrow navigation still
// replaces the history entry instead of pushing one per photo, so the
// browser's own back button doesn't retrace every photo viewed.
//
// The viewer's buttons (Back, Slideshow from here, Delete) sit INSIDE the
// focused container, so couch's row-locked ↓ never found them — nothing lies
// below a box that covers the page — and a remote could not reach them
// (found live, v0.72.3). So the container hands ↓ to the first of them
// itself, ↑ from that row comes back to the picture, and ←/→ belong to the
// container only when it is the one focused: pressed on a button they bubble
// here too, and used to change the photo instead of moving along the row.
(() => {
  const boot = () => {
    const view = document.getElementById('photoView');
    if (!view) return;
    // Focus anchor for remote/keyboard users; a mouse-driven visit is never
    // focus-stolen (couch.js's using-mouse modality convention).
    if (!document.documentElement.classList.contains('using-mouse')) view.focus();
    const actions = view.querySelector('.photo-view-actions');
    view.addEventListener('keydown', (e) => {
      if (e.target !== view) {
        // ↑ from the button row (not from an engaged control) back to the picture.
        if (e.key === 'ArrowUp' && actions && actions.contains(e.target) && !e.target.hasAttribute('data-couch-engaged')) {
          e.preventDefault();
          e.stopPropagation();
          view.focus();
        }
        return;
      }
      if (e.key === 'ArrowDown') {
        const first = actions && actions.querySelector('a[href], button:not([disabled])');
        if (first) {
          e.preventDefault();
          e.stopPropagation();
          first.focus();
        }
        return;
      }
      const href = e.key === 'ArrowLeft' ? view.dataset.prev
        : e.key === 'ArrowRight' ? view.dataset.next : null;
      if (href === null) return;
      e.preventDefault();
      e.stopPropagation();
      if (!href) { // at the first/last photo: consume, don't wander focus
        if (e.key === 'ArrowLeft' && window.HesperaRowEnd) window.HesperaRowEnd('left', e.repeat); // the menu drawer
        return;
      }
      if (window.Turbo && typeof window.Turbo.visit === 'function') window.Turbo.visit(href, { action: 'replace' });
      else window.location.replace(href);
    });
  };
  document.addEventListener('turbo:load', boot);
})();
