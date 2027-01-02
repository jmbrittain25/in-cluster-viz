import { Slider, TaskTimeline } from './slider.js';
import { showScores } from './scores.js';
import { showTrust, sign, verdict } from './trust.js';
import { Items } from './item.js';
import { FEED } from './kit.js';
import { Activity } from './activity.js';
import { Entity } from './entity.js';

const $ = id => document.getElementById(id);
const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids); return e; };
const num = n => n >= 1e9 ? (n / 1e9).toFixed(2) + ' billion' : n >= 1e6 ? (n / 1e6).toFixed(1) + ' million' : n.toLocaleString('en-US');
const MIN = 60, HOUR = 3600, DAY = 86400;
const BACK = [0, 30, MIN, 2 * MIN, 5 * MIN, 10 * MIN, 15 * MIN, 30 * MIN, HOUR, 2 * HOUR, 3 * HOUR, 6 * HOUR, 12 * HOUR, DAY, 2 * DAY, 3 * DAY];
const AHEAD = [0, 5 * MIN, 10 * MIN, 15 * MIN, 30 * MIN, HOUR, 2 * HOUR, 3 * HOUR, 6 * HOUR, 12 * HOUR, DAY];
const span = s => s === 0 ? 'none' : s < MIN ? s + ' s' : s < HOUR ? s / MIN + ' min' : s < DAY ? s / HOUR + ' h' : s === DAY ? '24 h' : s / DAY + ' days';
const SCALES = {
  count: ['1', '100', '10,000+'], age: ['oldest', '', 'newest'], sigma: ['10 m', '300 m', '10 km+'], value: ['0', '20', '40+'],
};

const S = {
  ds: '', set: null, sets: [], t: 0, back: 600, ahead: 1800, mode: 'type', conf: '0.95', sel: '', selTitle: '', sensor: '',
  layers: new Set(['measurements', 'tracks', 'trails', 'projections', 'satellites', 'tasks', 'warnings', 'fused']),
  kinds: new Set(['ground', 'maritime', 'air']), live: false, playing: false, speed: 60,
  by: 'arrival', known: true, // for runs: which time counts, and whether what was still on its way is left out
  asof: '', // 'now': an entity as known now, not as believed at the selected time
};
let beneath = ''; // what was selected before the window of a file came in front
const FEEDS = ['mti', 'signals', 'imagery', 'pixels', 'classification', 'self_reports'];
const growing = (set = S.set) => !!set?.run && (set.status === 'running' || set.status === 'paused');

/* ---- address bar: a link reopens the same view ---- */

const start = new URLSearchParams(location.hash.slice(1));
for (const k of ['ds', 'mode', 'conf', 'sel', 'sensor', 'by', 'asof']) if (start.get(k)) S[k] = start.get(k);
for (const k of ['back', 'ahead', 'speed']) if (start.get(k)) S[k] = +start.get(k) || 0;
for (const k of ['layers', 'kinds']) if (start.has(k)) S[k] = new Set(start.get(k).split(',').filter(Boolean));
if (start.get('known') === '0') S.known = false;
const saveState = () => {
  const c = map.getCenter();
  const h = new URLSearchParams({ ds: S.ds, t: S.live ? 'live' : S.t, back: S.back, ahead: S.ahead, mode: S.mode, conf: S.conf,
    layers: [...S.layers].join(), kinds: [...S.kinds].join(), at: [map.getZoom(), c.lat.toFixed(4), c.lng.toFixed(4)].join() });
  if (S.sel) h.set('sel', S.sel);
  if (S.sensor) h.set('sensor', S.sensor);
  if (S.by !== 'arrival') h.set('by', S.by);
  if (!S.known) h.set('known', 0);
  if (S.asof && focusOf()) h.set('asof', S.asof);
  history.replaceState(null, '', '#' + h.toString().replaceAll('%2C', ',').replaceAll('%3A', ':'));
};

/* ---- map: every layer is a finished picture from the server ---- */

const at = (start.get('at') || '3,25,10').split(',').map(Number);
const map = L.map('map', { zoomControl: false, fadeAnimation: false, worldCopyJump: true, minZoom: 2, maxZoom: 18, // or 14, once the dataset is known
  maxBounds: [[-86, -1e6], [86, 1e6]], maxBoundsViscosity: 1, center: [at[1] || 0, at[2] || 0], zoom: at[0] || 3 });
L.control.zoom({ position: 'bottomright' }).addTo(map);
L.control.scale({ position: 'bottomleft', imperial: false }).addTo(map);
map.attributionControl.setPrefix('').addAttribution('Map: Natural Earth');
for (const [name, z] of [['meas', 420], ['over', 440], ['frame', 460]]) {
  const p = map.createPane(name); p.style.zIndex = z; p.style.pointerEvents = 'none';
}
const sharp = () => devicePixelRatio >= 1.5 ? 2 : 1; // pixels the server draws for each of ours
const tileOpts = { tileSize: 512, zoomOffset: -1, minZoom: 2, maxZoom: 18 };
L.tileLayer('tiles/base/{z}/{x}/{y}.png?sharp=' + sharp(), { ...tileOpts, maxNativeZoom: 14, keepBuffer: 4 })
  .on('tileerror', e => setTimeout(() => { if (e.tile.isConnected) e.tile.src = e.tile.src; }, 3000)).addTo(map);

const query = (extra = {}) => {
  const q = new URLSearchParams({ t: S.t, back: S.back, ahead: S.ahead, conf: S.conf, layers: [...S.layers].join(), ...extra });
  if (S.mode !== 'type') q.set('mode', S.mode);
  if (S.kinds.size < 3) q.set('kinds', [...S.kinds].join() || 'none');
  if (S.sel) q.set('sel', S.sel);
  if (S.sensor) q.set('sensor', S.sensor);
  const ent = focusOf();
  if (ent) { q.set('focus', ent); if (S.asof) q.set('asof', S.asof); }
  if (S.set?.run) { if (S.by === 'arrival') q.set('by', S.by); if (!S.known) q.set('known', 0); }
  // Pictures that the browser kept are out of date once a recording is loaded again.
  if (S.set && S.set.status !== 'live' && !growing()) q.set('v', Date.parse(S.set.updated));
  return q;
};
// area is the part of the map in view, in pixels, with a margin. It stays inside
// the map from north to south: Leaflet would squash a picture that reaches past.
// focusOf is the entity whose files stand out on the map: the one selected, or
// the one beneath the window of one of its files.
const focusOf = () => S.sel.startsWith('entity:') ? S.sel.slice(7) : S.sel.startsWith('item:') && beneath.startsWith('entity:') ? beneath.slice(7) : '';
const area = pad => {
  const b = map.getPixelBounds(), z = map.getZoom(), world = 256 * 2 ** z;
  const x = Math.floor(b.min.x) - pad, y = Math.min(world - 1, Math.max(0, Math.floor(b.min.y) - pad));
  const end = Math.max(y + 1, Math.min(world, Math.ceil(b.max.y) + pad));
  const w = Math.min(8192, Math.ceil(b.max.x - b.min.x) + 2 * pad); // the server's limits
  return { z, x, y, w, h: Math.min(8192, Math.floor(4096 * 4096 / w), end - y) };
};

// plain tells whether measurements show that come as tiles, unlike those of runs.
const plain = () => S.layers.has('measurements') && !S.set?.run;

async function api(path, opts) {
  const r = await fetch(path, opts);
  if (!r.ok) throw Object.assign(new Error((await r.json().catch(() => ({}))).error || 'The server did not answer (' + r.status + ')'), { status: r.status });
  return r;
}

// entity shows one entity of the fusion: its panel, and its parts on the map.
const entity = new Entity({
  api, query, map, ds: () => S.ds, now: () => S.t,
  goAt(t) { goLive(false); if (S.playing) togglePlay(false); setTime(slider.clamp(t)); },
  select(kind, id) {
    if (kind === 'track') { S.layers.add('tracks'); showLayers(); }
    select(kind, id, kind === 'entity' ? 7 : 9);
  },
  open: id => items.open(id),
  // asOf tells, or sets, whether the entity shows as known now.
  asOf(now, apply) {
    if (now === undefined) return S.asof === 'now';
    S.asof = now ? 'now' : '';
    if (apply) S.playing || settle();
  },
});

