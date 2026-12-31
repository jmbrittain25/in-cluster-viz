// The time axis: a histogram of the data, the shaded look-back and look-ahead
// spans, and the handle for the selected time. The task timeline shares it.
const css = name => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
const MIN = 60e3, HOUR = 3600e3, DAY = 86400e3;
const TICKS = [1e3, 5e3, 15e3, 30e3, MIN, 2 * MIN, 5 * MIN, 10 * MIN, 15 * MIN, 30 * MIN, HOUR, 2 * HOUR, 3 * HOUR, 6 * HOUR, 12 * HOUR, DAY];
const SNAPS = [1e3, 2e3, 5e3, 10e3, 30e3, MIN, 2 * MIN, 5 * MIN];
const pad2 = n => String(n).padStart(2, '0');
const PAD = 14;

function size(canvas, height) {
  const r = devicePixelRatio || 1, w = canvas.clientWidth;
  if (canvas.width !== Math.round(w * r) || canvas.height !== Math.round(height * r)) {
    canvas.width = Math.round(w * r); canvas.height = Math.round(height * r);
  }
  const g = canvas.getContext('2d');
  g.setTransform(r, 0, 0, r, 0, 0);
  g.clearRect(0, 0, w, height);
  return [g, w];
}

export class Slider {
  // on: {change(t, done), axis()}
  constructor(canvas, on) {
    Object.assign(this, { canvas, on, lo: 0, hi: 1, a0: 0, a1: 1, t: 0, back: 0, ahead: 0, end: 0, bins: [], step: MIN });
    canvas.addEventListener('pointerdown', e => this.down(e));
    canvas.addEventListener('pointermove', e => { this.hover = this.time(e.offsetX); if (!this.drag) this.draw(); });
    canvas.addEventListener('pointerleave', () => { this.hover = null; this.draw(); });
    canvas.addEventListener('wheel', e => { e.preventDefault(); this.wheel(e); }, { passive: false });
    new ResizeObserver(() => { this.draw(); on.axis(); }).observe(canvas);
  }
  x(t) { return PAD + (t - this.a0) / (this.a1 - this.a0) * (this.canvas.clientWidth - 2 * PAD); }
  time(x) { return this.a0 + (x - PAD) / (this.canvas.clientWidth - 2 * PAD) * (this.a1 - this.a0); }
  // snap keeps to round times, so that users share the server's pictures.
  snap(t) {
    const px = (this.a1 - this.a0) / Math.max(1, this.canvas.clientWidth);
    const s = SNAPS.find(s => s >= px) || 10 * MIN;
    return Math.round(t / s) * s;
  }
  clamp(t) { return Math.max(this.lo, Math.min(this.hi, t)); }
  range(lo, hi, end) {
    const whole = this.a0 <= this.lo && this.a1 >= this.hi || !this.lo;
    this.lo = lo; this.hi = hi; this.end = end;
    if (whole) this.fit();
  }
  fit() { this.a0 = this.lo; this.a1 = Math.max(this.hi, this.lo + MIN); this.draw(); this.on.axis(); }
  show(a0, a1) {
    const w = Math.min(Math.max(a1 - a0, 2 * MIN), this.hi - this.lo);
    a0 = Math.max(this.lo, Math.min(a0, this.hi - w));
    this.a0 = a0; this.a1 = a0 + w; this.draw(); this.on.axis();
  }
  wheel(e) {
    const w = this.a1 - this.a0;
    if (Math.abs(e.deltaX) > Math.abs(e.deltaY) || e.shiftKey) {
      const d = (e.deltaX || e.deltaY) / this.canvas.clientWidth * w;
      return this.show(this.a0 + d, this.a1 + d);
    }
    const k = Math.exp(Math.max(-60, Math.min(60, e.deltaY)) * 0.004), at = this.time(e.offsetX);
    this.show(at - (at - this.a0) * k, at + (this.a1 - at) * k);
  }
  down(e) {
    if (e.button > 1) return;
    e.preventDefault();
    this.canvas.focus({ preventScroll: true });
    this.canvas.setPointerCapture(e.pointerId);
    const pan = e.button === 1 || e.shiftKey, x0 = e.offsetX, a0 = this.a0, a1 = this.a1;
    this.drag = true;
    const move = e => {
      if (pan) {
        const d = (x0 - e.offsetX) / (this.canvas.clientWidth - 2 * PAD) * (a1 - a0);
        this.show(a0 + d, a1 + d);
      } else this.set(this.time(e.offsetX), false);
    };
    const up = () => {
      this.drag = false;
      this.canvas.removeEventListener('pointermove', move);
      this.canvas.removeEventListener('pointerup', up);
      this.canvas.removeEventListener('pointercancel', up);
      if (!pan) this.on.change(this.t, true);
    };
    this.canvas.addEventListener('pointermove', move);
    this.canvas.addEventListener('pointerup', up);
    this.canvas.addEventListener('pointercancel', up);
    move(e);
  }
  set(t, done) {
    t = this.clamp(this.snap(t));
    if (t === this.t && !done) return;
    this.t = t; this.draw(); this.on.change(t, done);
  }
  nudge(px) { this.set(this.t + px * (this.a1 - this.a0) / this.canvas.clientWidth, false); }
  draw() {
    const H = 62, [g, w] = size(this.canvas, H), base = 42, top = 8;
    if (w < 50) return;
    const ink = css('--ink'), soft = css('--soft'), line = css('--line');
    const back = this.x(Math.max(this.lo, this.t - this.back)), now = this.x(this.t), ahead = this.x(Math.min(this.hi, this.t + this.ahead));
    g.fillStyle = 'rgb(255 255 255 / .09)'; g.fillRect(back, top - 4, now - back, base - top + 4);
    g.fillStyle = 'rgb(255 255 255 / .04)'; g.fillRect(now, top - 4, ahead - now, base - top + 4);
    g.strokeStyle = 'rgb(255 255 255 / .35)'; g.setLineDash([3, 3]); g.beginPath();
    g.moveTo(ahead + .5, top - 4); g.lineTo(ahead + .5, base); if (this.ahead) g.stroke(); g.setLineDash([]);
    // A burst can be twenty times the usual rate. Bars that would flatten all the
    // others stop at the top, with a gap that says they go on.
    const sizes = this.bins.map(b => b.n).filter(n => n > 0).sort((a, b) => a - b);
    const max = Math.max(1, Math.min(sizes.at(-1) || 1, 3 * (sizes[sizes.length >> 1] || 1)));
    const bw = Math.max(1, this.x(this.a0 + this.step) - this.x(this.a0) - (this.a1 - this.a0 < this.step * 300 ? 1 : 0));
    for (const b of this.bins) {
      const x = this.x(b.t);
      if (x + bw < PAD || x > w - PAD) continue;
      const cut = b.n > max, h = Math.min(1, b.n / max) * (base - top - 2);
      g.fillStyle = b.t < this.t && b.t + this.step > this.t - this.back ? '#8fa0b0' : '#4b5966';
      g.fillRect(x, base - h, bw, h);
      if (cut) g.clearRect(x, base - h + 4, bw, 3);
    }
    g.fillStyle = line; g.fillRect(PAD, base, w - 2 * PAD, 1);
    if (this.end && this.end < this.a1 - 1) { // where the data stops
      const x = this.x(this.end);
      g.fillStyle = soft; g.fillRect(x, top - 4, 1, base - top + 4);
      g.font = '11px system-ui'; g.textAlign = 'left';
      if (w - x > 90 && this.a1 - this.end > 3 * MIN) g.fillText(this.live ? 'now' : 'data ends', x + 5, top + 6);
    }
    const tick = TICKS.find(s => s / (this.a1 - this.a0) * w > 74) || DAY;
    g.font = '11px system-ui'; g.fillStyle = soft; g.textAlign = 'center';
    for (let t = Math.ceil(this.a0 / tick) * tick; t <= this.a1; t += tick) {
      const x = this.x(t), d = new Date(t);
      g.fillRect(x, base, 1, 4);
      const midnight = t % DAY === 0;
      const s = midnight ? d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })
        : `${pad2(d.getUTCHours())}:${pad2(d.getUTCMinutes())}${tick < MIN ? ':' + pad2(d.getUTCSeconds()) : ''}`;
      g.fillStyle = midnight ? ink : soft;
      g.fillText(s, Math.max(20, Math.min(w - 20, x)), base + 16);
      g.fillStyle = soft;
    }
    if (this.hover != null && !this.drag) { g.fillStyle = 'rgb(255 255 255 / .3)'; g.fillRect(this.x(this.hover), top - 4, 1, base - top + 4); }
    g.fillStyle = '#fff'; g.fillRect(now - 1, top - 6, 2, base - top + 8);
    g.beginPath(); g.arc(now, base, 6, 0, 7); g.fill();
    const c = this.canvas;
    c.setAttribute('aria-valuetext', new Date(this.t).toUTCString());
    c.setAttribute('aria-valuemin', this.lo); c.setAttribute('aria-valuemax', this.hi); c.setAttribute('aria-valuenow', this.t);
  }
}

