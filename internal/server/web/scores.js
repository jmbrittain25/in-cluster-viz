// Tracker scores: how the tracks compare with the truth over the recording.
const KINDS = [['ground', 'Ground', 'var(--ground)'], ['maritime', 'Maritime', 'var(--maritime)'], ['air', 'Air', 'var(--air)']];
const NS = 'http://www.w3.org/2000/svg';
const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids); return e; };
const svg = (tag, attrs = {}, text) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); if (text != null) e.textContent = text; return e; };
const metres = v => v >= 9950 ? (v / 1000).toFixed(0) + ' km' : v >= 1000 ? (v / 1000).toFixed(1) + ' km' : v.toFixed(0) + ' m';
const speed = v => v.toFixed(1) + ' m/s';
const pct = v => (v * 100).toFixed(1) + '%';
const clock = t => new Date(t).toISOString().slice(11, 16);
const sum = (a, f) => a.reduce((s, x) => s + f(x), 0);

const FAULTS = [
  ['error', 'Furthest from the truth', metres],
  ['switch', 'Changed tracks most often', v => v + (v === 1 ? ' switch' : ' switches')],
  ['missed', 'Objects longest without a track', v => v + (v === 1 ? ' check' : ' checks')],
  ['false', 'Tracks longest without an object', v => v + (v === 1 ? ' check' : ' checks')]];

// The figures at the top, for one dataset.
function totals(rows) {
  const now = rows.filter(r => r.lead === 0), truth = sum(now, r => r.truth), matched = sum(now, r => r.matched) || 1;
  const at = now.map(r => Date.parse(r.t)), hours = (Math.max(...at) - Math.min(...at)) / 3600e3 || 1 / 6;
  return {
    error: sum(now, r => r.median * r.matched) / matched, inside: sum(now, r => r.inside95 * r.matched) / matched,
    speed: sum(now, r => r.velMedian * r.matched) / (sum(now, r => r.velMedian ? r.matched : 0) || 1), missed: sum(now, r => r.missed) / (truth || 1),
    false: sum(now, r => r.false) / (sum(now, r => r.tracks) || 1), hours,
    switches: sum(now, r => r.switches) / hours / (truth / (now.length / KINDS.length) || 1),
  };
}