// The server's clock says what is live. This computer's own may be minutes off.
let skew = 0;
const now = () => Date.now() + skew;
function setClock(answer, asked) { // asked is when the question left
  const theirs = Date.parse(answer.headers.get('Date')) + 500; // whole seconds only
  const off = theirs - (asked + Date.now()) / 2;
  if (Math.abs(off - skew) > 1000) skew = off;
}

// trouble tells what went wrong and, once time stands still, tries again: soon at
// first, then less often.
let failing = 0, again;
function trouble(err) {
  if (err.name === 'AbortError') return;
  console.error(err);
  toast(err.message === 'Failed to fetch' ? 'Cannot reach the server. Retrying.' : err.message);
  if (again || S.live) return; // live views ask again anyway
  again = setTimeout(() => { again = 0; busy() || settle(); }, Math.min(30e3, 1000 * 2 ** ++failing));
}
let toastTimer;
function toast(text) {
  $('toast').textContent = text; $('toast').hidden = false;
  clearTimeout(toastTimer); toastTimer = setTimeout(() => $('toast').hidden = true, 5000);
}

// picture fetches one overlay image and places it; resolves once it is ready to
// show, so that swapping never flashes.
async function picture(pane, a, q, signal) {
  const r = await api(`api/overlay/${S.ds}?${new URLSearchParams({ ...Object.fromEntries(q), ...a })}`, { signal });
  const url = URL.createObjectURL(await r.blob());
  const img = new Image(); img.src = url;
  // Once decoded, the picture no longer needs its address.
  try { await img.decode(); } catch { throw new DOMException('', 'AbortError'); } finally { URL.revokeObjectURL(url); }
  return L.imageOverlay(img, L.latLngBounds(map.unproject([a.x, a.y + a.h], a.z), map.unproject([a.x + a.w, a.y], a.z)), { pane });
}

let tiles, pendingTiles, over, frame, overAbort, tilesAbort;

// allTiles asks for every tile in view at once. A browser asks for no more than
// six at a time, and each round costs the server a query. It gives a promise for
// each tile: its picture, or nothing if that did not arrive.
function allTiles(q) {
  tilesAbort?.abort();
  const { signal } = tilesAbort = new AbortController();
  const b = map.getPixelBounds(), z = map.getZoom() - 1, n = 2 ** z, size = 512, wrap = x => ((x % n) + n) % n;
  const x0 = Math.floor(b.min.x / size), x1 = Math.min(x0 + n - 1, Math.ceil(b.max.x / size) - 1);
  const y0 = Math.max(0, Math.floor(b.min.y / size)), y1 = Math.min(n - 1, Math.ceil(b.max.y / size) - 1);
  const early = new Map(), arrived = new Map(), name = (x, y) => `${z}/${x}/${y}`;
  for (let x = x0; x <= x1; x++) for (let y = y0; y <= y1; y++) early.set(name(wrap(x), y), new Promise(r => arrived.set(name(wrap(x), y), r)));
  (async () => {
    const r = await fetch(`api/tiles/${S.ds}?${q}&z=${z}&x0=${wrap(x0)}&x1=${wrap(x1)}&y0=${y0}&y1=${y1}`, { signal });
    if (!r.ok) return;
    const from = r.body.getReader();
    let have = new Uint8Array(0);
    for (;;) {
      const { done, value } = await from.read();
      if (done) return;
      const all = new Uint8Array(have.length + value.length);
      all.set(have); all.set(value, have.length); have = all;
      while (have.length >= 12) {
        const head = new DataView(have.buffer, have.byteOffset), end = 12 + head.getUint32(8);
        if (have.length < end) break;
        arrived.get(name(head.getUint32(0), head.getUint32(4)))?.(new Blob([have.subarray(12, end)], { type: 'image/png' }));
        have = have.subarray(end);
      }
    }
  })().catch(() => {}).finally(() => { if (!signal.aborted) for (const r of arrived.values()) r(); });
  return early;
}
const MeasTiles = L.TileLayer.extend({
  createTile(at, done) {
    const early = this.options.early.get(`${at.z - 1}/${at.x}/${at.y}`);
    if (!early) return L.TileLayer.prototype.createTile.call(this, at, done);
    const img = el('img', { alt: '' });
    early.then(picture => {
      const url = picture ? URL.createObjectURL(picture) : this.getTileUrl(at);
      const end = err => { if (picture) URL.revokeObjectURL(url); done(err, img); };
      img.onload = () => end(null); img.onerror = () => end(new Error('Failed to fetch'));
      img.src = url;
    });
    return img;
  },
});

// Measurements at full detail: a new layer loads unseen, then takes over.
function refreshTiles() {
  pendingTiles?.remove(); pendingTiles = null;
  if (!plain() || !S.kinds.size) { tiles?.remove(); tiles = null; return Promise.resolve(); }
  const q = new URLSearchParams({ t: S.t, back: S.back, mode: S.mode });
  if (S.kinds.size < 3) q.set('kinds', [...S.kinds].join());
  if (S.sensor) q.set('sensor', S.sensor);
  const url = `tiles/meas/${S.ds}/{z}/{x}/{y}.png?${q}`;
  if (tiles && tiles._url === url && !tiles.holes) return Promise.resolve();
  const next = pendingTiles = new MeasTiles(url, { early: allTiles(q), ...tileOpts, pane: 'meas', opacity: 0, updateWhenZooming: false });
  next.on('tileerror', () => { next.holes = true; trouble(new Error('Failed to fetch')); });
  return new Promise(done => {
    next.on('load', () => {
      if (next !== pendingTiles) return done();
      next.setOpacity(1); tiles?.remove(); tiles = next; pendingTiles = null; done();
    });
    next.on('remove', done);
    next.addTo(map);
  });
}

async function refreshOverlay() {
  overAbort?.abort();
  const ctl = overAbort = new AbortController();
  try {
    const next = await picture('over', area(160), query({ sharp: sharp() }), ctl.signal);
    if (ctl.signal.aborted) return;
    next.addTo(map); over?.remove(); over = next; failing = 0;
  } catch (e) { trouble(e); }
}

// newest stands in place of the number of a feed that shows nothing, and leads
// to its newest file: images come hours apart, and are easily missed.
function newest(t) {
  const at = new Date(t).toISOString().slice(11, 16), arrival = S.by === 'arrival';
  return el('button', { className: 'last', textContent: at, title: arrival ? `Nothing arrived within the look back. Go to the last one, at ${at}` : `Nothing was measured within the look back. Look back to the last one, at ${at}`,
    onclick: e => {
      e.preventDefault(); // or it would switch the layer
      if (arrival) { goLive(false); if (S.playing) togglePlay(false); return setTime(slider.clamp(t + 1000)); }
      const i = BACK.findIndex(s => s * 1000 >= S.t - t);
      $('back').value = i < 0 ? BACK.length - 1 : i; $('back').dispatchEvent(new Event('input'));
    } });
}

let sumAbort;
async function refreshSummary() {
  sumAbort?.abort();
  const ctl = sumAbort = new AbortController();
  try {
    const asked = Date.now(), r = await api(`api/summary/${S.ds}?${new URLSearchParams({ ...Object.fromEntries(query()), ...area(0) })}`, { signal: ctl.signal });
    if (Date.now() - asked < 1000) setClock(r, asked); // clocks drift, and are put right
    const s = await r.json(), c = $('counts'); c.replaceChildren();
    const one = (n, word) => n === 1 ? word : word + 's';
    const add = (n, text, less) => { const e = el('span', { className: less ? 'less' : '' }, el('b', { textContent: num(n) }), ' ', ...[text].flat()); c.append(e); };
    add(s.measurements, [el('i', { textContent: one(s.measurements, 'measurement') + ' ' }), 'in view']); add(s.tracks, one(s.tracks, 'track')); add(s.satellites, one(s.satellites, 'satellite'), true);
    add(s.tasks, one(s.tasks, 'active task'), true); if (S.ahead) add(s.upcoming, one(s.upcoming, 'upcoming task'), true);
    for (const o of document.querySelectorAll('[data-count]')) {
      const last = s.last?.[o.dataset.count];
      o.replaceChildren(!s.feeds ? '' : last ? newest(last) : num(s.feeds[o.dataset.count] || 0));
    }
    showQuality(s.quality);
    const many = !S.set.run && s.measurements > s.maxEllipses, note = $('ellipse-note');
    note.hidden = !(S.layers.has('ellipses') && S.layers.has('measurements') && many);
    note.textContent = `Measurement ellipses show when ${num(s.maxEllipses)} or fewer are in view. Zoom in or look back less.`;
  } catch (e) { if (e.name !== 'AbortError') console.error(e); }
}

