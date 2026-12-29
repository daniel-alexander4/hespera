// Shared jsdom harness for Hespera's browser JS, and for hesplay's phone
// remote (cmd/hesplay/web/app.js) via the `dir` option on loadController.
//
// The Go binary embeds web/ and never runs Node — this harness is dev-only. It
// loads a real controller file into a jsdom window and exercises it through its
// DOM effects (dispatch turbo:load, click buttons, change selects, fire
// timeupdate), so the tests run the actual shipped code, not a copy.
//
// jsdom implements the DOM but not the media engine, so we stub what the player
// touches and jsdom lacks: HTMLMediaElement.play/pause/load/canPlayType, a mock
// hls.js, fetch, and navigator.sendBeacon. What jsdom genuinely can't model
// (VTT cue parsing, real MSE/DTS ordering, actual video decode, iframe reload)
// stays the province of the Playwright smoke — see the media-player notes.

const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { after } = require('node:test');
const { JSDOM } = require('jsdom');

// Every window loadController opens stays open until the file's last test is
// done, then closes here. jsdom backs a window's setInterval with a real Node
// timer, so a controller that polls (hesplay's app) or arms a page-lifetime
// watchdog (media_player's stall check) keeps the process alive after every
// test has passed: those two files used to print all ok and never exit, which
// hung `node --test test/js/`. window.close() stops the window's timers. A
// root-level `after` (not afterEach) because a test may hold one window across
// several awaits, and closing mid-file would kill a window another test still
// reads. This is a harness leak, not a page one: media_player clears its timers
// on turbo:before-cache, and hesplay's poll is meant to live as long as its page.
const openWindows = [];
after(() => {
  for (const w of openWindows.splice(0)) {
    try { w.close(); } catch (e) { /* already closed */ }
  }
});

const STATIC_DIR = path.join(__dirname, '..', '..', 'web', 'static');
// hesplay's PWA is a second, separate front end in the same repo. It had no
// automated coverage at all until a sign-in state machine landed in it; the
// harness takes a directory rather than growing a copy.
const HESPLAY_DIR = path.join(__dirname, '..', '..', 'cmd', 'hesplay', 'web');

// A mock hls.js: records what the controller drives it with (startPosition,
// loadSource, the registered event handlers) so a test can assert the pipeline
// wiring and fire a fatal error to check recovery.
function makeMockHls() {
  const instances = [];
  class MockHls {
    constructor(cfg) {
      this.cfg = cfg || {};
      this.config = this.cfg; // hls.js reads its live config here
      this.handlers = {};
      this.loadedUrl = null;
      this.attached = null;
      this.destroyed = false;
      this.startLoadCount = 0;
      this.recoverMediaCount = 0;
      this.swapAudioCount = 0;
      instances.push(this);
    }
    loadSource(u) { this.loadedUrl = u; }
    attachMedia(v) { this.attached = v; }
    on(evt, cb) { this.handlers[evt] = cb; }
    destroy() { this.destroyed = true; }
    startLoad() { this.startLoadCount++; }
    // The real one re-attaches the element, which reads 0 again.
    recoverMediaError() { this.recoverMediaCount++; if (this.attached) this.attached.currentTime = 0; }
    swapAudioCodec() { this.swapAudioCount++; }
    // test helper: fire a registered event
    emit(evt, data) { if (this.handlers[evt]) this.handlers[evt](evt, data); }
  }
  MockHls.isSupported = () => true;
  MockHls.Events = { MANIFEST_PARSED: 'hlsManifestParsed', ERROR: 'hlsError', FRAG_BUFFERED: 'hlsFragBuffered' };
  MockHls.ErrorTypes = { NETWORK_ERROR: 'networkError', MEDIA_ERROR: 'mediaError', OTHER_ERROR: 'otherError' };
  MockHls.instances = instances;
  return MockHls;
}

// A fetch stub driven by a { 'substring': responseObject | fn(url,opts) } router.
// The first key that is a substring of the URL wins; the value is returned as the
// parsed JSON body. Records every call for assertions.
function makeFetch(routes) {
  const calls = [];
  const fn = async (url, opts) => {
    calls.push({ url: String(url), opts: opts || {} });
    for (const key of Object.keys(routes || {})) {
      if (String(url).indexOf(key) >= 0) {
        const v = routes[key];
        const body = typeof v === 'function' ? v(String(url), opts) : v;
        return { ok: true, json: async () => body, text: async () => JSON.stringify(body) };
      }
    }
    return { ok: true, json: async () => ({ ok: false }), text: async () => '{}' };
  };
  fn.calls = calls;
  return fn;
}

