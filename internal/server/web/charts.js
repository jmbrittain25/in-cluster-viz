// The drawings inside the windows of measurements.
import { el, svg, ticks, lasted } from './kit.js';

const line = (x1, y1, x2, y2, more = {}) => svg('path', { d: `M${x1} ${y1}L${x2} ${y2}`, fill: 'none', stroke: 'var(--soft)', ...more });
const text = (x, y, t, more = {}) => svg('text', { x, y, ...more }, t);

// profile draws a high range resolution profile: echo strength along the line of
// sight, over the noise, with the part that stands out.
export function profile(h, ext, col) {
  const W = 400, H = 172, L = 34, R = 6, T = 16, B = 30, p = h.profile_dbsm, n = p.length, far = n * h.bin_m;
  // Bins of noise can be very low by chance. The axis stops 12 dB under its mean.
  const lo = Math.floor((Math.min(h.noise_dbsm, Math.max(...p) - 10) - 12) / 5) * 5, hi = Math.ceil((Math.max(...p) + 3) / 5) * 5;
  const x = m => L + m / far * (W - L - R), y = v => T + (hi - Math.max(lo, Math.min(hi, v))) / (hi - lo) * (H - T - B);
  const g = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': `Range profile over ${far.toFixed(0)} metres, peak ${Math.max(...p).toFixed(1)} dBsm, noise ${h.noise_dbsm.toFixed(1)} dBsm` });
  if (ext) g.append(svg('rect', { x: x(ext.from), y: T, width: Math.max(1, x(ext.to) - x(ext.from)), height: H - T - B, fill: 'rgb(255 255 255 / .07)' }));
  for (const v of ticks(lo, hi, 4)) g.append(line(L, y(v), W - R, y(v), { class: 'grid' }), text(L - 5, y(v) + 4, v, { 'text-anchor': 'end' }));
  for (const v of ticks(0, far, 6)) g.append(text(x(v), H - B + 14, v, { 'text-anchor': v === 0 ? 'start' : 'middle' }));
  g.append(text(W - R, H - 2, 'metres along the line of sight, away from the radar', { 'text-anchor': 'end' }), text(0, 9, 'dBsm'));
  let d = '';
  p.forEach((v, i) => { d += `${i ? 'H' : 'M'}${x(i * h.bin_m).toFixed(1)}${i ? 'V' : ' '}${y(v).toFixed(1)}`; });
  d += `H${x(far)}`;
  g.append(svg('path', { d: `${d}V${H - B}H${L}Z`, fill: col, 'fill-opacity': .22 }), svg('path', { d, fill: 'none', stroke: col, 'stroke-width': 1.4, 'stroke-linejoin': 'round' }));
  g.append(line(L, y(h.noise_dbsm), W - R, y(h.noise_dbsm), { stroke: 'var(--ink)', 'stroke-dasharray': '5 4', opacity: .8 }));
  // The label of the noise goes where the profile leaves the most room above it.
  const right = !ext || ext.to + ext.from < far;
  g.append(text(right ? W - R - 2 : L + 4, y(h.noise_dbsm) + 13, 'mean noise', { 'text-anchor': right ? 'end' : 'start', class: 'strong halo' }));
  if (ext) {
    const a = x(ext.from), b = x(ext.to), m = Math.max(L + 40, Math.min(W - R - 40, (a + b) / 2));
    g.append(line(a, T - 2, b, T - 2, { stroke: 'var(--ink)' }), line(a, T - 5, a, T + 1, { stroke: 'var(--ink)' }), line(b, T - 5, b, T + 1, { stroke: 'var(--ink)' }), text(m, T - 7, ext.metres < 1 ? 'one point' : `about ${ext.metres.toFixed(0)} m`, { 'text-anchor': 'middle', class: 'strong' }));
  }
  // What lies under the pointer.
  const mark = line(0, T, 0, H - B, { stroke: 'var(--ink)', opacity: 0 }), said = text(W - R, 9, '', { 'text-anchor': 'end', class: 'strong' });
  g.append(mark, said);
  g.onpointermove = e => {
    const b = g.getBoundingClientRect(), m = ((e.clientX - b.left) / b.width * W - L) / (W - L - R) * far, i = Math.floor(m / h.bin_m);
    if (i < 0 || i >= n) return g.onpointerleave();
    mark.setAttribute('d', `M${x((i + .5) * h.bin_m)} ${T}V${H - B}`); mark.setAttribute('opacity', .5);
    said.textContent = `${((i + .5) * h.bin_m).toFixed(1)} m: ${p[i].toFixed(1)} dBsm`;
  };
  g.onpointerleave = () => { mark.setAttribute('opacity', 0); said.textContent = ''; };
  return g;
}