// showQuality offers the Trust window and the warnings once there is something
// to say about the data.
function showQuality(q) {
  $('trust-open').hidden = !(S.set.run && q && (q.checked || q.lies && S.set.truth > 0));
  $('warnings-section').hidden = !(S.set.run && q?.checked);
  $('trust-count').textContent = q?.open ? num(q.open) : ''; $('trust-count').hidden = !q?.open;
  $('trust-open').ariaLabel = q?.open ? `Trust: ${q.open} open ${q.open === 1 ? 'finding' : 'findings'}` : 'Trust';
}

// settle brings everything to full detail, then drops the rough picture.
let settling = 0, settled = 0, counted = 0;
async function settle() {
  if (!S.set || S.set.status === 'gone') return;
  const id = ++settling;
  saveState(); refreshDetails(); refreshTasks();
  await Promise.all([refreshTiles(), refreshOverlay()]);
  if (id === settling) refreshSummary().then(() => counted = id); activity.refresh(); // the picture comes first, then the numbers
  settled = id;
  if (id === settling && !busy()) { frame?.remove(); frame = null; setRough(false); }
}
const setRough = on => { for (const p of ['meas', 'over']) map.getPane(p).style.visibility = on ? 'hidden' : ''; };
const busy = () => S.playing || moving;

/* ---- while time is moving: one rough picture for the whole screen ---- */

let moving = false, idle, frames = 0;
let roughAt = 0, asked = 0, shownAsk = 0, waiting = 0, behind = false, roughAbort = new AbortController();
async function rough() {
  const n = ++asked, q = query(), zoom = map.getZoom();
  if (plain() && S.kinds.size) q.set('layers', q.get('layers') + ',meas');
  // Leaps through time leave out where tracks came from, which takes longest.
  if (Math.abs(S.t - roughAt) > 600e3) q.set('layers', q.get('layers').split(',').filter(l => l !== 'trails').join());
  roughAt = S.t; waiting++;
  try {
    const next = await picture('frame', area(0), q, roughAbort.signal);
    // Two are on the way at once and may arrive in either order.
    if (!busy() || S.playing || n < shownAsk || zoom !== map.getZoom()) return;
    shownAsk = n;
    next.addTo(map); frame?.remove(); frame = next; setRough(true); frames++;
  } catch (e) { trouble(e); behind = false; } finally {
    waiting--;
    if (behind && moving) { behind = false; rough(); }
  }
}
// scrub asks for a picture of the newest time, never more than two at once.
function scrub() {
  moving = true; settling++;
  clearTimeout(idle);
  idle = setTimeout(rest, 250);
  if (waiting >= 2) behind = true; else rough();
}

// rest ends the dragging. Rough pictures still on the way would only slow down
// the full detail.
function rest() {
  clearTimeout(idle);
  moving = behind = false;
  roughAbort.abort(); roughAbort = new AbortController();
  settle();
}

// play asks for pictures ahead of need, and shows them in order at an even pace.
async function play() {
  let interval = 150, due = performance.now(), shown = S.t, ask = S.t;
  const queue = [];
  const push = () => {
    ask = Math.min(slider.hi, ask + S.speed * interval);
    const t = Math.round(ask), began = performance.now(), q = query({ t });
    if (plain() && S.kinds.size) q.set('layers', q.get('layers') + ',meas');
    if (S.speed >= 60) q.set('fast', 1);
    queue.push({ t, zoom: map.getZoom(), p: picture('frame', area(0), q).then(l => (cost = cost * .7 + (performance.now() - began) * .3, l)).catch(e => e) });
  };
  let cost = 200, lost = 0;
  const token = play.token = {};
  while (S.playing && play.token === token) {
    while (queue.length < 3 && ask < slider.hi) push();
    if (!queue.length) { togglePlay(false); break; }
    const f = queue.shift(), layer = await f.p;
    if (!S.playing || play.token !== token) break;
    if (layer instanceof Error) { // wait a little for the server, then go on from here
      lost ||= performance.now();
      if (performance.now() - lost > 15e3) { trouble(layer); togglePlay(false); break; }
      queue.length = 0; ask = S.t;
      await new Promise(r => setTimeout(r, 700));
      continue;
    }
    lost = 0;
    await new Promise(r => setTimeout(r, Math.max(0, due - performance.now())));
    if (!S.playing || play.token !== token) break;
    interval = Math.max(100, Math.min(1000, cost / 2.5));
    due = Math.max(performance.now(), due + interval);
    if (f.zoom === map.getZoom()) { layer.addTo(map); frame?.remove(); frame = layer; setRough(true); frames++; }
    setTime(f.t, true);
  }
}
function togglePlay(on = !S.playing) {
  if (on === S.playing) return;
  if (on) { goLive(false); if (S.t >= slider.end) setTime(slider.lo, true); }
  S.playing = on;
  $('play').classList.toggle('playing', on); $('play').ariaLabel = on ? 'Pause' : 'Play';
  on ? play() : settle();
}

/* ---- time ---- */

function setTime(t, quiet) {
  S.t = Math.round(t); cancelAnimationFrame(gliding); showTime(S.t); tasksView.draw(); entity.moveTo(S.t);
  if (!quiet) scrub();
}
function showTime(t) {
  slider.t = t; slider.draw();
  const d = new Date(t), later = t > slider.end + 1000;
  $('clock-time').textContent = d.toISOString().slice(11, 19);
  $('clock-date').textContent = d.toLocaleDateString('en-GB', { weekday: 'short', day: 'numeric', month: 'short', timeZone: 'UTC' }) + ' UTC' + (later ? ', predicted' : '');
}
// glide moves the clock on evenly to the time of the newest picture.
let gliding = 0;
function glide(t, over) {
  const from = slider.t, began = performance.now();
  cancelAnimationFrame(gliding);
  S.t = t;
  if (t < from || t - from > 3 * 3600e3) return showTime(t);
  const step = () => {
    const k = Math.min(1, (performance.now() - began) / over);
    showTime(from + (t - from) * k);
    if (k < 1 && S.live) gliding = requestAnimationFrame(step);
  };
  step();
}
// readTime understands 13:42, 13:42:10 and 2026-12-24 13:42, always in UTC. A
// time alone means the day that is nearest to the selected moment and has data.
function readTime(text) {
  const m = text.trim().match(/^(?:(\d{4}-\d\d-\d\d)[ T]+)?(\d{1,2}):(\d\d)(?::(\d\d))?\s*(?:Z|UTC)?$/i);
  if (!m) return NaN;
  const clock = `${m[2].padStart(2, '0')}:${m[3]}:${m[4] || '00'}Z`;
  if (m[1]) return Date.parse(`${m[1]}T${clock}`);
  const day = 86400e3, near = Date.parse(`${new Date(S.t).toISOString().slice(0, 10)}T${clock}`);
  const all = [near, near - day, near + day].sort((a, b) => Math.abs(a - S.t) - Math.abs(b - S.t));
  return all.find(t => t >= slider.lo && t <= slider.hi) ?? near;
}
function askTime(on) {
  const input = $('clock-input');
  if (on === !input.hidden) return;
  $('clock-set').hidden = on; input.hidden = !on;
  if (on) { input.value = new Date(S.t).toISOString().slice(0, 19).replace('T', ' '); input.focus(); input.select(); }
}
$('clock-set').onclick = () => askTime(true);
$('clock-input').onblur = () => askTime(false);
$('clock-input').onkeydown = e => {
  if (e.key === 'Escape') { askTime(false); $('clock-set').focus(); }
  if (e.key !== 'Enter') return;
  e.preventDefault(); // or it would press the button that gets the focus next
  const t = readTime(e.target.value);
  if (isNaN(t)) return toast('Type a time in UTC, such as 13:42:10 or 2026-12-24 13:42.');
  if (t < slider.lo || t > slider.hi) toast('There is no data at that time, so this is the nearest.');
  else $('toast').hidden = true;
  askTime(false); $('clock-set').focus();
  goLive(false); if (S.playing) togglePlay(false);
  setTime(slider.clamp(t));
  const w = slider.a1 - slider.a0;
  if (S.t < slider.a0 || S.t > slider.a1) slider.show(S.t - w / 2, S.t + w / 2);
};
const slider = new Slider($('slider'), {
  change(t, done) { goLive(false); if (S.playing) togglePlay(false); if (t !== S.t) setTime(t); if (done && moving) rest(); },
  axis() { tasksView?.draw(); },
});
var tasksView = new TaskTimeline($('tasks-canvas'), slider, t => {
  goLive(false); if (S.playing) togglePlay(false);
  if (S.t < t.start || S.t >= t.end) setTime(slider.clamp(t.start + 1000), true);
  select('task', t.id, closeUp('task'));
});

