'use strict';
// Draws every picture the app ships, from Hespera's own icons and colours:
//   node roku/tools/images.cjs <path to playwright-core> [new]
// Run it after adding an icon to ICONS; the results are committed. "new" draws
// only the ones that have no file yet. $CHROME names another browser to draw with.
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require(path.resolve(process.argv[2]));

const root = path.join(__dirname, '..', '..');
const out = path.join(__dirname, '..', 'images');
const partial = fs.readFileSync(path.join(root, 'web/templates/partials_icons.html'), 'utf8');
const logo = fs.readFileSync(path.join(root, 'web/static/hespera-icon.svg'), 'utf8');

// Shown at about 20px, so drawn at twice that; BIG ones at about 36 to 60px.
const ICONS = ['play', 'shuffle', 'radio', 'user-check', 'image', 'pencil', 'list-plus', 'music', 'tv', 'film', 'book',
  'headphones', 'audio-lines', 'gift', 'settings', 'search', 'rotate-cw', 'maximize', 'mic-vocal', 'list-music',
  'sliders-vertical', 'chevron-down', 'x', 'pause', 'check', 'skip-forward', 'trash', 'calendar-clock', 'volume', 'volume-x'];
const BIG = ['play', 'pause', 'skip-back', 'skip-forward', 'rewind', 'fast-forward', 'disc', 'book', 'headphones', 'tv', 'film', 'music', 'image'];

// Two the full app writes as letters, which the app's font doesn't have.
const EXTRA = { 'arrow-left': 'm12 19-7-7 7-7M19 12H5', 'arrow-right': 'M5 12h14m-7-7 7 7-7 7' };

function icon(name) {
  if (EXTRA[name]) return `<svg width="100%" height="100%" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="${EXTRA[name]}"/></svg>`;
  const m = new RegExp(`define "icon-${name}"}}(<svg[\\s\\S]*?</svg>)`).exec(partial);
  if (!m) throw new Error('no icon ' + name);
  return m[1].replace('<svg', '<svg width="100%" height="100%"');
}

// A 9-patch: white, tinted by the app, with a one-pixel frame whose black dots
// mark the middle as the part that stretches.
function patch(size, body) {
  const mid = Math.floor(size / 2) + 1;
  return { w: size + 2, h: size + 2, html: `<svg width="${size + 2}" height="${size + 2}" style="display:block">
    <g transform="translate(1,1)">${body}</g>
    <g shape-rendering="crispEdges"><rect x="${mid}" y="0" width="1" height="1"/><rect x="0" y="${mid}" width="1" height="1"/></g></svg>` };
}
const filled = (r) => patch(2 * r + 3, `<rect width="${2 * r + 3}" height="${2 * r + 3}" rx="${r}" fill="#fff"/>`);
function outline(r, w) {
  const s = 2 * r + 3;
  return patch(s, `<rect x="${w / 2}" y="${w / 2}" width="${s - w}" height="${s - w}" rx="${r - w / 2}" fill="none" stroke="#fff" stroke-width="${w}"/>`);
}

function splash(w, h) {
  const k = h / 720;
  return { w, h, solid: true, html: `<div style="width:${w}px;height:${h}px;background:linear-gradient(#312e81,#0b1026);display:flex;align-items:center;justify-content:center;gap:${30 * k}px;color:#cdd6f4;font:700 ${96 * k}px 'Noto Sans'">
    <div style="width:${130 * k}px;height:${130 * k}px;border-radius:${25 * k}px;overflow:hidden">${logo.replace('<svg', '<svg width="100%" height="100%"')}</div>Hespera</div>` };
}

const jobs = {
  'bg.png': { w: 16, h: 720, solid: true, html: '<div style="width:16px;height:720px;background:linear-gradient(#312e81,#0b1026)"></div>' },
  'logo.png': { w: 94, h: 94, html: `<div style="width:94px;height:94px;border-radius:18px;overflow:hidden">${logo.replace('<svg', '<svg width="94" height="94"')}</div>` },
  'dot.png': { w: 36, h: 36, html: '<div style="width:36px;height:36px;border-radius:18px;background:#fff"></div>' },
  'round.9.png': filled(8),
  'thin.9.png': filled(3),
  'edgethin.9.png': outline(3, 1),
  'pill.9.png': filled(14),
  'pillbig.9.png': filled(20),
  'edge.9.png': outline(8, 1),
  'edgepill.9.png': outline(14, 1),
  'edge2.9.png': outline(7, 2),
  'ring.9.png': outline(15, 4),
  // Everything outside a rounded card, to cover a picture's square corners.
  'corners.9.png': patch(19, '<path d="M0 0H19V19H0Z M8 0A8 8 0 0 0 0 8V11A8 8 0 0 0 8 19H11A8 8 0 0 0 19 11V8A8 8 0 0 0 11 0Z" fill="#fff" fill-rule="evenodd"/>'),
  // An episode not watched yet, and the dark behind the video player's buttons.
  'corner.png': { w: 28, h: 28, html: '<svg width="28" height="28" style="display:block"><path d="M0 0H28V28Z" fill="#fff"/></svg>' },
  'fade.png': { w: 16, h: 280, html: '<div style="width:16px;height:280px;background:linear-gradient(transparent,rgba(0,0,0,.6) 35%,rgba(0,0,0,.88))"></div>' },
  'b_loader.png': { w: 96, h: 96, html: '<svg width="96" height="96" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2" stroke-linecap="round" style="display:block"><path d="M21 12a9 9 0 1 1-6.2-8.6"/></svg>' },
  'splash_fhd.png': splash(1920, 1080),
  'splash_hd.png': splash(1280, 720),
  'splash_sd.png': splash(720, 480),
};
for (const n of [...ICONS, ...Object.keys(EXTRA)]) jobs[`i_${n}.png`] = { w: 40, h: 40, html: `<div style="width:40px;height:40px;color:#fff">${icon(n)}</div>` };
for (const n of BIG) jobs[`b_${n}.png`] = { w: 72, h: 72, html: `<div style="width:72px;height:72px;color:#fff">${icon(n)}</div>` };

(async () => {
  const b = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : { channel: 'chrome' });
  const p = await b.newPage();
  for (const [name, j] of Object.entries(jobs)) {
    if (process.argv[3] === 'new' && fs.existsSync(path.join(out, name))) continue;
    // Chrome never finishes a picture of a very small window.
    await p.setViewportSize({ width: Math.max(j.w, 400), height: Math.max(j.h, 400) });
    await p.setContent(`<style>*{margin:0;padding:0}body{background:transparent}</style>${j.html}`);
    await p.screenshot({ path: path.join(out, name), omitBackground: !j.solid, clip: { x: 0, y: 0, width: j.w, height: j.h } });
  }
  await b.close();
})();
