// Floating windows: several can be open, each can be moved by its title bar,
// also with the arrow keys. On a small screen they lie at the bottom, one over
// the other.
import { el } from './kit.js';

export class Windows {
  constructor(box, front) { this.box = box; this.front = front; this.list = []; } // the last one is in front

  open(id, title, near, beside = 0) { // beside is the room to leave on the right
    const old = this.list.find(w => w.id === id);
    if (old) { this.raise(old); return null; }
    if (this.list.length >= 8) this.close(this.list[0]);
    const body = el('div', { className: 'win-body' });
    const head = el('div', { className: 'win-head', tabIndex: 0, title: 'Drag to move, or use the arrow keys' }, el('h2', { textContent: title }));
    const shut = el('button', { className: 'close', ariaLabel: 'Close', textContent: '×' });
    const node = el('section', { className: 'win' }, head, shut, body);
    node.setAttribute('role', 'dialog'); node.setAttribute('aria-label', title);
    const w = { id, node, body, head, title: t => { head.firstChild.textContent = t; node.setAttribute('aria-label', t); } };
    shut.onclick = () => this.close(w);
    node.addEventListener('pointerdown', () => this.raise(w));
    node.addEventListener('focusin', () => this.raise(w));
    head.onpointerdown = e => {
      if (e.button) return;
      head.setPointerCapture(e.pointerId);
      const dx = e.clientX - node.offsetLeft, dy = e.clientY - node.offsetTop;
      head.onpointermove = m => this.place(w, m.clientX - dx, m.clientY - dy);
      head.onpointerup = head.onpointercancel = () => head.onpointermove = null;
    };
    head.onkeydown = e => {
      const d = { ArrowLeft: [-20, 0], ArrowRight: [20, 0], ArrowUp: [0, -20], ArrowDown: [0, 20] }[e.key];
      if (d) { e.preventDefault(); e.stopPropagation(); this.place(w, node.offsetLeft + d[0], node.offsetTop + d[1]); }
    };
    this.box.append(node);
    this.list.push(w);
    // Beside the click, so that what was clicked stays in sight. Without a
    // click, where no other window begins, from the right.
    const wide = this.box.clientWidth - beside, w0 = node.offsetWidth, others = this.list.slice(0, -1).map(o => o.node);
    if (near) this.place(w, near.x + 28 + w0 < wide ? near.x + 28 : near.x - 28 - w0, near.y - 120);
    else {
      const free = (x, y) => !others.some(o => Math.abs(o.offsetLeft - x) < 24 && Math.abs(o.offsetTop - y) < 24);
      let x = wide - w0 - 12, y = 56;
      while (!free(x, y)) { x -= w0 + 12; if (x < 0) { x = wide - w0 - 12 - (y - 28); y += 28; } if (y > 300) break; }
      this.place(w, x, y);
    }
    this.raise(w);
    return w;
  }
  place(w, x, y) {
    const n = w.node;
    n.style.left = Math.max(0, Math.min(this.box.clientWidth - n.offsetWidth - 8, x)) + 'px';
    n.style.top = Math.max(50, Math.min(this.box.clientHeight - 60, y)) + 'px';
    n.style.maxHeight = Math.max(160, this.box.clientHeight - n.offsetTop - 8) + 'px';
  }
  // fit moves a window up once its content is there and does not have the room.
  fit(w) {
    const n = w.node;
    n.style.maxHeight = this.box.clientHeight - 64 + 'px';
    this.place(w, n.offsetLeft, Math.min(n.offsetTop, this.box.clientHeight - n.offsetHeight - 8));
  }
  raise(w) {
    if (this.list.at(-1) === w && w.node.style.zIndex) return;
    this.list = this.list.filter(o => o !== w).concat(w);
    this.list.forEach((o, i) => { o.node.style.zIndex = i + 1; o.node.classList.toggle('front', o === w); });
    this.front(w.id);
  }
  close(w = this.list.at(-1)) {
    if (!w) return false;
    w.node.remove();
    this.list = this.list.filter(o => o !== w);
    const next = this.list.at(-1);
    if (next) { next.node.style.zIndex = ''; this.raise(next); } else this.front('');
    return true;
  }
}