// looking shows from where a radar saw a target: from above, and from the side.
export function looking(bearing, grazing, rate, col, ell) {
  const g = svg('svg', { viewBox: '0 0 400 128', role: 'img', 'aria-label': `The radar lies at bearing ${bearing.toFixed(0)} degrees, ${grazing.toFixed(0)} degrees above the horizon` });
  const cx = 88, cy = 68, r = 46, rad = Math.PI / 180, s = Math.sin(bearing * rad), c = -Math.cos(bearing * rad);
  g.append(svg('circle', { cx, cy, r, fill: 'none', stroke: 'var(--line)' }), text(cx, cy - r - 4, 'N', { 'text-anchor': 'middle' }));
  g.append(line(cx, cy, cx + s * r, cy + c * r, { stroke: 'var(--soft)', 'stroke-dasharray': '3 3' }), sat(cx + s * r, cy + c * r));
  if (ell) { // its shape only: as large as fits
    const k = 24 / ell[0];
    g.append(svg('ellipse', { cx, cy, rx: Math.max(1, ell[1] * k), ry: 24, transform: `rotate(${ell[2]} ${cx} ${cy})`, fill: 'none', stroke: col, opacity: .6 }));
  }
  if (Math.abs(rate) > .05) g.append(arrow(cx, cy, cx - Math.sign(rate) * s * 30, cy - Math.sign(rate) * c * 30, col));
  g.append(svg('circle', { cx, cy, r: 3.5, fill: col }), text(cx + r + 14, 22, 'from above'));
  const x = 258, y = 108, l = 104, gx = Math.cos(grazing * rad) * l, gy = Math.sin(grazing * rad) * l;
  const k = Math.min(1, 92 / gy);
  g.append(line(236, y, 396, y, { stroke: 'var(--line)', 'stroke-width': 2 }), line(x, y, x + gx * k, y - gy * k, { 'stroke-dasharray': '3 3' }), sat(x + gx * k, y - gy * k));
  g.append(svg('path', { d: `M${x + 26} ${y}A26 26 0 0 0 ${x + 26 * Math.cos(grazing * rad)} ${y - 26 * Math.sin(grazing * rad)}`, fill: 'none', stroke: 'var(--ink)' }), text(x + 32, y - 6, grazing.toFixed(0) + '°', { class: 'strong halo' }));
  g.append(svg('circle', { cx: x, cy: y, r: 3.5, fill: col }), text(396, 124, 'from the side', { 'text-anchor': 'end' }));
  return g;
}
const sat = (x, y) => svg('path', { d: `M${x - 7} ${y - 2}h4v4h-4zM${x + 3} ${y - 2}h4v4h-4zM${x - 2} ${y - 3}h4v6h-4z`, fill: 'var(--satellite)' });
function arrow(x0, y0, x1, y1, col) {
  const a = Math.atan2(y1 - y0, x1 - x0), p = (d, r) => `${x1 + Math.cos(a + d) * r} ${y1 + Math.sin(a + d) * r}`;
  return svg('g', {}, line(x0, y0, x1, y1, { stroke: col, 'stroke-width': 2 }), svg('path', { d: `M${x1} ${y1}L${p(2.6, 9)}L${p(-2.6, 9)}Z`, fill: col }));
}