// show(kind, id, time) opens the map at one of the entries. others are datasets
// to compare with, and compare(name) asks for one. than is its name and scores.
export function showScores(box, rows, worst, show, others = [], compare, than, run) {
  if (!rows.length) { box.textContent = run ? 'There are no scores yet. A run is scored from its first minutes on, once both the tracks and the truth are there.' : 'This dataset has not been scored yet. Scoring runs after a recording with truth has loaded.'; return; }
  const from = rows => (k, l = 0) => rows.filter(r => r.kind === k && r.lead === l).map(r => ({ ...r, x: Date.parse(r.t) }));
  const now = rows.filter(r => r.lead === 0), of = from(rows), theirs = than && from(than.rows);
  const mine = totals(rows), other = than && totals(than.rows), hours = mine.hours;
  const tile = (key, fmt, label) => el('div', { className: 'tile' }, el('b', { textContent: fmt(mine[key]) }),
    ...other ? [el('em', { textContent: `${fmt(other[key])} in ${than.name}` })] : [], el('span', { textContent: label }));
  const moves = now.some(r => r.velMedian); // scores made before velocity was checked have none
  const tiles = el('div', { className: 'tiles' },
    tile('error', metres, 'typical position error'),
    tile('inside', pct, 'true positions inside the 95% ellipsoid'),
    ...moves ? [tile('speed', speed, 'typical velocity error')] : [],
    tile('missed', pct, 'objects with no track'),
    tile('false', pct, 'tracks with no object'),
    tile('switches', v => v.toFixed(2), 'identity switches per object each hour'));
  const times = [...new Set(now.map(r => Date.parse(r.t)))].sort((a, b) => a - b), gap = times.length > 1 ? Math.round((times.at(-1) - times[0]) / (times.length - 1) / 60e3) : 10;
  const pick = el('select', { className: 'field', onchange: e => compare(e.target.value) },
    el('option', { value: '', textContent: 'nothing' }), ...others.map(n => el('option', { value: n, textContent: n, selected: n === than?.name })));
  const against = others.length ? [el('label', { className: 'against' }, 'Compare with ', pick)] : [];

  const legend = el('div', { className: 'legend' }, ...KINDS.map(([, n, c]) => { const i = el('i'); i.style.background = c; return el('span', {}, i, n); }),
    ...than ? [el('span', {}, el('i', { className: 'dashed' }), than.name)] : []);
  // While nothing matches there is no error to show, which is not an error of 0.
  const off = f => r => r.matched ? f(r) : null;
  // The same where every report was too old to judge its velocity.
  const moving = f => r => r.velMedian ? f(r) : null;
  // Errors grow between a track's reports, so the checks go up and down with the
  // time since the last one. The lines even that out over neighbouring checks.
  const even = pts => pts.map((p, i) => {
    if (p.y == null) return p;
    const beside = [pts[i - 1], pts[i + 1]].filter(q => q && q.y != null);
    return beside.length ? { x: p.x, y: p.y / 2 + sum(beside, q => q.y) / beside.length / 2 } : p;
  });
  const lines = f => KINDS.flatMap(([k, name, color]) => [{ name, color, pts: even(of(k).map(r => ({ x: r.x, y: f(r) }))) },
    ...than ? [{ name: `${name} in ${than.name}`, color, dashed: true, pts: even(theirs(k).map(r => ({ x: r.x, y: f(r) }))) }] : []]).filter(s => s.pts.length);
  const charts = el('div', { className: 'charts' },
    chart('Position error', 'Median distance from the true position, also between reports', lines(off(r => r.median)), metres),
    chart('Honest uncertainty', 'Share of true positions inside the 95% ellipsoid. Well under 95% means overconfident', lines(off(r => r.inside95)), pct, { min: 'fit', ref: .95 }),
    ...moves ? [chart('Velocity error', 'Median difference from the true velocity', lines(moving(r => r.velMedian)), speed),
      chart('Honest velocity uncertainty', 'Share of true velocities inside the 95% ellipsoid of the velocity covariance', lines(moving(r => r.velInside95)), pct, { min: 'fit', ref: .95 })] : [],
    chart('Missed objects', run ? 'Share of objects seen in the last 30 minutes that have no track within 5 km' : 'Share of objects with no track within 20 km', lines(r => r.missed / Math.max(1, r.truth)), pct),
    chart('False tracks', 'Share of tracks that match no object', lines(r => r.false / Math.max(1, r.tracks)), pct));

  const leads = [...new Set(rows.map(r => r.lead))].sort((a, b) => a - b);
  const head = el('tr', {}, el('th', { textContent: 'Looking ahead' }), ...KINDS.flatMap(([, n]) => [el('th', { textContent: n + ' error' }), el('th', { textContent: 'inside 95%' })]));
  const body = leads.map(l => el('tr', {}, el('td', { textContent: l ? l + ' min' : 'At the time' }), ...KINDS.flatMap(([k]) => {
    const mean = (of, f, fmt) => { const r = of(k, l), n = sum(r, x => x.matched); return n ? fmt(sum(r, x => f(x) * x.matched) / n) : '–'; };
    return [[x => x.median, metres], [x => x.inside95, pct]].map(([f, fmt]) =>
      el('td', { textContent: mean(of, f, fmt) }, ...than ? [el('em', { textContent: mean(theirs, f, fmt) })] : []));
  })));
  const table = el('table', {}, el('thead', {}, head), el('tbody', {}, ...body));

  const all = el('details', {}, el('summary', { textContent: 'Every scored moment as a table' }), el('div', { className: 'scroll' }, el('table', {},
    el('thead', {}, el('tr', {}, ...['Time (UTC)', 'Type', 'Objects', 'Tracks', 'Missed', 'False', 'Switches', 'Median error', '95% of errors under', 'Inside 95%', 'Velocity error', 'Velocity inside 95%'].map(t => el('th', { textContent: t })))),
    el('tbody', {}, ...now.sort((a, b) => a.t < b.t ? -1 : 1).map(r => el('tr', {}, ...[r.t.slice(0, 16).replace('T', ' '), r.kind, r.truth, r.tracks, r.missed, r.false, r.switches, ...r.matched ? [metres(r.median), metres(r.p95), pct(r.inside95)] : ['–', '–', '–'], ...r.velMedian ? [speed(r.velMedian), pct(r.velInside95)] : ['–', '–']].map(v => el('td', { textContent: v }))))))));
  const bad = el('div', { className: 'faults' }, ...FAULTS.map(([fault, title, fmt]) => {
    const of = worst.filter(w => w.fault === fault), kind = fault === 'error' || fault === 'false' ? 'track' : 'truth';
    return el('div', {}, el('h4', { textContent: title }), ...of.map(w => el('button', { type: 'button', title: 'Show it on the map', onclick: () => show(kind, w.id, Date.parse(w.t)) },
      el('b', { textContent: w.id }), el('span', { textContent: fmt(w.value) }), el('span', { textContent: (rows.length && hours > 24 ? w.t.slice(8, 10) + ' ' : '') + w.t.slice(11, 16) }))),
      ...of.length ? [] : [el('p', { textContent: 'None' })]);
  }));
  const how = run ? [el('p', { className: 'note', textContent: 'How this is counted: an object counts as missed only if some sensor had measured it, and the file had arrived, in the last 30 minutes. Objects that nothing has measured for 6 hours are left out, and so are tracks that match an object of another type. A track matches the nearest object within 5 km, by what the tracker had written at that moment. Tracks it has given up do not count, and one that by its own ellipse may be more than 5 km off is not called false. Velocities are compared for reports up to 20 seconds old. Scores lag behind the map, since the truth is saved about once a minute.' })] : [];
  box.replaceChildren(...how, ...against, tiles, legend, charts, el('h3', { textContent: 'Where it went wrong' }), el('p', { textContent: `The tracker is checked about every ${gap === 1 ? 'minute' : gap + ' minutes'}, and the charts even out neighbouring checks. Pick a name to see that moment on the map, with the truth.` }), bad, el('h3', { textContent: 'How projections hold up' }), el('div', { className: 'wide' }, table), all);
}

