// start_param.js — a one-shot "start here" address.
//
// ?begin=1 (Next, Up Next, Start over, the next comic) and ?end=1 (back into the
// previous comic) tell a player or reader where to open ONCE. Left in the address
// they did it again on every reload or browser Back, and the restart then saved
// itself over the real place. Each player/reader takes a dropper at boot and calls
// it after sending a save: from then on the server knows the place, so the address
// no longer needs to say. Not before: until the first save, a reload must still
// honour the explicit start.
//
// By turbo:before-render the address already belongs to the page being visited
// (which may carry its own begin=1), so only the address booted with is edited.
window.hesperaStartParam = () => {
  const href = location.href;
  const u = new URL(href);
  let pending = u.searchParams.has('begin') || u.searchParams.has('end');
  return () => {
    if (!pending || location.href !== href) return;
    pending = false;
    u.searchParams.delete('begin');
    u.searchParams.delete('end');
    history.replaceState(history.state, '', u); // Turbo keeps its restoration id in history.state
  };
};