// pulses sketches the pulses of a radar from their interval, width and pattern.
export function pulses(p, col) {
  const W = 400, H = 62, n = 9, g = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': `Pulses every ${p.pri_us} microseconds, ${p.pri_type}` });
  // Real patterns are not in the file, so these only show the kind.
  const vary = { stagger: [0, .14, -.1, .06], jitter: [.05, -.11, .13, -.03, .09, -.14, .02, -.07] }[p.pri_type] || [0];
  let t = 0;
  const x = u => 4 + u / n * (W - 8), w = Math.max(1.6, p.pulse_width_us / p.pri_us * (W - 8) / n);
  let d = `M0 40`;
  for (let i = 0; i < n; i++) { d += `H${x(t)}V14H${x(t) + w}V40`; t += 1 + vary[i % vary.length]; if (t > n - .05) break; }
  g.append(svg('path', { d: d + `H${W}`, fill: 'none', stroke: col, 'stroke-width': 1.4 }));
  const a = x(0), b = x(1 + vary[0]);
  g.append(line(a, 47, b, 47, { stroke: 'var(--ink)' }), line(a, 44, a, 50, { stroke: 'var(--ink)' }), line(b, 44, b, 50, { stroke: 'var(--ink)' }), text(a, 60, p.pri_us >= 1e4 ? `${(p.pri_us / 1000).toFixed(1)} ms` : `${p.pri_us.toFixed(1)} µs`, { class: 'strong' }));
  g.append(text(W, 60, `${{ constant: 'even pulses', stagger: 'intervals change in turn', jitter: 'intervals vary at random' }[p.pri_type] || p.pri_type}, sketched`, { 'text-anchor': 'end' }));
  return g;
}
// scan sketches how strong an emitter is over time while its beam turns.
export function scan(p, col) {
  const W = 400, H = 58, per = p.scan_period_s, g = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': `Scan: ${p.scan_type}, every ${per} seconds` });
  const beat = p.scan_type === 'sector' ? [.32, .68] : [.5];
  let d = `M0 38`;
  for (let i = 0; i <= 400; i++) {
    const u = i / 400 * 3 % 1, a = Math.max(...beat.map(b => Math.exp(-(((u - b) / .035) ** 2)) + .13 * Math.exp(-(((u - b) / .13) ** 2))));
    d += `L${i} ${(38 - a * 28).toFixed(1)}`;
  }
  const a = beat[0] / 3 * 400, b = a + 400 / 3;
  g.append(svg('path', { d, fill: 'none', stroke: col, 'stroke-width': 1.4 }), line(a, 45, b, 45, { stroke: 'var(--ink)' }), line(a, 42, a, 48, { stroke: 'var(--ink)' }), line(b, 42, b, 48, { stroke: 'var(--ink)' }),
    text(a, 57, `${per.toFixed(1)} s`, { class: 'strong' }), text(W, 57, `${{ circular: 'the beam goes round', sector: 'the beam goes to and fro' }[p.scan_type] || p.scan_type}, sketched`, { 'text-anchor': 'end' }));
  return g;
}

// bars lists guesses with their probabilities.
export function bars(list, names, col, right) {
  const box = el('div', { className: 'bars' });
  for (const g of list.slice(0, 6)) {
    const fill = el('i'); fill.style.width = Math.max(.5, g.probability * 100) + '%'; fill.style.background = col;
    box.append(el('span', { textContent: (names?.[g.name] || g.name) + (right === g.name ? ' ✓' : '') }), el('div', {}, fill), el('b', { textContent: g.probability >= .995 ? '100%' : g.probability < .01 ? '<1%' : Math.round(g.probability * 100) + '%' }));
  }
  return box;
}

// timeline shows when an object was measured, a row for each feed. A thin line
// leads from the measurement to when it arrived.
export function timeline(items, now, feeds, open) {
  const ids = Object.keys(feeds).filter(f => items.some(i => i.feed === f)), W = 268, L = 0, row = 24, H = ids.length * row + 16;
  const lo = Math.min(...items.map(i => Date.parse(i.collected))), hi = Math.max(now, lo + 60e3), x = t => L + 3 + (Math.min(hi, t) - lo) / (hi - lo) * (W - L - 6);
  const g = svg('svg', { viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': `${items.length} measurements over ${lasted((hi - lo) / 1000)}` });
  ids.forEach((f, r) => {
    const mine = items.filter(i => i.feed === f), y = r * row + 17;
    g.append(text(0, y - 7, `${feeds[f][0]}, ${mine.length}`), line(L, y, W, y, { class: 'grid' }));
    for (const i of mine) {
      const a = x(Date.parse(i.collected));
      if (mine.length < 60) g.append(line(a, y, x(Date.parse(i.available)), y, { stroke: feeds[f][1], opacity: .45 }));
      const m = svg('rect', { x: a - 1, y: y - 4, width: 2, height: 8, fill: feeds[f][1] }, svg('title', {}, new Date(i.collected).toISOString().slice(11, 19)));
      m.style.cursor = 'pointer'; m.onclick = () => open(i.id);
      g.append(m);
    }
  });
  g.append(text(0, H - 1, new Date(lo).toISOString().slice(11, 16)), text(W, H - 1, new Date(hi).toISOString().slice(11, 16), { 'text-anchor': 'end' }));
  return g;
}