// chart draws lines over time, with a readout for the time under the pointer.
// With opt.hold a line that has no point at that time gives its last one.
export function chart(title, note, series, fmt, opt = {}) {
  const W = opt.width || 480, H = opt.height || 170, m = { l: 46, r: 10, t: 10, b: 22 };
  const xs = series.flatMap(s => s.pts.map(p => p.x)), ys = series.flatMap(s => s.pts.map(p => p.y)).filter(y => y != null);
  const x0 = Math.min(...xs), x1 = Math.max(...xs, x0 + 1);
  let lo = 0, hi = Math.max(...ys, 1e-6);
  if (opt.min === 'fit') { lo = Math.min(...ys, opt.ref); hi = 1; }
  if (opt.max != null) hi = opt.max;
  const raw = (hi - lo) / 3, mag = 10 ** Math.floor(Math.log10(raw)), step = [1, 2, 2.5, 5, 10].map(k => k * mag).find(s => s >= raw);
  lo = Math.floor(lo / step) * step; hi = Math.ceil(hi / step - 1e-9) * step;
  const X = v => m.l + (v - x0) / (x1 - x0) * (W - m.l - m.r), Y = v => H - m.b - (v - lo) / (hi - lo) * (H - m.t - m.b);
  const g = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': title });
  for (let v = lo; v <= hi + step / 2; v += step) {
    g.append(svg('line', { class: 'grid', x1: m.l, x2: W - m.r, y1: Y(v), y2: Y(v) }), svg('text', { x: m.l - 6, y: Y(v) + 4, 'text-anchor': 'end' }, fmt(v).replace('.0', '')));
  }
  const tick = [5, 10, 15, 30, 60, 120, 180, 360, 720, 1440].map(k => k * 60e3).find(k => (x1 - x0) / k <= 6) || 864e5;
  for (let v = Math.ceil(x0 / tick) * tick; v <= x1; v += tick) {
    const day = v % 864e5 === 0 && new Date(v).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' });
    g.append(svg('text', { x: Math.max(m.l + 8, Math.min(W - m.r - 14, X(v))), y: H - 5, 'text-anchor': 'middle' }, day || clock(v)));
  }
  if (opt.ref != null) g.append(svg('line', { x1: m.l, x2: W - m.r, y1: Y(opt.ref), y2: Y(opt.ref), stroke: 'var(--soft)', 'stroke-dasharray': '4 4' }));
  for (const s of series) {
    let pen = 'M';
    const d = s.pts.map(p => { if (p.y == null) { pen = 'M'; return ''; } const to = pen + X(p.x).toFixed(1) + ',' + Y(p.y).toFixed(1); pen = 'L'; return to; }).join('');
    g.append(svg('path', { d, fill: 'none', stroke: s.color, 'stroke-width': 2, 'stroke-linejoin': 'round', ...s.dashed ? { 'stroke-dasharray': '5 4', 'stroke-width': 1.5 } : {}, style: `stroke:${s.color}` }));
    if (s.pts.length < 12 && !s.dashed) for (const p of s.pts) if (p.y != null) g.append(svg('circle', { cx: X(p.x), cy: Y(p.y), r: 3, style: `fill:${s.color}` }));
  }
  const cross = svg('line', { y1: m.t, y2: H - m.b, stroke: 'var(--soft)', visibility: 'hidden' }), read = el('p', { textContent: note });
  g.append(cross);
  g.addEventListener('pointermove', e => {
    const b = g.getBoundingClientRect(), v = x0 + ((e.clientX - b.left) / b.width * W - m.l) / (W - m.l - m.r) * (x1 - x0);
    const near = xs.reduce((a, x) => Math.abs(x - v) < Math.abs(a - v) ? x : a);
    cross.setAttribute('x1', X(near)); cross.setAttribute('x2', X(near)); cross.setAttribute('visibility', 'visible');
    const at = s => opt.hold ? s.pts.findLast(p => p.x <= near) : s.pts.find(p => p.x === near);
    read.textContent = new Date(near).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' }) + ' ' + clock(near) + ' UTC: ' + series.map(s => `${s.name} ${(y => y == null ? '–' : fmt(y))(at(s)?.y)}`).join(', ');
  });
  g.addEventListener('pointerleave', () => { cross.setAttribute('visibility', 'hidden'); read.textContent = note; });
  return el('div', { className: 'chart' }, el('h4', { textContent: title }), read, g);
}