// Load a controller file into a fresh jsdom window built around `html`, with the
// browser-API stubs injected, then return handles for assertions. `stubs` lets a
// test add/override globals (e.g. window.YT) before the script runs.
function loadController(file, { html, url = 'http://localhost/', stubs = {}, storage = {}, dir = STATIC_DIR } = {}) {
  const dom = new JSDOM(html, { url, runScripts: 'outside-only', pretendToBeVisual: true });
  const { window } = dom;
  openWindows.push(window);

  // Seed localStorage before the script runs — the players read persisted prefs
  // (volume, boost, skip-auto) at init.
  for (const k of Object.keys(storage)) window.localStorage.setItem(k, storage[k]);

  // jsdom leaves these unimplemented on HTMLMediaElement — stub so the player's
  // play/load/canPlayType calls don't throw. Track load/pause for assertions.
  const mediaProto = window.HTMLMediaElement.prototype;
  // jsdom exposes `paused` as a getter-only accessor wired to its own (unstubbed)
  // engine state, so the play/pause stubs' `this.paused = …` would silently no-op.
  // Redefine it as a writable data property (default paused) so the stubs' state
  // actually takes — element.paused now reflects the stubbed play/pause.
  Object.defineProperty(mediaProto, 'paused', { configurable: true, writable: true, value: true });
  Object.defineProperty(mediaProto, 'play', { configurable: true, value: function () { this.paused = false; this.dispatchEvent(new window.Event('play')); return Promise.resolve(); } });
  Object.defineProperty(mediaProto, 'pause', { configurable: true, value: function () { this.paused = true; this.dispatchEvent(new window.Event('pause')); } });
  Object.defineProperty(mediaProto, 'load', { configurable: true, value: function () {} });
  Object.defineProperty(mediaProto, 'canPlayType', { configurable: true, value: function () { return ''; } });

  // Media Session: jsdom has no navigator.mediaSession, so provide a recording
  // stub — registered action handlers land in window.__mediaSessionHandlers so a
  // test can invoke them like Chrome would on a hardware media key. MediaMetadata
  // is stubbed alongside (player.js constructs it whenever mediaSession exists).
  const msHandlers = {};
  window.navigator.mediaSession = stubs.mediaSession || {
    playbackState: 'none',
    metadata: null,
    setActionHandler: (action, handler) => { msHandlers[action] = handler; },
  };
  window.__mediaSessionHandlers = msHandlers;
  if (!window.MediaMetadata) {
    window.MediaMetadata = class { constructor(m) { Object.assign(this, m || {}); } };
  }

  // fetch + sendBeacon (network); default no-op fetch if a test doesn't set one.
  window.fetch = stubs.fetch || makeFetch({});
  const beacons = [];
  window.navigator.sendBeacon = (u, data) => { beacons.push({ url: String(u), data }); return true; };
  window.__beacons = beacons;

  // Apply any extra per-test stubs (Hls, YT, ...).
  for (const k of Object.keys(stubs)) { if (k !== 'fetch') window[k] = stubs[k]; }

  // Run the real controller source in the window's context.
  // The shell loads start_param.js ahead of the players and readers.
  if (dir === STATIC_DIR) vm.runInContext(fs.readFileSync(path.join(dir, 'start_param.js'), 'utf8'), dom.getInternalVMContext());
  const src = fs.readFileSync(path.join(dir, file), 'utf8');
  vm.runInContext(src, dom.getInternalVMContext());

  return { dom, window, document: window.document, fetch: window.fetch, beacons };
}

// Flush pending microtasks/timers so an awaited fetch chain inside the controller
// settles before assertions. A couple of macrotask turns covers fetch().then().
const tick = () => new Promise((r) => setTimeout(r, 0));
async function flush(n = 3) { for (let i = 0; i < n; i++) await tick(); }

module.exports = { loadController, makeMockHls, makeFetch, flush, STATIC_DIR, HESPLAY_DIR };