for (const [id, steps] of [['back', BACK], ['ahead', AHEAD]]) {
  const input = $(id), out = $(id + '-out');
  input.max = steps.length - 1;
  const show = () => { out.textContent = span(S[id]); slider[id] = S[id] * 1000; input.setAttribute('aria-valuetext', span(S[id])); slider.draw(); };
  let i = steps.findIndex(s => s >= S[id]); input.value = i < 0 ? steps.length - 1 : i; S[id] = steps[input.value];
  input.addEventListener('input', () => { S[id] = steps[input.value]; show(); if (id === 'ahead') bounds(); S.playing || scrub(); });
  show();
}

let liveTimer;
function goLive(on) {
  if (on && S.set?.status !== 'live' && !growing()) return;
  const was = S.live;
  S.live = on; $('live').classList.toggle('on', on);
  clearTimeout(liveTimer);
  if (!on) return;
  if (S.playing) togglePlay(false);
  if (S.set.run) { followRun(); if (!was) slider.fit(); return; }
  const tick = async () => {
    clearTimeout(liveTimer);
    if (document.hidden) return;
    const began = now();
    // Two seconds back, on an even second: arrived, and shared between users.
    const at = Math.floor((began - 2000) / 2000) * 2000;
    bounds(); setTime(at, true);
    await settle();
    // On to the next even second, or a slower pace if the server needs it.
    const due = Math.max(2000, (now() - began) * 2);
    clearTimeout(liveTimer);
    if (S.live) liveTimer = setTimeout(tick, began + due - began % 2000 - now() + 50);
  };
  tick();
  if (!was) slider.fit();
}
// followRun keeps to the newest moment of a running simulation that is stored,
// at the pace of the simulation.
let round = 0;
async function followRun() {
  const mine = ++round;
  while (S.live && growing() && mine === round && !document.hidden) {
    const began = performance.now();
    const edge = await refreshRun();
    if (!S.live || mine !== round) return;
    if (edge && Math.floor(edge / 1000) * 1000 !== S.t) {
      const at = Math.floor(edge / 1000) * 1000;
      S.t = at; bounds();
      const shown = refreshOverlay();
      glide(at, 1000);
      await shown;
      saveState(); refreshSummary(); refreshDetails(); refreshTasks(); activity.refresh();
      settled = settling;
    }
    await new Promise(r => setTimeout(r, Math.max(200, 1000 - performance.now() + began)));
  }
  if (S.live && mine === round && S.set.run && !growing()) { goLive(false); bounds(); setTime(slider.clamp(runEdge), true); settle(); } // it ended
}

let runEdge = 0, runTimer, runBusy = false;
let placed = start.get('at') ? S.ds : ''; // the run whose area was brought into view
// refreshRun reads the clock of a run, and gives the newest time to show.
async function refreshRun() {
  if (!S.set?.run) return 0;
  const ds = S.ds;
  try {
    const r = await (await api(`api/runs/${ds}`)).json(), c = r.clock;
    if (ds !== S.ds) return 0;
    if (S.set.status === 'gone') { // it started over
      await datasets();
      if (ds === S.ds) await useDataset(ds);
      return runEdge;
    }
    const stored = Date.parse(r.stored), now = Date.parse(c.now), was = S.set.status;
    $('fused-section').hidden = !r.fused;
    // A run that is done may still get tracks, findings or scores: draw it anew.
    const newer = was === r.status && !growing() && S.set.updated && r.updated !== S.set.updated;
    if (newer) { S.set.updated = r.updated; S.playing || settle(); }
    runEdge = Math.max(Date.parse(S.set.from), Math.min(now, stored > 0 ? stored : now));
    if (r.box && !placed) { placed = ds; const wide = innerWidth > 760; // a little of the rim may lie under the edges, for a zoom step more
      map.fitBounds(L.latLngBounds([r.box[1], r.box[0]], [r.box[3], r.box[2]]).pad(wide ? -.07 : 0), { animate: false, maxZoom: 7, paddingTopLeft: wide ? [230, 50] : [0, 60] }); }
    if (was !== r.status) {
      S.set.status = r.status;
      // One that was done and starts over has yet to reach the time shown.
      if (was === 'ready' && growing() && S.t > runEdge + 1000) { await datasets(); if (ds === S.ds) await useDataset(ds); return runEdge; }
      pollSets();
    }
    // A clock that stands still although it should run tells of a program that ended.
    const quiet = c.state !== 'done' && Date.now() + skew - Date.parse(c.wall) > 20e3;
    const at = new Date(now).toISOString(), late = now - stored, live = growing();
    // Without tracks at the newest time it helps to know how far the tracker is.
    const tracked = Date.parse(r.tracked), behind = Math.min(now, stored > 0 ? stored : now) - tracked > Math.max(10 * 60e3, 20e3 * c.achieved);
    const upTo = new Date(behind ? tracked : now);
    const tracks = behind ? `racks so far up to ${upTo.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })} ${upTo.toISOString().slice(11, 16)}` : '';
    // Of a simulation that is over, all that is left is to read its files.
    const reading = live && c.state === 'done';
    $('run').hidden = !live && !tracks;
    document.querySelector('#run .dot').className = 'dot ' + (reading ? 'loading' : quiet ? 'failed' : c.state === 'paused' ? 'paused' : 'running');
    $('run-text').textContent = reading ? r.message || 'Reading its files' : quiet ? 'The simulator has stopped answering'
      : c.state === 'paused' ? 'Simulation paused' : `Simulating at ${c.achieved >= 10 ? Math.round(c.achieved) : c.achieved.toFixed(1)}×` + (late > Math.max(20e3, 5e3 * c.achieved) ? `, map ${Math.round(late / 60e3)} min behind` : '') + (tracks && ', t' + tracks);
    if (!live && tracks) { $('run-text').textContent = 'T' + tracks; document.querySelector('#run .dot').className = 'dot paused'; }
    $('run-text').title = `The simulation is at ${at.slice(0, 19).replace('T', ' ')} UTC`;
    if (!runBusy) { $('run-pause').textContent = c.state === 'paused' ? 'Resume' : 'Pause'; const o = [...$('run-speed').options].find(o => +o.value === c.speed); if (document.activeElement !== $('run-speed') && o) $('run-speed').value = o.value; }
    $('run-pause').disabled = $('run-speed').disabled = quiet;
    $('run-pause').hidden = $('run-speed').hidden = !live || reading;
    document.querySelector('#dataset .dot').className = 'dot ' + S.set.status;
    $('live').hidden = !live;
    return runEdge;
  } catch (e) {
    if (e.status === 404 && ds === S.ds) runGone(); else if (S.live) toast(e.message);
    return 0;
  }
}
// runGone says that the files of the run on the map were removed. Its picture
// goes, since nothing in it could be opened. If the run starts over, the page
// follows it again.
function runGone() {
  if (S.set.status === 'gone') return;
  goLive(false); if (S.playing) togglePlay(false);
  S.set.status = 'gone';
  clearTimeout(again); items.closeAll(); select(''); showQuality();
  over?.remove(); over = null; $('counts').replaceChildren(); $('live').hidden = true;
  document.querySelector('#run .dot').className = document.querySelector('#dataset .dot').className = 'dot failed';
  $('run').hidden = false; $('run-pause').hidden = $('run-speed').hidden = true;
  $('run-text').textContent = 'This run was removed. If it starts over, it shows here.'; $('run-text').title = '';
}
async function control(paused, pace) {
  runBusy = true;
  try {
    await api(`api/runs/${S.ds}/control`, { method: 'POST', body: JSON.stringify({ speed: +$('run-speed').value, paused }) });
    toast(paused && pace ? 'It will run at this pace once you resume it.' : paused ? 'The simulation pauses within a second or two.' : 'The simulation changes its pace within a second or two.');
  } catch (e) { trouble(e); }
  setTimeout(() => runBusy = false, 2500);
}
$('run-pause').onclick = () => { const pause = $('run-pause').textContent === 'Pause'; control(pause); $('run-pause').textContent = pause ? 'Resume' : 'Pause'; };
$('run-speed').onchange = () => control($('run-pause').textContent === 'Resume', true); // one that stands still stays so

