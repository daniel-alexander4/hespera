// webcam.js — a webcam page's live picture (webcam.html), reloaded every
// data-webcam-refresh seconds straight from the camera's host.
//
// One app-lifetime interval, window-guarded like clock.js: the picture is
// queried each tick rather than cached, so a Turbo visit away needs no
// teardown — the tick is a no-op on every other page. The reload adds a
// throwaway query parameter so neither the browser nor a CDN hands back the
// frame it already has. A failed load shows the "didn't send a picture" line
// and keeps the last frame; the next good load hides it again.
(() => {
  if (window.__hesperaWebcam) return;
  window.__hesperaWebcam = true;

  let lastLoad = 0;

  const stamp = (img) => {
    const at = img.closest('.webcam-live-wrap')?.querySelector('[data-webcam-at]');
    if (at) at.textContent = 'Last picture ' + new Date().toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }) + '.';
  };

  const missing = (img, on) => {
    const note = img.closest('.webcam-live-wrap')?.querySelector('[data-webcam-missing]');
    if (note) note.hidden = !on;
  };

  const reload = (img) => {
    const base = img.dataset.webcamLive;
    if (!base) return;
    const sep = base.includes('?') ? '&' : '?';
    img.src = base + sep + 'hespera=' + Date.now();
    lastLoad = Date.now();
  };

  const tick = () => {
    const img = document.querySelector('img[data-webcam-live]');
    if (!img) return;
    const every = (parseInt(img.dataset.webcamRefresh, 10) || 60) * 1000;
    if (Date.now() - lastLoad >= every) reload(img);
  };

  // load and error don't bubble: listen in the capture phase.
  document.addEventListener('load', (e) => {
    const img = e.target;
    if (img instanceof HTMLImageElement && img.dataset.webcamLive) {
      missing(img, false);
      stamp(img);
    }
  }, true);
  document.addEventListener('error', (e) => {
    const img = e.target;
    if (img instanceof HTMLImageElement && img.dataset.webcamLive) missing(img, true);
  }, true);

  // Arriving on a camera page starts its clock from the server-rendered load.
  document.addEventListener('turbo:load', () => { lastLoad = Date.now(); });
  lastLoad = Date.now();
  setInterval(tick, 5000);
})();
