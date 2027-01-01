// The panel of what each feed delivered: files over time, and how late they came.
import { el, svg, num, clock, stamp, lasted, FEED } from './kit.js';

export class Activity {
  constructor(box, button, on) {
    Object.assign(this, { box, button, on, open: false });
    button.onclick = () => this.show(!this.open);
  }
  show(open) {
    this.open = open; this.box.hidden = !open; this.button.ariaExpanded = open; this.button.classList.toggle('on', open);
    this.last = -1e9;
    if (open) this.refresh();
  }
  async refresh() {
    if (!this.open || this.on.busy() || performance.now() - this.last < 3000) return;
    this.last = performance.now();
    try { this.draw(await (await this.on.api(`api/feeds/${this.on.ds()}?${this.on.query()}`)).json()); } catch (e) { console.error(e); }
  }
  draw(f) {
    const shut = el('button', { className: 'close', ariaLabel: 'Close', textContent: '×', onclick: () => { this.show(false); this.button.focus(); } });
    const by = this.on.by() === 'arrival' ? 'arrived' : 'were measured';
    const rows = Object.entries(FEED).map(([id, [name, col]]) => {
      const d = f.delays.find(d => d.feed === id), bins = f.bins.filter(b => b.feed === id);
      const row = el('div', { className: 'act' }, el('h3', {}, el('i', { className: 'sw', style: `--c:${col}` }), name, el('small', { textContent: d ? num(d.n) + (d.n === 1 ? ' file' : ' files') : 'none yet' })));
      // On a narrow screen each chart has its own heading.
      const cap = textContent => el('p', { className: 'cap', textContent });
      if (d) row.append(cap(`Files over time, by when they ${by}`), this.overTime(f, bins, col, name), cap('How long they took to arrive'), this.delays(d, col, name));
      return row;
    });
    this.box.replaceChildren(shut, el('h2', { textContent: 'Feed activity' }),
      el('div', { className: 'act heads' }, el('span'), el('p', { textContent: `Files over time, by when they ${by}` }), el('p', { textContent: 'How long they took to arrive' })), ...rows);
  }
  overTime(f, bins, col, name) {
    const W = 330, H = 44, lo = Date.parse(f.from), hi = Math.max(Date.parse(f.to), lo + 60e3), max = Math.max(1, ...bins.map(b => b.n));
    const x = t => 2 + (t - lo) / (hi - lo) * (W - 4), w = Math.max(1, x(lo + f.step * 1000) - x(lo) - (f.step * 1000 / (hi - lo) * W > 4 ? 1 : 0));
    const g = svg('svg', { viewBox: `0 0 ${W} ${H + 14}`, role: 'img', 'aria-label': `${name} over time, at most ${max} in ${lasted(f.step)}` });
    for (const b of bins) {
      const h = Math.max(1.5, b.n / max * (H - 12));
      g.append(svg('rect', { x: Math.max(2, x(Date.parse(b.t))), y: H - h, width: w, height: h, fill: col }, svg('title', {}, `${num(b.n)} in ${lasted(f.step)} from ${stamp(b.t).slice(0, -3)} UTC`)));
    }
    g.append(svg('path', { d: `M0 ${H}H${W}`, stroke: 'var(--line)' }), svg('text', { x: 0, y: 8 }, `up to ${num(max)} in ${lasted(f.step)}`),
      svg('text', { x: 0, y: H + 12 }, clock(lo).slice(0, 5)), svg('text', { x: W, y: H + 12, 'text-anchor': 'end' }, clock(hi).slice(0, 5)));
    return g;
  }
  // Delays go from seconds to days, so the axis is one of powers of ten.
  delays(d, col, name) {
    const W = 250, H = 44, n = 24, max = Math.max(1, ...d.bins), x = i => 2 + i / n * (W - 4);
    const g = svg('svg', { class: 'delays', viewBox: `0 0 ${W} ${H + 14}`, role: 'img', 'aria-label': `Delay of ${name}: half came within ${lasted(d.p50)}, nine in ten within ${lasted(d.p90)}` });
    d.bins.forEach((c, i) => {
      if (!c || i > n) return;
      const h = Math.max(1.5, c / max * (H - 12));
      g.append(svg('rect', { x: x(i), y: H - h, width: x(1) - x(0) - 1, height: h, fill: col }, svg('title', {}, `${num(c)} took ${lasted(10 ** (i / 4))} to ${lasted(10 ** ((i + 1) / 4))}`)));
    });
    const mid = x(Math.max(0, Math.log10(Math.max(1, d.p50)) * 4));
    g.append(svg('path', { d: `M0 ${H}H${W}`, stroke: 'var(--line)' }), svg('path', { d: `M${mid} 10V${H}`, stroke: 'var(--ink)', 'stroke-dasharray': '2 2' }),
      svg('text', { x: mid > W - 90 ? mid - 4 : mid + 4, y: 8, 'text-anchor': mid > W - 90 ? 'end' : 'start', class: 'strong' }, `half within ${lasted(d.p50)}`));
    for (const [s, t] of [[1, '1 s'], [60, '1 min'], [3600, '1 h'], [86400, '1 day']]) g.append(svg('text', { x: x(Math.log10(s) * 4), y: H + 12, 'text-anchor': s === 1 ? 'start' : 'middle' }, t));
    return g;
  }
}