document.addEventListener('visibilitychange', () => { if (!document.hidden && S.live) goLive(true); });
addEventListener('hashchange', () => location.reload()); // a link to another view, pasted into this page

function bounds() {
  const lo = Date.parse(S.set.from), end = S.set.run ? Math.max(Date.parse(S.set.to), growing() ? runEdge : 0) : S.live || S.set.status === 'live' ? now() : Date.parse(S.set.to);
  // Leave room for the look-ahead, and for a little of the plan.
  slider.live = S.set.status === 'live' || growing();
  slider.range(lo, end + Math.max(S.ahead * 1000, Math.min((end - lo) * .1, 6 * 3600e3)), end);
}

/* ---- data ---- */

let histTimer;
async function histogram() {
  try {
    const h = await (await api(`api/histogram/${S.ds}?by=${S.by}`)).json();
    slider.step = h.step * 1000; slider.bins = (h.bins || []).map(b => ({ t: Date.parse(b.t), n: b.n })); slider.draw();
  } catch (e) { console.error(e); }
}
// minutely shows what arrived late, for those who look at the past of live data.
function minutely() {
  if (S.set.status === 'gone') return;
  histogram();
  if (growing()) return pollSets();
  if (S.set.status !== 'live' || S.live || busy() || document.hidden) return;
  if (tiles) tiles.holes = true;
  settle();
}
async function datasets() {
  const asked = Date.now(), r = await api('api/datasets');
  setClock(r, asked);
  return S.sets = await r.json();
}

async function useDataset(name, keepTime) {
  const set = S.sets.find(s => s.name === name);
  if (!set) return false;
  if (S.playing) togglePlay(false);
  const changed = S.ds !== name;
  S.ds = name; S.set = set; map.setMaxZoom(set.run ? 18 : 14);
  if (changed) { items.closeAll(); $('counts').replaceChildren(); runEdge = 0; if (set.run && placed !== name) placed = ''; showQuality(); }
  $('dataset-name').textContent = name === 'live' ? 'Live data' : name;
  document.querySelector('#dataset .dot').className = 'dot ' + set.status;
  $('live').hidden = set.status !== 'live' && !growing(); $('run').hidden = true;
  $('feeds-section').hidden = $('feeds-open').hidden = !set.run; $('meas-section').hidden = !!set.run;
  if (changed || !set.run) $('fused-section').hidden = true;
  // On a phone there is no room for what can be searched for.
  $('search').placeholder = matchMedia('(max-width: 760px)').matches ? 'Search' : set.run ? 'Find an entity, name, address or track' : 'Find a track, satellite or task';
  // A link may ask for a run without any of its feeds. Otherwise they all show.
  if (set.run && !FEEDS.some(f => S.layers.has(f)) && !(start.has('layers') && start.get('ds') === name)) { for (const f of FEEDS) S.layers.add(f); showLayers(); }
  if (!set.run) {
    for (const f of FEEDS) S.layers.delete(f);
    if (placed && changed) { placed = ''; map.setView([25, 10], 3, { animate: false }); } // the run's area says nothing here
  }
  activity.show(activity.open && !!set.run);
  clearInterval(runTimer); if (set.run) { await refreshRun(); runTimer = setInterval(() => S.live || document.hidden || refreshRun().then(() => growing() && bounds()), 2000); }
  $('truth-section').hidden = $('scores-open').hidden = !(set.truth > 0);
  if (!(set.truth > 0)) S.layers.delete('truth');
  if (changed && !keepTime) { S.sel = S.sensor = ''; S.live = false; slider.lo = 0; showLayers(); }
  bounds(); histogram(); clearInterval(histTimer); histTimer = setInterval(minutely, growing() ? 6e3 : 60e3);
  if (!keepTime || !S.t) {
    if (set.status === 'live' || growing() && runEdge) return goLive(true), true;
    goLive(false);
    // Start where the past and the predictions both have something to show.
    setTime(Math.round((Date.parse(set.from) + (Date.parse(set.to) - Date.parse(set.from)) * .6) / 60e3) * 60e3, true);
  } else setTime(slider.clamp(S.t), true);
  settle();
  return true;
}