// TaskTimeline draws one bar for each task, on the slider's axis, with its name.
export class TaskTimeline {
  constructor(canvas, slider, pick) {
    Object.assign(this, { canvas, slider, tasks: [], rows: [], sel: null, onMap: () => true });
    // The canvas stays in place and shows the rows that the panel is scrolled to.
    this.panel = canvas.parentElement.parentElement;
    this.panel.addEventListener('scroll', () => this.draw());
    const find = e => this.rows.find(r => e.offsetY + this.panel.scrollTop >= r.y && e.offsetY + this.panel.scrollTop < r.y + 15 && e.offsetX >= r.left && e.offsetX <= r.right);
    canvas.addEventListener('click', e => { const r = find(e); if (r) pick(r.task); });
    canvas.addEventListener('pointermove', e => {
      const r = find(e);
      canvas.style.cursor = r ? 'pointer' : '';
      const f = t => new Date(t).toISOString().slice(11, 16);
      canvas.title = r ? `${r.task.name}, ${f(r.task.start)} to ${f(r.task.end)} UTC` : '';
    });
  }
  draw() {
    // Tasks on the map come first, then those elsewhere. A bar too short for its
    // name has it written beside it, and no other bar is put there.
    const s = this.slider, ROW = 17, right = this.canvas.clientWidth - PAD;
    const here = [], elsewhere = [], pen = this.canvas.getContext('2d');
    pen.font = '11px system-ui';
    for (const task of this.tasks) {
      let x0 = Math.max(s.x(task.start), PAD), x1 = Math.min(s.x(task.end), right);
      if (x1 < PAD || x0 > right || x1 <= x0) continue;
      x1 = Math.max(x1, x0 + 3);
      const name = task.name.replace(/ area$/, ''), wide = pen.measureText(name).width;
      const inside = x1 - x0 > wide + 10, after = !inside && x1 + 6 + wide <= right;
      const r = { task, name, x0, x1, inside, left: inside || after ? x0 : x0 - 6 - wide, right: after ? x1 + 6 + wide : x1 };
      r.text = inside ? x0 + 5 : after ? x1 + 5 : r.left;
      (task.id === this.sel || this.onMap(task) ? here : elsewhere).push(r);
    }
    let top = 6;
    const pack = rows => {
      const lanes = [];
      for (const r of rows.sort((a, b) => a.left - b.left)) {
        let i = lanes.findIndex(end => end < r.left - 6);
        if (i < 0) i = lanes.push(0) - 1;
        lanes[i] = r.right; r.y = top + i * ROW;
      }
      top += lanes.length * ROW;
    };
    pack(here);
    const heading = here.length || !elsewhere.length ? '' : 'No tasks on this part of the map. ';
    const line = elsewhere.length ? top + 13 : 0;
    if (line) { top += 20; pack(elsewhere); }
    this.rows = here.concat(elsewhere);
    const H = this.panel.clientHeight;
    this.panel.firstElementChild.style.height = Math.max(H, top + 6) + 'px';
    const from = this.panel.scrollTop;
    const [g, w] = size(this.canvas, H), col = css('--task'), now = s.x(s.t);
    g.font = '11px system-ui';
    if (!this.rows.length) { g.fillStyle = css('--soft'); g.fillText('No tasks known in this time range', PAD, 24); }
    g.translate(0, -from);
    if (line) { g.fillStyle = css('--soft'); g.fillText(`${heading}Elsewhere: ${elsewhere.length} ${elsewhere.length === 1 ? 'task' : 'tasks'}`, PAD, line); }
    for (const r of this.rows) {
      if (r.y + ROW < from || r.y > from + H) continue;
      const past = r.task.end <= s.t, next = r.task.start > s.t, sel = r.task.id === this.sel;
      g.globalAlpha = past ? .35 : 1;
      g.beginPath(); g.roundRect(r.x0 + .5, r.y + .5, Math.max(2, r.x1 - r.x0 - 1), 13, 3);
      if (!next) { g.fillStyle = 'rgb(232 177 58 / .3)'; g.fill(); }
      g.setLineDash(next ? [3, 3] : []); g.strokeStyle = sel ? '#fff' : col; g.lineWidth = sel ? 2 : 1; g.stroke(); g.setLineDash([]);
      g.globalAlpha = past ? .7 : 1; // the name of a past one can still be read
      g.fillStyle = r.inside || sel ? css('--ink') : css('--soft');
      g.fillText(r.name, r.text, r.y + 11);
    }
    g.globalAlpha = 1; g.fillStyle = 'rgb(255 255 255 / .8)'; g.fillRect(now - .5, from, 1, H);
  }
}
