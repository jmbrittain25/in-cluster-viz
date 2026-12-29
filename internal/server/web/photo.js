// A raw image in a window, to zoom and pan. The server sends pieces of it no
// finer than what shows, since a whole one can be tens of megabytes.
import { el, svg, KIND } from './kit.js';

export class Photo {
  constructor(src, data, on) {
    Object.assign(this, { src, W: data.width, H: data.height, on, boxes: [], shown: true });
    this.whole = el('img', { alt: 'The image', draggable: false, src: src + '?px=1024' });
    this.piece = el('img', { alt: '', draggable: false });
    this.marks = svg('svg', { viewBox: `0 0 ${this.W} ${this.H}` });
    this.pane = el('div', { className: 'photo-pane' }, this.whole, this.piece, this.marks);
    const but = (t, label, f) => el('button', { className: 'field', textContent: t, ariaLabel: label, title: label, onclick: f });
    // North, from the corners: images lie as the satellite saw them.
    const [ul, , , ll] = data.corners, k = Math.cos(ul[1] * Math.PI / 180), up = Math.atan2((ul[0] - ll[0]) * k, ul[1] - ll[1]) * 180 / Math.PI;
    this.north = el('span', { className: 'north', title: 'North' }, svg('svg', { viewBox: '-12 -12 24 24', style: `transform:rotate(${-up}deg)` }, svg('path', { d: 'M0-9 4 6 0 3-4 6Z', fill: '#fff' })), 'N');
    this.toggle = but('Boxes', 'Show or hide what the classifier found', () => { this.shown = !this.shown; this.draw(); });
    this.node = el('div', { className: 'photo', tabIndex: 0, ariaLabel: 'Image. Drag to move, scroll to zoom.' }, this.pane, this.north,
      el('div', { className: 'photo-tools' }, but('+', 'Zoom in', () => this.zoom(1.6)), but('−', 'Zoom out', () => this.zoom(1 / 1.6)), but('Fit', 'Show the whole image', () => this.fit()), this.toggle));
    this.node.addEventListener('wheel', e => { e.preventDefault(); const b = this.node.getBoundingClientRect(); this.zoom(Math.exp(-Math.max(-80, Math.min(80, e.deltaY)) * .005), e.clientX - b.left, e.clientY - b.top); }, { passive: false });
    this.node.addEventListener('pointerdown', e => {
      if (e.button || e.target.closest('button')) return;
      const x = e.clientX, y = e.clientY, x0 = this.x, y0 = this.y; let moved = false;
      const move = m => { if (!moved && Math.hypot(m.clientX - x, m.clientY - y) < 4) return; if (!moved) { moved = true; this.node.setPointerCapture(e.pointerId); } this.x = x0 + m.clientX - x; this.y = y0 + m.clientY - y; this.draw(); };
      const up = () => { this.node.removeEventListener('pointermove', move); this.node.removeEventListener('pointerup', up); this.node.removeEventListener('pointercancel', up); };
      this.node.addEventListener('pointermove', move); this.node.addEventListener('pointerup', up); this.node.addEventListener('pointercancel', up);
    });
    this.node.addEventListener('keydown', e => {
      const d = { ArrowLeft: [60, 0], ArrowRight: [-60, 0], ArrowUp: [0, 60], ArrowDown: [0, -60] }[e.key];
      if (d) { this.x += d[0]; this.y += d[1]; this.draw(); } else if (e.key === '+' || e.key === '=') this.zoom(1.6); else if (e.key === '-') this.zoom(1 / 1.6); else return;
      e.preventDefault(); e.stopPropagation();
    });
    new ResizeObserver(() => this.k ? this.draw() : this.fit()).observe(this.node);
  }
  get least() { return Math.min(this.node.clientWidth / this.W, this.node.clientHeight / this.H); }
  fit() { this.k = this.least; this.x = (this.node.clientWidth - this.W * this.k) / 2; this.y = (this.node.clientHeight - this.H * this.k) / 2; this.draw(); }
  zoom(f, x = this.node.clientWidth / 2, y = this.node.clientHeight / 2) {
    const k = Math.max(this.least, Math.min(8, this.k * f));
    this.x = x - (x - this.x) * k / this.k; this.y = y - (y - this.y) * k / this.k; this.k = k;
    this.draw();
  }
  // lookAt shows a box of the image with some room around it.
  lookAt([l, t, r, b]) {
    this.k = Math.max(this.least, Math.min(6, .5 * Math.min(this.node.clientWidth / (r - l), this.node.clientHeight / (b - t))));
    this.x = this.node.clientWidth / 2 - (l + r) / 2 * this.k; this.y = this.node.clientHeight / 2 - (t + b) / 2 * this.k;
    this.draw();
  }
  draw() {
    const w = this.node.clientWidth, h = this.node.clientHeight, keep = (v, size, room) => size < room ? (room - size) / 2 : Math.min(0, Math.max(room - size, v));
    this.x = keep(this.x, this.W * this.k, w); this.y = keep(this.y, this.H * this.k, h);
    const p = this.pane.style;
    p.left = this.x + 'px'; p.top = this.y + 'px'; p.width = this.W * this.k + 'px'; p.height = this.H * this.k + 'px';
    this.marks.style.display = this.shown ? '' : 'none'; this.toggle.classList.toggle('on', this.shown); this.toggle.ariaPressed = this.shown;
    this.label();
    clearTimeout(this.timer); this.timer = setTimeout(() => this.sharpen(), 160);
  }
  // sharpen asks for the part in view once the whole one is too coarse for it.
  sharpen() {
    const dense = devicePixelRatio || 1;
    if (this.k * dense * Math.max(this.W, this.H) <= 1100) { this.piece.hidden = true; return; }
    const w = this.node.clientWidth, h = this.node.clientHeight, step = 128;
    const l = Math.max(0, Math.floor(-this.x / this.k / step) * step), t = Math.max(0, Math.floor(-this.y / this.k / step) * step);
    const r = Math.min(this.W, Math.ceil((w - this.x) / this.k / step) * step), b = Math.min(this.H, Math.ceil((h - this.y) / this.k / step) * step);
    const px = [512, 1024, 2048].find(n => n >= Math.min(1, this.k * dense) * Math.max(r - l, b - t)) || 2048, src = `${this.src}?px=${px}&box=${l},${t},${r},${b}`;
    if (this.asked === src && !this.piece.hidden) return;
    this.asked = src;
    const next = el('img', { alt: '', draggable: false, src });
    next.decode().then(() => {
      if (this.asked !== src) return;
      Object.assign(next.style, { left: l / this.W * 100 + '%', top: t / this.H * 100 + '%', width: (r - l) / this.W * 100 + '%', height: (b - t) / this.H * 100 + '%' });
      this.piece.replaceWith(next); this.piece = next;
    }).catch(() => {});
  }
  setBoxes(list, one) {
    this.boxes = list; this.one = one;
    this.toggle.hidden = !list.length; if (list.length && !one) this.toggle.textContent = `Boxes (${list.length})`;
    this.marks.replaceChildren(...list.map(b => {
      const [l, t, r, d] = b.box, g = svg('g', { tabindex: 0, role: 'button', 'aria-label': `${b.title}, ${Math.round(b.prob * 100)}%` }, svg('title', {}, `${b.title}, ${Math.round(b.prob * 100)}%`),
        svg('rect', { x: l, y: t, width: r - l, height: d - t, fill: 'transparent', stroke: '#0b1015', 'stroke-width': 3.5, 'vector-effect': 'non-scaling-stroke', opacity: .6 }),
        svg('rect', { x: l, y: t, width: r - l, height: d - t, fill: 'transparent', stroke: KIND[b.kind] || 'var(--ink)', 'stroke-width': 1.6, 'vector-effect': 'non-scaling-stroke' }), svg('text', { x: l, y: t }, b.title));
      if (!one) { g.style.cursor = 'pointer'; g.onclick = () => this.on.open(b.id); g.onkeydown = e => { if (e.key === 'Enter') { e.stopPropagation(); this.on.open(b.id); } }; }
      return g;
    }));
    if (this.k) this.draw();
  }
  // label names the boxes that have the room for it, the largest first.
  label() {
    const at = [], size = 11 / this.k;
    const all = [...this.marks.querySelectorAll('text')].map((t, i) => ({ t, b: this.boxes[i] })).sort((a, b) => (b.b.box[2] - b.b.box[0]) - (a.b.box[2] - a.b.box[0]));
    for (const { t, b } of all) {
      const x = b.box[0] * this.k, y = b.box[1] * this.k, w = b.title.length * 6.2, free = !this.one && (this.boxes.length < 12 || this.k > .35) && !at.some(o => x < o.x + o.w && x + w > o.x && Math.abs(y - o.y) < 14);
      t.style.display = free ? '' : 'none';
      if (free) { at.push({ x, y, w }); t.style.fontSize = size + 'px'; t.setAttribute('y', b.box[1] - 4 / this.k); t.style.strokeWidth = 3 / this.k + 'px'; }
    }
  }
}