const when = s => new Date(s).toISOString().slice(0, 16).replace('T', ' ');
function listSets() {
  const box = $('sets');
  box.replaceChildren(...S.sets.map(d => {
    const row = el('div', { className: 'set' + (d.name === S.ds ? ' current' : '') });
    const text = { live: 'Live', running: 'Simulation running', paused: 'Simulation paused', loading: d.message || 'Loading', failed: 'Failed: ' + d.message, ready: d.message }[d.status];
    const facts = [text, d.measurements ? num(d.measurements) + ' measurements' : '', d.truth ? 'with truth' : '',
      d.measurements ? (d.status === 'live' ? `since ${when(d.from)} UTC` : `${when(d.from)} to ${when(d.to)} UTC`) : ''].filter(Boolean).join(' · ');
    const does = el('div', { className: 'do' });
    if (d.measurements || d.tracks || d.run || d.status === 'live') {
      const open = () => { $('data-dialog').close(); useDataset(d.name); };
      does.append(el('button', { className: 'field', textContent: 'Open', onclick: open }));
      row.classList.add('opens');
      row.onclick = e => { if (!does.contains(e.target)) open(); };
    }
    if (d.prefix && !d.run && d.status !== 'loading') does.append(el('button', { className: 'field', textContent: 'Load new files', title: 'Load files added to the folder since last time', onclick: () => load(d.prefix, d.name) }));
    if (d.status !== 'live' && d.status !== 'loading') does.append(el('button', { className: 'field', textContent: 'Remove', onclick: e => remove(d, e.target) }));
    row.append(el('span', { className: 'dot ' + d.status }), el('strong', { textContent: d.name === 'live' ? 'Live data' : d.name }), does, el('p', { textContent: facts }));
    return row;
  }));
  if (!S.sets.length) box.append(el('p', { className: 'note', textContent: 'Nothing is loaded yet. Load a recording below, or start the live feed.' }));
  listFound();
}
// The recordings in the bucket that are not loaded.
let found = []; // none yet: still looking
function listFound() {
  if (!found.length) return;
  // The archive of live data holds a folder a day. Offer those as one, with the
  // days to choose from, since much of what happens runs past midnight UTC.
  const daily = new Map();
  for (const p of found) if (/\/\d{4}-\d\d-\d\d$/.test(p)) daily.set(p.slice(0, -11), [...daily.get(p.slice(0, -11)) || [], p]);
  const single = found.filter(p => !(daily.get(p.slice(0, -11))?.length > 1) && !S.sets.some(d => d.prefix === p));
  const row = (name, more, prefix) => el('div', { className: 'set' }, el('strong', { textContent: name }), ...more,
    el('button', { className: 'field', textContent: 'Load', ariaLabel: 'Load ' + name, onclick: e => { e.target.disabled = true; load(prefix(), '').then(() => e.target.disabled = false); } }));
  if ($('found').contains(document.activeElement) && document.activeElement.tagName === 'SELECT') return; // someone is choosing
  $('found').replaceChildren(...[...daily].filter(([, ps]) => ps.length > 1).map(([root, ps]) => {
    const days = ps.map(p => p.slice(-10)), was = chosen[root] ||= [days.at(-1), days.at(-1)];
    const pick = (i, label) => {
      const s = el('select', { className: 'field', ariaLabel: label, onchange: e => { was[i] = e.target.value; if (was[0] > was[1]) was[1 - i] = was[i]; a.value = was[0]; b.value = was[1]; } },
        ...days.map(d => el('option', { value: d, textContent: d })));
      s.value = was[i];
      return s;
    };
    const a = pick(0, 'First day'), b = pick(1, 'Last day');
    return row(root, [el('span', { className: 'days' }, a, ' to ', b)], () => {
      const want = days.filter(d => d >= was[0] && d <= was[1]);
      return want.length > 1 ? `${root}/{${want}}` : `${root}/${want[0]}`;
    });
  }), ...single.map(p => row(p, [], () => p)));
}
const chosen = {}; // first and last day by folder
async function remove(d, button) {
  // A second press confirms. The files in S3 are never touched.
  if (button.textContent === 'Remove') { button.textContent = 'Remove it?'; setTimeout(() => button.textContent = 'Remove', 4000); return; }
  try { await api('api/datasets/' + d.name, { method: 'DELETE' }); await datasets(); listSets(); toast(`Removed ${d.name}. Its files are still in S3.`); } catch (e) { trouble(e); }
}
async function load(prefix, name) {
  $('load-error').hidden = true;
  try {
    const got = await (await api('api/datasets', { method: 'POST', body: JSON.stringify({ prefix, name }) })).json();
    loads.add(got.name);
    setTimeout(pollSets, 300);
  } catch (e) { $('load-error').textContent = e.message; $('load-error').hidden = false; }
}
let setsTimer;
const loads = new Set(); // names to report on once they are done
async function pollSets() {
  clearTimeout(setsTimer);
  try { await datasets(); } catch (e) { trouble(e); setsTimer = setTimeout(pollSets, 5000); return; }
  for (const s of S.sets) if (s.status === 'loading') loads.add(s.name);
  for (const s of S.sets) if (loads.has(s.name) && s.status !== 'loading' && loads.delete(s.name)) toast(s.status === 'ready' ? `${s.name} is ready.` : `${s.name} did not load. ${s.message}`);
  if ($('data-dialog').open) listSets();
  const mine = S.sets.find(s => s.name === S.ds);
  if (growing(mine) && growing()) { S.set = mine; bounds(); $('truth-section').hidden = $('scores-open').hidden = !(mine.truth > 0); return again(); }
  if (mine && S.set && mine.status !== 'live' && (mine.updated !== S.set.updated || mine.status !== S.set.status)) useDataset(S.ds, true);
  again();
  function again() { if ($('data-dialog').open || loads.size) setsTimer = setTimeout(pollSets, loads.size ? 1000 : 2500); }
}
$('dataset').onclick = async () => {
  $('data-dialog').showModal(); listSets(); pollSets();
  if (!found.length) $('found').textContent = 'Looking for recordings in the bucket…';
  try { found = await (await api('api/recordings')).json(); } catch (e) { console.error(e); $('found').textContent = 'Could not look into the bucket. Type a folder below.'; return; }
  $('prefixes').replaceChildren(...found.map(p => el('option', { value: p })));
  found.length ? listFound() : $('found').textContent = 'There are no recordings in the bucket yet.';
};
$('load-form').onsubmit = e => { e.preventDefault(); load($('prefix').value.trim(), $('load-name').value.trim()); };
$('help-open').onclick = () => $('help-dialog').showModal();
$('scores-open').onclick = async () => {
  $('scores-dialog').showModal(); $('scores-body').textContent = 'Loading…';
  try {
    const get = async (p, ds) => (await api(`api/${p}/${ds}`)).json(), ds = S.ds;
    const [rows, worst] = await Promise.all([get('scores', ds), get('worst', ds)]);
    // Another tracker's run over the same time can stand beside this one.
    const others = S.sets.filter(d => d.name !== ds && d.truth && d.tracks && d.status === 'ready' && d.from < S.set.to && d.to > S.set.from).map(d => d.name);
    const show = than => showScores($('scores-body'), rows, worst, (kind, id, t) => {
      $('scores-dialog').close();
      S.layers.add('truth'); S.layers.add('tracks'); showLayers();
      if (S.playing) togglePlay(false);
      setTime(t, true); select(kind, id, 9);
    }, others, async name => { try { show(name && { name, rows: await get('scores', name) }); } catch (e) { trouble(e); } }, than, !!S.set.run);
    show();
  } catch (e) { $('scores-body').textContent = e.message; }
};
// On a narrow screen the windows of feeds, trust and scores are in a menu.
const menu = open => { $('tools').classList.toggle('open', open); $('more').ariaExpanded = $('tools').classList.contains('open'); };
$('more').onclick = () => menu(!$('tools').classList.contains('open'));
$('tools').addEventListener('click', () => menu(false));
document.addEventListener('pointerdown', e => { if (!e.target.closest('#tools, #more')) menu(false); });
$('trust-open').onclick = async () => {
  $('trust-dialog').showModal(); $('trust-body').textContent = 'Loading…';
  const ds = S.ds, truth = S.layers.has('truth') && S.set.truth > 0;
  try {
    const d = await (await api(`api/trust/${ds}?${query(truth ? { truth: 1 } : {})}`)).json();
    if (ds !== S.ds) return;
    const leave = () => { $('trust-dialog').close(); goLive(false); if (S.playing) togglePlay(false); };
    showTrust($('trust-body'), d, {
      finding: f => { leave(); S.layers.add('warnings'); showLayers(); select('finding', f.id, 9); },
      source: s => {
        leave();
        if (s.track) { S.layers.add('tracks'); showLayers(); return select('track', s.track, 9); }
        if (s.lat || s.lon) map.setView([s.lat, s.lon], Math.max(map.getZoom(), 9));
        if (s.item) items.open(s.item);
      },
      truth: id => { leave(); S.layers.add('truth'); showLayers(); select('truth', id, 9); },
    });
  } catch (e) { $('trust-body').textContent = e.message; }
};
for (const d of document.querySelectorAll('dialog')) d.addEventListener('click', e => { if (e.target === d) d.close(); });

/* ---- layers ---- */

function showLayers() {
  for (const b of document.querySelectorAll('[data-layer]')) b.checked = S.layers.has(b.dataset.layer);
  for (const b of document.querySelectorAll('[data-kind]')) b.checked = S.kinds.has(b.dataset.kind);
  $('by').value = S.by; $('known').checked = S.known; $('known').disabled = S.by === 'arrival';
  $('only-run').hidden = !S.sensor; $('only-run').textContent = `Only from ${S.sensor}  ×`;
  $('mode').value = S.mode; $('conf').value = S.conf;
  $('only').hidden = !S.sensor; $('only').textContent = `Only from ${S.sensor}  ×`;
  $('scale').hidden = S.mode === 'type';
  if (S.mode !== 'type') document.querySelectorAll('#scale .ends span').forEach((s, i) => s.textContent = SCALES[S.mode][i]);
}
$('layers').addEventListener('change', e => {
  const b = e.target, put = (set, v) => b.checked ? set.add(v) : set.delete(v);
  if (b.dataset.layer) put(S.layers, b.dataset.layer);
  else if (b.dataset.kind) put(S.kinds, b.dataset.kind);
  else if (b.id === 'known') S.known = b.checked;
  else S[b.id] = b.value;
  if (b.id === 'by') histogram();
  showLayers(); S.playing || settle();
});
$('layers-toggle').onclick = e => { const open = $('layers-body').hidden; $('layers-body').hidden = !open; e.target.ariaExpanded = open; };
if (innerWidth < 760) $('layers-toggle').click(); // a phone needs the room for the map

