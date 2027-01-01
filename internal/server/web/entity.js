// The panel and the map layer of one entity of the fusion: its fused path, the
// stretches of the tracker's tracks that it is made of, every file tied to it,
// a time line, and what changed with each version.
import { el, svg, num, clock, lasted, KIND, FEED } from './kit.js';

// One colour for each of the tracker's tracks, in the order in which the entity
// took them. Validated for colour-blind readers as neighbours, on the panel.
export const PART = ['#d28e05', '#e24d8b', '#0aac23', '#9887ef', '#eb6263', '#338ced', '#e76624', '#00a888'];
const STATUS = { open: 'Open', merged: 'Merged', dormant: 'Dormant' };
const when = t => { const d = new Date(t); return d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' }) + ' ' + d.toISOString().slice(11, 16); };

export class Entity {
  // on: api, query, ds, map, now (selected time), goAt(t), select(kind, id), open(item id), believed(), asOf(now), trouble
  constructor(on) {
    this.on = on; this.e = null; this.id = '';
    const pane = on.map.createPane('entity'); pane.style.zIndex = 450;
    this.layer = L.layerGroup().addTo(on.map);
    on.map.on('zoomend', () => this.declutter());
    this.hover = -1;
  }

  // needs tells whether the panel must be asked for again at a time: whether
  // another version applies then.
  needs(id, t, now) {
    const e = this.e;
    if (!e || id !== this.id || now !== this.now || this.ds !== this.on.ds()) return true;
    if (now) return false;
    // Another version applies if another number of them was issued by then.
    const by = u => e.times.filter(x => x <= u).length, v = by(t);
    return v === 0 ? !e.future : e.future || v !== by(Date.parse(e.issued));
  }

  clear() { this.layer.clearLayers(); this.e = null; this.id = ''; this.tip?.remove(); }

  async show(box, id, fly) {
    const now = this.on.asOf(), t = this.on.now();
    if (!this.needs(id, t, now) && this.panel?.isConnected) { this.moveTo(t); return this.e; }
    const r = await this.on.api(`api/fused/${this.on.ds()}?${this.on.query()}`);
    const e = await r.json();
    this.e = e; this.id = id; this.now = now; this.ds = this.on.ds();
    this.colour = new Map();
    for (const p of e.parts) if (!this.colour.has(p.track)) this.colour.set(p.track, PART[this.colour.size % PART.length]);
    this.draw(e);
    box.replaceChildren(this.panel = this.render(e));
    this.moveTo(t);
    if (fly) { this.fly(e); this.declutter(); }
    return e;
  }

  // fly shows the whole life of an entity, beside its panel.
  fly(e) { this.fit(e); }
  fit(e = this.e) {
    const [w, s, x, n] = e.box, phone = innerWidth <= 760;
    if (w || s || x || n) this.on.map.fitBounds([[s, w], [n, x]], { maxZoom: 11, paddingTopLeft: phone ? [20, 70] : [250, 60], paddingBottomRight: phone ? [20, innerHeight * .5] : [420, 40] });
  }
  // declutter hides the names of tracks that would lie on top of others.
  declutter() {
    const shown = [];
    for (const tag of this.tags || []) {
      const p = this.on.map.latLngToContainerPoint(tag.getLatLng()), el = tag.getElement();
      const free = !shown.some(q => Math.abs(q.x - p.x) < 74 && Math.abs(q.y - p.y) < 20);
      if (el) el.style.visibility = free ? '' : 'hidden';
      if (free) shown.push(p);
    }
  }

  // draw puts the entity on the map: its fused path as a wide soft band, each
  // part of a track on it in the colour of that track with its ID, and dashes
  // where it went from one part to the next.
  draw(e) {
    this.layer.clearLayers();
    const pane = 'entity', fused = KIND[e.domain] ? getComputedStyle(document.documentElement).getPropertyValue('--' + e.domain).trim() : '#a3adb8';
    const path = e.path.map(p => [p[2], p[1]]);
    if (path.length > 1) {
      L.polyline(path, { pane, color: '#0b0f14', weight: 13, opacity: .45, lineCap: 'round', lineJoin: 'round', interactive: false }).addTo(this.layer);
      L.polyline(path, { pane, color: fused, weight: 9, opacity: .38, lineCap: 'round', lineJoin: 'round', interactive: false }).addTo(this.layer);
      L.polyline(path, { pane, color: '#e6ebf0', weight: 1, opacity: .7, dashArray: '1 5', interactive: false }).addTo(this.layer);
    }
    this.lines = []; this.tags = [];
    let before = null;
    const named = new Set();
    e.parts.forEach((p, i) => {
      const pts = p.path.map(x => [x[2], x[1]]), col = this.colour.get(p.track);
      if (before && pts.length) {
        L.polyline([before, pts[0]], { pane, color: '#e6ebf0', weight: 1.6, opacity: .85, dashArray: '5 5', interactive: false }).addTo(this.layer);
      }
      if (pts.length) before = pts.at(-1);
      if (pts.length < 1) return;
      const halo = L.polyline(pts, { pane, color: '#0b0f14', weight: 6, opacity: .8, lineCap: 'round', interactive: false }).addTo(this.layer);
      const line = L.polyline(pts, { pane, color: col, weight: 3, opacity: 1, lineCap: 'round' }).addTo(this.layer);
      line.on('mouseover', () => this.light(i)).on('mouseout', () => this.light(-1));
      line.on('click', ev => { L.DomEvent.stop(ev); this.on.goAt(Date.parse(p.from) + 1000); });
      line.bindTooltip(this.partWords(p), { sticky: true, className: 'tip' });
      // The ID of each track where it starts.
      if (named.has(p.track)) { this.lines.push({ line, halo, i }); return; }
      named.add(p.track);
      const mid = pts[Math.min(pts.length - 1, Math.floor(pts.length * .15))];
      const tag = L.marker(mid, { pane, interactive: false, icon: L.divIcon({ className: 'part-tag', html: '', iconSize: null }) }).addTo(this.layer);
      tag.getElement()?.replaceChildren(el('span', { textContent: p.track, style: `--c:${col}` }));
      this.tags.push(tag);
      this.lines.push({ line, halo, i });
    });
    this.declutter();
    this.dot = L.circleMarker([0, 0], { pane, radius: 7, color: '#fff', weight: 2, fill: true, fillColor: fused, fillOpacity: .9, interactive: false });
  }
  partWords(p) {
    const lead = p.prob < 1 ? ` · ${Math.round(p.prob * 100)}% that it follows the part before` : '';
    return `${p.track}${p.part ? `, piece ${p.part + 1}` : ''}: ${clock(Date.parse(p.from))} to ${clock(Date.parse(p.to))}, ${num(p.hits)} detections${lead}`;
  }

  // light shows one part above the others, on the map and on the time line.
  light(i) {
    this.hover = i;
    for (const l of this.lines || []) l.line.setStyle({ weight: l.i === i ? 5 : 3, opacity: i < 0 || l.i === i ? 1 : .45 });
    for (const b of this.panel?.querySelectorAll('[data-part]') || []) b.classList.toggle('lit', +b.dataset.part === i);
  }

  // moveTo puts the marker where the entity was at a time, and the line on
  // the time strip there.
  moveTo(t) {
    const e = this.e;
    if (!e) return;
    const p = e.path, near = 10 * 60e3;
    let at = null;
    if (p.length && t >= p[0][0] - near && t <= p.at(-1)[0] + near) {
      let i = p.findIndex(x => x[0] >= t);
      if (i < 0) at = [p.at(-1)[2], p.at(-1)[1]];
      else if (i === 0) at = [p[0][2], p[0][1]];
      else { const a = p[i - 1], b = p[i], k = (t - a[0]) / Math.max(1, b[0] - a[0]); at = [a[2] + (b[2] - a[2]) * k, a[1] + (b[1] - a[1]) * k]; }
    }
    if (at) this.dot.setLatLng(at).addTo(this.layer); else this.dot.remove();
    this.strip?.move(t);
  }

  render(e) {
    const on = this.on, wrap = el('div', { className: 'entity-view' });
    const status = el('span', { className: 'status ' + e.status, textContent: STATUS[e.status] || e.status });
    wrap.append(el('div', { className: 'ent-head' }, el('h2', {}, el('i', { className: 'ring', style: `--c:${KIND[e.domain] || 'var(--soft)'}` }), e.title), status),
      el('p', { className: 'note', textContent: e.note }));
    // As believed at the selected time, or as known now.
    const mode = el('div', { className: 'seg' });
    mode.setAttribute('role', 'radiogroup'); mode.setAttribute('aria-label', 'Which version');
    for (const [now, text, title] of [[false, 'As believed then', 'The newest version issued by the selected time'], [true, 'As known now', 'The newest version of all']]) {
      const b = el('button', { type: 'button', textContent: text, title, onclick: () => on.asOf(now, true) });
      b.setAttribute('role', 'radio'); b.setAttribute('aria-checked', String(now === this.now));
      mode.append(b);
    }
    wrap.append(mode);
    const said = e.future ? `Not yet believed at the selected time. This is its first version, issued ${when(e.issued)}.`
      : `Version ${e.version} of ${e.versions}, issued ${when(e.issued)}${e.newer ? '. Later versions say more' : ''}.`;
    wrap.append(el('p', { className: 'said' + (e.future ? ' warn' : ''), textContent: said }));
    if (e.status === 'merged' && e.into) {
      wrap.append(el('div', { className: 'went-into' }, el('span', { textContent: `It turned out to be ${e.into}, and went into it.` }),
        el('button', { className: 'field', textContent: 'Open ' + e.into, onclick: () => on.select('entity', e.into) })));
    }
    if (e.before) wrap.append(el('p', { className: 'note', textContent: `A merged entity holds nothing of its own. Shown is what it was in version ${e.before}, before the merge.` }));
    for (const w of e.warnings || []) wrap.append(el('div', { className: 'alert' }, el('span', {}, el('strong', { textContent: 'Doubted: ' + w }), el('small', { textContent: 'A consistency check doubts what it says of itself.' }))));
    wrap.append(el('h3', { className: 'first', textContent: 'Over time' }));
    this.strip = new Strip(e, this.colour, on, i => this.light(i));
    wrap.append(this.strip.node);
    const files = el('p', { className: 'files' });
    const counts = Object.entries(FEED).filter(([f]) => e.counts[f]).map(([f, [name, col]]) => el('span', {}, el('i', { className: 'sw', style: `--c:${col}` }), `${num(e.counts[f])} ${name.toLowerCase()}`));
    files.append(...counts.length ? counts : [el('span', { textContent: 'No files are tied to it yet.' })]);
    wrap.append(files, el('p', { className: 'note', textContent: 'All of its files are lit on the map, whenever they were measured. The rest is dimmed.' }));

    if (e.classes?.length) {
      const bars = el('div', { className: 'bars' });
      for (const c of e.classes) bars.append(el('span', { textContent: c.title }), el('div', {}, el('i', { style: `width:${(c.prob * 100).toFixed(1)}%;background:${KIND[e.domain] || 'var(--soft)'}` })), el('b', { textContent: Math.round(c.prob * 100) + '%' }));
      wrap.append(bars);
    }
    const dl = el('dl');
    for (const f of e.facts) dl.append(el('dt', { textContent: f.name }), el('dd', { textContent: f.value }));
    wrap.append(dl);
    const does = el('div', { className: 'actions' },
      el('button', { className: 'field', textContent: 'Show all of it', title: 'Fit its whole path in view', onclick: () => this.fit() }),
      el('button', { className: 'field', textContent: 'Its start', onclick: () => on.goAt(Date.parse(e.first) + 1000) }),
      el('button', { className: 'field', textContent: 'Its end', onclick: () => on.goAt(Date.parse(e.last)) }));
    wrap.append(does);


    const nTracks = new Set(e.parts.map(p => p.track)).size;
    wrap.append(el('h3', { textContent: e.parts.length ? `Its parts: ${e.parts.length}, of ${nTracks} ${nTracks === 1 ? 'track' : 'tracks'}` : 'No parts of tracks' }));
    const parts = el('ol', { className: 'parts' });
    e.parts.forEach((p, i) => {
      const gap = i > 0 ? (Date.parse(p.from) - Date.parse(e.parts[i - 1].to)) / 1000 : 0;
      const row = el('li', {},
        el('button', { className: 'hit', title: 'Go to the start of this part', onclick: () => on.goAt(Date.parse(p.from) + 1000) },
          el('i', { className: 'sw', style: `--c:${this.colour.get(p.track)}` }), el('span', {}, el('b', { textContent: p.track }), p.part ? ` piece ${p.part + 1}` : ''),
          el('small', { textContent: `${clock(Date.parse(p.from))}–${clock(Date.parse(p.to))} · ${num(p.hits)} detections` + (i > 0 ? ` · ${gap > 0 ? lasted(gap) + ' later' : 'overlaps'}` : '') },
            i > 0 ? el('span', { className: p.prob < .9 ? 'doubt' : '', textContent: ` · follows: ${Math.round(p.prob * 100)}%` }) : '')),
        el('button', { className: 'field small', textContent: 'Track', title: 'Show this track of the tracker', onclick: () => on.select('track', p.track) }));
      row.dataset.part = i;
      row.onmouseenter = () => this.light(i); row.onmouseleave = () => this.light(-1);
      parts.append(row);
    });
    wrap.append(parts);

    if (e.related.length) {
      wrap.append(el('h3', { textContent: 'Other entities' }));
      wrap.append(el('div', { className: 'links' }, ...e.related.map(r => el('button', { className: 'hit', onclick: () => on.select('entity', r.entity) },
        el('b', { textContent: r.entity }), r.title ? ' ' + r.title : '', el('small', { textContent: `${r.words[0].toUpperCase() + r.words.slice(1)}, ${when(r.at)}${r.status && r.status !== 'open' ? ` · now ${r.status}` : ''}` })))));
    }

    wrap.append(el('h3', { textContent: `Versions: ${e.versions}` }));
    const list = el('ol', { className: 'versions' });
    for (const h of e.history) {
      const v = h.last > h.version ? `v${h.version}–${h.last}` : `v${h.version}`;
      const links = (h.links || []).map(id => el('button', { className: 'link', textContent: id, onclick: ev => { ev.stopPropagation(); on.select('entity', id); } }));
      list.append(el('li', { className: (h.shown ? 'shown ' : '') + (h.later ? 'later ' : '') + h.status },
        el('button', { className: 'hit', title: 'Go to the time it was issued', onclick: () => { on.asOf(false); on.goAt(Date.parse(h.issued) + 1); } },
          el('b', { textContent: v }), el('time', { textContent: when(h.issued) }), el('span', { textContent: h.changes.join(' · ') })), ...links));
    }
    wrap.append(list);
    // The version shown is in view in its list.
    requestAnimationFrame(() => { const row = list.querySelector('.shown'); if (row) list.scrollTop = row.offsetTop - list.offsetTop - 40; });
    return wrap;
  }
}

// Strip is the time line of an entity: its parts, and when its files were measured.
class Strip {
  constructor(e, colour, on, light) {
    this.on = on;
    // Up to when the version shown was issued: the selected time is near.
    const first = Date.parse(e.first), last = Math.max(Date.parse(e.last), Math.min(Date.parse(e.issued), Date.parse(e.last) + 3600e3));
    const pad = Math.max(60e3, (last - first) * .03);
    this.lo = first - pad; this.hi = Math.max(last + pad, this.lo + 600e3);
    const W = 340, left = 64, right = 8, rowH = 16;
    this.W = W; this.left = left; this.right = right;
    const x = t => left + (t - this.lo) / (this.hi - this.lo) * (W - left - right);
    this.x = x;
    // Parts that overlap in time go on lanes of their own.
    const lanes = [];
    const laneOf = e.parts.map(p => {
      const a = Date.parse(p.from), b = Date.parse(p.to);
      let k = lanes.findIndex(end => end < a);
      if (k < 0) { k = lanes.length; lanes.push(b); } else lanes[k] = b;
      return k;
    });
    const nLanes = Math.max(1, lanes.length);
    const rows = [['Tracks', nLanes * 14 + 4], ...[['mti', 'Radar'], ['self_reports', 'Reports'], ['classification', 'In images'], ['signals', 'Signals']]
      .filter(([f]) => e.counts[f] || f === 'mti').map(([f, n]) => [n, rowH, f])];
    let y = 4;
    const H = rows.reduce((s, r) => s + r[1], 0) + 26;
    const g = svg('svg', { viewBox: `0 0 ${W} ${H}`, class: 'strip', role: 'img', 'aria-label': 'Its parts and files over time. Click to go to a time.' });
    this.node = el('div', { className: 'strip-box' }, g);
    for (const [name, h, feed] of rows) {
      g.append(svg('text', { x: 0, y: y + h / 2 + 4 }, name));
      g.append(svg('line', { x1: left, x2: W - right, y1: y + h - 2, y2: y + h - 2, class: 'grid' }));
      if (name === 'Tracks') {
        e.parts.forEach((p, i) => {
          const a = x(Date.parse(p.from)), b = Math.max(a + 2, x(Date.parse(p.to))), yy = y + laneOf[i] * 14;
          if (i > 0) {
            const q = e.parts[i - 1], qa = x(Date.parse(q.to)), qy = y + laneOf[i - 1] * 14 + 5;
            if (a > qa + 1) g.append(svg('line', { x1: qa, x2: a, y1: qy, y2: yy + 5, class: 'gap' }));
          }
          const bar = svg('rect', { x: a, y: yy, width: b - a, height: 10, rx: 2, fill: colour.get(p.track), 'data-part': i, class: 'bar' },
            svg('title', {}, `${p.track}: ${clock(Date.parse(p.from))}–${clock(Date.parse(p.to))}, ${p.hits} detections${i ? `, ${Math.round(p.prob * 100)}% that it follows the one before` : ''}`));
          bar.addEventListener('mouseenter', () => light(i)); bar.addEventListener('mouseleave', () => light(-1));
          g.append(bar);
          if (b - a > p.track.length * 6 + 6) g.append(svg('text', { x: a + 3, y: yy + 8.5, class: 'on-bar' }, p.track));
        });
      } else {
        // One tick for each pixel that holds something, so that thousands stay light.
        const times = feed === 'mti' ? e.radar : feed === 'self_reports' ? e.reports : e.files.filter(f => f.feed === feed || feed === 'classification' && f.feed === 'imagery').map(f => f.t);
        const cols = new Set(times.map(t => Math.round(x(t) * 2) / 2));
        let d = '';
        for (const c of cols) d += `M${c} ${y + 2}V${y + h - 4}`;
        g.append(svg('path', { d, stroke: FEED[feed][1], 'stroke-width': 1, opacity: .9 }));
        if (feed !== 'mti' && feed !== 'self_reports') {
          for (const f of e.files.filter(f => f.feed === feed)) {
            const c = svg('circle', { cx: x(f.t), cy: y + h / 2 - 1, r: 3.5, fill: FEED[f.feed][1], class: 'file' }, svg('title', {}, `${FEED[f.feed][0].replace(/s$/, '')} ${clock(f.t)}: open it`));
            c.addEventListener('click', ev => { ev.stopPropagation(); on.goAt(f.t + 1000); on.open(f.id); });
            g.append(c);
          }
        }
      }
      y += h;
    }
    // Time axis.
    const span = this.hi - this.lo, steps = [60e3, 300e3, 600e3, 1800e3, 3600e3, 3 * 3600e3, 6 * 3600e3, 12 * 3600e3, 86400e3];
    const step = steps.find(s => span / s <= 5) || 86400e3;
    for (let t = Math.ceil(this.lo / step) * step; t <= this.hi; t += step) {
      g.append(svg('line', { x1: x(t), x2: x(t), y1: y, y2: y + 4, class: 'grid' }));
      const at = x(t), anchor = at > W - 18 ? 'end' : at < left + 14 ? 'start' : 'middle';
      g.append(svg('text', { x: at, y: y + 15, 'text-anchor': anchor }, new Date(t).toISOString().slice(11, 16)));
    }
    this.now = svg('line', { y1: 0, y2: y + 2, class: 'now' });
    g.append(this.now);
    this.y = y;
    const pick = ev => {
      const b = g.getBoundingClientRect(), px = (ev.clientX - b.left) / b.width * W;
      if (px < left - 4) return;
      on.goAt(Math.round(this.lo + (px - left) / (W - left - right) * (this.hi - this.lo)));
    };
    g.addEventListener('click', ev => { if (!ev.target.classList.contains('file')) pick(ev); });
  }
  move(t) {
    const show = t >= this.lo && t <= this.hi;
    this.now.style.display = show ? '' : 'none';
    if (show) { const x = this.x(t); this.now.setAttribute('x1', x); this.now.setAttribute('x2', x); }
  }
}