/* ---- looking things up ---- */

const box = $('details-body');
function select(kind, id, fly) {
  if (kind === 'item') return items.open(id);
  beneath = '';
  S.sel = kind ? `${kind}:${id}` : ''; tasksView.sel = kind === 'task' ? id : null; tasksView.draw();
  if (!kind) $('details').hidden = true;
  flying = fly || 0;
  if (!S.playing) settle(); else if (kind) refreshDetails();
}
// spot is where the selection is. flying asks to go there once that is known, at
// this zoom or closer.
let spot = null, flying = 0;
const flyTo = zoom => { if (spot) map.setView([spot.lat, spot.lon], Math.max(map.getZoom(), zoom)); };
const closeUp = kind => kind === 'task' || kind === 'satellite' ? 4 : kind === 'finding' || kind === 'item' ? 9 : 6;
// alerts are what a consistency check doubts about the selection.
const alerts = list => (list || []).map(a => {
  const inside = [sign(), el('span', {}, el('strong', { textContent: a.title + (a.prob ? `, ${Math.round(a.prob * 100)}% sure` : '') }), el('small', { textContent: a.detail }))];
  if (!a.id) return el('div', { className: 'alert' }, ...inside);
  return el('button', { className: 'alert', title: 'Show this finding', onclick: () => select('finding', a.id) }, ...inside);
});
const facts = list => { const d = el('dl'); for (const f of list || []) d.append(el('dt', { textContent: f.name }), el('dd', { textContent: f.value })); return d; };
let detailsFor = 0;
async function refreshDetails() {
  const ent = focusOf();
  if (!ent) { entity.clear(); $('details').classList.remove('entity'); }
  else return showEntity(ent);
  if (!S.sel || S.sel.startsWith('item:')) return;
  const id = ++detailsFor;
  try {
    const e = await (await api(`api/entity/${S.ds}?${query()}`)).json();
    if (id !== detailsFor || !S.sel) return;
    spot = e.lat != null ? e : null;
    if (flying) { const zoom = flying; flying = 0; flyTo(zoom); }
    box.replaceChildren(el('h2', { textContent: e.title }), el('p', { textContent: e.note }), ...alerts(e.alerts), facts(e.facts));
    // While the truth shows: whether a finding is right.
    if (e.verdict) box.append(el('p', { className: 'truly' }, verdict(e), el('span', { textContent: 'By the truth: ' + e.why })));
    const does = el('div', { className: 'actions' });
    if (spot) does.append(el('button', { className: 'field', textContent: 'Go to it', onclick: () => flyTo(closeUp(S.sel.split(':')[0])) }));
    if (e.track) does.append(el('button', { className: 'field', textContent: 'Its track', onclick: () => { S.layers.add('tracks'); showLayers(); select('track', e.track, 9); } }));
    if (e.item) does.append(el('button', { className: 'field', textContent: 'The file', title: 'Open the file that shows it', onclick: () => items.open(e.item) }));
    if (e.start >= slider.lo && e.start <= slider.hi) does.append(el('button', { className: 'field', textContent: 'Go to its start', onclick: () => { goLive(false); setTime(slider.clamp(e.start + 1000)); } }));
    if (S.sel.startsWith('satellite:')) {
      const sat = S.sel.slice(10), only = S.sensor === sat;
      does.append(el('button', { className: 'field', textContent: only ? 'Show all measurements' : 'Only its measurements', onclick: () => onlySensor(only ? '' : sat) }));
    }
    if (does.children.length) box.append(does);
    const [kind, name] = [S.sel.split(':')[0], S.sel.slice(S.sel.indexOf(':') + 1)];
    if (e.entities?.length) {
      box.append(el('h3', { textContent: e.entities.length === 1 ? 'Its entity' : 'Its entities' }),
        ...e.entities.map(h => el('button', { className: 'hit', title: 'What the fusion made of it', onclick: () => select('entity', h.id) }, h.title, el('small', { textContent: h.note }))));
    }
    if (S.set.run && (kind === 'track' || kind === 'truth')) await items.history(box, kind, name);
    $('details').hidden = false;
  } catch (e) { flying = 0; if (e.name !== 'AbortError') { S.sel = ''; $('details').hidden = true; } }
}
// showEntity fills the panel with one entity of the fusion, and puts it on the map.
async function showEntity(ent) {
  const id = ++detailsFor;
  try {
    const fly = flying; flying = 0;
    const e = await entity.show(box, ent, fly);
    if (id !== detailsFor || focusOf() !== ent) return;
    spot = e.lat != null ? e : null;
    $('details').classList.add('entity'); $('details').hidden = false;
  } catch (e) {
    if (e.name === 'AbortError' || id !== detailsFor) return;
    if (e.status === 404 && S.sel === 'entity:' + ent) { S.sel = ''; entity.clear(); $('details').hidden = true; toast(`There is no entity ${ent} in this run`); }
    else trouble(e);
  }
}
// onlySensor narrows the measurements to those of one satellite.
function onlySensor(name) {
  S.sensor = name;
  if (name) S.layers.add('measurements');
  showLayers(); S.playing || settle();
}
$('only').onclick = $('only-run').onclick = () => onlySensor('');
document.querySelector('#details .close').onclick = () => select('');
document.querySelector('#details .grip').onclick = () => $('details').classList.toggle('tall');

const lookup = async (ll, layers, signal) => (await api(`api/pick/${S.ds}?${new URLSearchParams({ ...Object.fromEntries(query({ layers })), lon: ll.lng, lat: ll.lat, z: map.getZoom() })}`, { signal })).json();
map.on('click', async e => {
  if (!S.set) return;
  try {
    const hits = await lookup(e.latlng, [...S.layers].join());
    if (!hits.length) return S.sel ? select('') : $('details').hidden = true;
    const first = hits[0];
    if (hits.length === 1 && first.kind === 'item') return items.open(first.id, e.containerPoint);
    if (first.kind !== 'measurement' && hits.filter(h => h.kind !== 'task' || first.kind === 'task').length === 1) return select(first.kind, first.id);
    if (S.sel) { S.sel = ''; settle(); }
    detailsFor++;
    const most = S.set.run && hits.filter(h => h.kind !== 'task').length >= 24; // the server gives no more
    // Under a heading for each sort of thing, the nearest sort first.
    const sorts = new Map(), sort = h => h.feed ? FEED[h.feed][0] : { entity: 'Entities', track: 'Tracks', truth: 'Truth', satellite: 'Satellites', task: 'Tasks', measurement: 'Measurements', finding: 'Findings' }[h.kind];
    for (const h of hits) sorts.set(sort(h), [...sorts.get(sort(h)) || [], h]);
    box.replaceChildren(el('h2', { textContent: 'At this point' }), el('p', { textContent: most ? `The nearest ${hits.length} things. Zoom in to tell them apart.` : hits.length + (hits.length === 1 ? ' thing found' : ' things found') }),
      ...most && map.getZoom() < map.getMaxZoom() ? [el('div', { className: 'actions' }, el('button', { className: 'field', textContent: 'Zoom in here', onclick: () => { $('details').hidden = true; map.setView(e.latlng, map.getZoom() + 3); } }))] : [],
      ...[...sorts].flatMap(([name, of]) => [...sorts.size > 1 ? [el('h3', { className: 'sort', textContent: name })] : [], ...of]).map(h => {
        if (h instanceof Element) return h;
        const b = el('button', { className: 'hit' }, h.title, el('small', { textContent: h.note }));
        b.onclick = () => h.kind === 'item' ? items.open(h.id) : h.kind === 'measurement'
          ? box.replaceChildren(el('h2', { textContent: h.title }), el('p', { textContent: h.note }), facts(h.data)) : select(h.kind, h.id);
        return b;
      }));
    $('details').hidden = false;
  } catch (err) { trouble(err); }
});

const tip = L.tooltip({ className: 'tip', direction: 'right', offset: [12, 0] });
let hoverTimer, hoverAbort;
map.on('mousemove', e => {
  clearTimeout(hoverTimer);
  if (!S.set || busy()) return;
  hoverTimer = setTimeout(async () => {
    hoverAbort?.abort(); hoverAbort = new AbortController();
    try {
      const hits = await lookup(e.latlng, [...S.layers].filter(l => l !== 'measurements').join(), hoverAbort.signal);
      const h = hits[0];
      map.getContainer().classList.toggle('picking', !!h);
      if (h && h.kind !== 'task') tip.setLatLng([h.lat, h.lon]).setContent(el('span', { textContent: `${h.title}, ${h.note}` })).addTo(map);
      else tip.remove();
    } catch { /* a lookup that no longer matters */ }
  }, 90);
});
map.on('mouseout movestart', () => { clearTimeout(hoverTimer); tip.remove(); });

let searchTimer, searched = '', eager = false; // the text that the list answers, and whether Enter was pressed before it came
async function search() {
  clearTimeout(searchTimer);
  const text = $('search').value.trim(), list = $('results');
  try {
    const hits = await (await api(`api/search/${S.ds}?${query({ q: text })}`)).json();
    if (text !== $('search').value.trim()) return; // they typed on
    list.replaceChildren(...hits.map(h => el('li', {}, el('button', { onclick: () => {
      $('search').value = searched = ''; list.replaceChildren(); list.hidden = true;
      if (h.kind === 'item') map.setView([h.lat, h.lon], Math.max(map.getZoom(), closeUp(h.kind)));
      select(h.kind, h.id, closeUp(h.kind));
    } }, h.title, el('small', { textContent: h.note })))));
    if (!hits.length) list.append(el('p', { textContent: 'Nothing found at the selected time' }));
    list.hidden = false; searched = text;
    if (eager) pickFirst();
  } catch (e) { trouble(e); }
  eager = false;
}
function pickFirst() {
  const first = $('results').querySelector('button');
  if (first) { first.click(); $('search').blur(); }
}
$('search').addEventListener('input', () => {
  clearTimeout(searchTimer); eager = false;
  if ($('search').value.trim().length < 2 || !S.set) { $('results').hidden = true; searched = ''; return; }
  searchTimer = setTimeout(search, 200);
});
document.querySelector('.search').addEventListener('keydown', e => {
  const typing = e.target === $('search'), all = [...$('results').querySelectorAll('button')], at = all.indexOf(e.target);
  if (e.key === 'Escape') { $('results').hidden = true; e.target.blur(); }
  else if (e.key === 'Enter' && typing) {
    const text = $('search').value.trim();
    if (text.length < 2 || !S.set) return;
    if (text === searched) pickFirst(); else { eager = true; search(); }
  } else if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && !$('results').hidden) {
    e.preventDefault(); e.stopPropagation(); // the arrows move time elsewhere
    (all[at + (e.key === 'ArrowDown' ? 1 : -1)] || (at > 0 ? all[at] : $('search'))).focus();
  }
});
document.addEventListener('pointerdown', e => { if (!e.target.closest('.search')) $('results').hidden = true; });

/* ---- task timeline ---- */

tasksView.onMap = ({ box: [west, south, east, north] }) => {
  const b = map.getBounds();
  return [-360, 0, 360].some(d => b.intersects([[south, west + d], [north, east + d]]));
};
let tasksKey = '';
async function refreshTasks() {
  if ($('tasks-panel').hidden) return;
  // The plan as known at the selected time changes only now and then.
  const key = [S.ds, Math.floor(S.t / 60e3), S.layers.has('actual'), slider.lo, S.set.updated].join();
  if (key !== tasksKey) {
    tasksKey = key;
    try { tasksView.tasks = await (await api(`api/tasks/${S.ds}?${query({ from: Math.round(slider.lo), to: Math.round(slider.hi) + 864e5 })}`)).json(); } catch (e) { tasksKey = ''; return console.error(e); }
  }
  tasksView.draw();
}
$('tasks-toggle').onclick = e => {
  const open = $('tasks-panel').hidden; $('tasks-panel').hidden = !open; e.target.ariaExpanded = open; e.target.classList.toggle('on', open);
  map.invalidateSize({ pan: false }); refreshTasks();
};

/* ---- controls ---- */

$('play').onclick = () => togglePlay();
$('speed').value = [...$('speed').options].some(o => +o.value === S.speed) ? S.speed : 60;
$('speed').onchange = e => { S.speed = +e.target.value; };
$('live').onclick = () => goLive(!S.live);
$('fit').onclick = () => slider.fit();
$('slider').addEventListener('keydown', e => {
  const d = { ArrowLeft: -1, ArrowRight: 1, PageDown: -40, PageUp: 40 }[e.key];
  if (d) { e.preventDefault(); slider.nudge(d * (e.shiftKey ? 10 : 2)); }
  if (e.key === 'Home') slider.set(slider.lo); if (e.key === 'End') slider.set(slider.end);
});
document.addEventListener('keydown', e => {
  if (e.target.closest('input:not([type=range]):not([type=checkbox]),select,dialog') || e.ctrlKey || e.metaKey) return;
  if (e.key === ' ' && !e.target.closest('button')) { e.preventDefault(); togglePlay(); }
  if (e.key === 'l') goLive(true);
  if (e.key === 't') { e.preventDefault(); askTime(true); }
  if (e.key === '?') $('help-dialog').showModal();
  if (e.key === '/') { e.preventDefault(); $('search').focus(); $('search').select(); }
  // The arrows step through time, unless what has the focus uses them.
  if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && !e.altKey && !e.defaultPrevented && !e.target.closest('.leaflet-container, input[type=range], canvas, .win, .search, #tools')) {
    e.preventDefault(); slider.nudge((e.key === 'ArrowLeft' ? -1 : 1) * (e.shiftKey ? 10 : 2));
  }
  if (e.key === 'Escape') { if ($('tools').classList.contains('open')) return menu(false); items.closeTop() || select(''); }
});
map.on('moveend', () => { tasksView.draw(); if (S.playing) return; settle(); });
map.on('zoomstart', () => { frame?.remove(); frame = null; if (!S.playing) setRough(false); });
new ResizeObserver(() => map.invalidateSize({ pan: false })).observe($('map'));

const items = new Items($('windows'), {
  api, query, ds: () => S.ds, truth: () => S.layers.has('truth') && S.set?.truth > 0,
  // The item of the window in front is marked on the map.
  // What was selected before stays in its panel, and is selected again after.
  mark(id) {
    const item = S.sel.startsWith('item:');
    if (id ? S.sel === 'item:' + id : !item) return;
    if (id && !item) beneath = $('details').hidden ? '' : S.sel;
    S.sel = id ? 'item:' + id : $('details').hidden ? '' : beneath;
    S.playing || S.live || settle();
  },
  beside: () => $('details').hidden ? 0 : $('details').offsetWidth + 12,
  goTo(lat, lon, zoom) { map.setView([lat, lon], Math.max(map.getZoom(), zoom)); },
  goAt(t) { goLive(false); if (S.playing) togglePlay(false); setTime(slider.clamp(t)); },
  select, trouble, toast,
});
const activity = new Activity($('feeds-panel'), $('feeds-open'), { api, query, ds: () => S.ds, now: () => S.t, busy, by: () => S.by });

showLayers();
if (S.sel.startsWith('entity:') && !start.get('at')) flying = 7; // a link to an entity goes to it
try {
  await datasets();
  const t = start.get('t');
  if (t && t !== 'live') S.t = +t || 0;
  const want = S.ds && S.sets.some(s => s.name === S.ds) ? S.ds
    : (S.sets.find(s => s.status === 'live' && s.measurements) || S.sets.find(growing) || S.sets.find(s => s.measurements) || S.sets[0])?.name;
  if (want) { const keep = S.t > 0; S.ds = keep ? want : '';  await useDataset(want, keep); } else $('dataset').click();
  if (S.sets.some(s => s.status === 'loading')) pollSets();
} catch (e) { trouble(e); }

// For browser tests and the console.
window.viz = { state: S, map, items, slider, get frames() { return frames; }, get settled() { return !busy() && settled === settling && (S.live || counted === settling); } };
