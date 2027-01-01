// Windows that explain one file each: a measurement of any feed or a track point.
import { el, clock, stamp, lasted, KIND, FEED } from './kit.js';
import { Windows } from './windows.js';
import { Photo } from './photo.js';
import * as chart from './charts.js';
import { finding, meter, offset, feedName } from './trust.js';

const button = (text, onclick, title = '') => el('button', { className: 'field', textContent: text, title, onclick });
const facts = list => { const d = el('dl'); for (const f of list || []) if (f.value) d.append(el('dt', { textContent: f.name }), el('dd', { textContent: f.value })); return d; };
const part = (title, ...kids) => el('section', { className: 'part' }, el('h3', { textContent: title }), ...kids);
const metres = v => v >= 1000 ? (v / 1000).toFixed(v >= 9950 ? 0 : 1) + ' km' : v >= 10 ? v.toFixed(0) + ' m' : v.toFixed(1) + ' m';

export class Items {
  constructor(box, on) { this.on = on; this.wins = new Windows(box, id => on.mark(id)); }
  closeAll() { while (this.wins.list.length) this.wins.close(); }
  closeTop() { return this.wins.close(); }

  async open(id, near) {
    const w = this.wins.open(id, 'Loading…', near, this.on.beside()), ds = this.on.ds();
    if (!w) return;
    w.body.append(el('p', { className: 'note', textContent: 'Reading the file from S3…' }));
    const src = `api/item/${ds}/${encodeURIComponent(id)}`;
    try {
      const q = this.on.query(), a = await (await this.on.api(`${src}?conf=${q.get('conf')}&t=${q.get('t')}${this.on.truth() ? '&truth=1' : ''}`)).json();
      a.asOf = Number(q.get('t'));
      w.title(a.title);
      w.body.replaceChildren(...this.content(a, src, ds));
      w.node.dataset.feed = a.feed;
      this.wins.fit(w);
    } catch (e) { w.title('Not available'); w.body.replaceChildren(el('p', { className: 'error', textContent: e.message })); }
  }

  content(a, src, ds) {
    const own = { mti: this.mti, signals: this.signal, imagery: this.image, classification: this.found, self_reports: this.report, tracks: this.track }[a.feed];
    const times = el('div', { className: 'times' });
    for (const [n, t, more] of [[a.feed === 'tracks' ? 'At' : 'Measured', stamp(a.collected)], [a.feed === 'tracks' ? 'Issued' : 'Arrived', stamp(a.available)], ['Delay', a.delay]]) times.append(el('div', {}, el('span', { textContent: n }), el('b', { textContent: t })));
    return [el('p', { className: 'summary', textContent: a.summary }), times, ...own.call(this, a, src, ds).filter(Boolean),
      part(a.feed === 'imagery' ? 'About the image' : 'Values', facts(a.facts)), this.source(a), this.truth(a), this.used(a), this.file(a, src)].filter(Boolean);
  }

  // source says how far what the file came from can be trusted, at the selected
  // time, and what a consistency check doubts about it.
  source(a) {
    const s = a.about;
    if (!s || !(s.feed || s.source || s.offsets || s.findings)) return null;
    const rows = (list, who) => list?.length ? [el('p', { className: 'note', textContent: who }),
      el('div', { className: 'trusts' }, ...list.flatMap(t => [el('span', { textContent: { position: 'Position', class: 'Kind and size', identity: 'Identity' }[t.claim] || t.claim, title: `from ${Math.round(t.observations)} observations` }), meter(t.trust)]))] : [];
    const offsets = (s.offsets || []).map(o => el('p', { textContent: `It places things ${offset(o.east_m, o.north_m)} off, by a check (± ${Math.round(o.sigma_m)} m). ${o.applied ? 'This is taken out before its places are used.' : 'It is not corrected.'}` }));
    const doubts = (s.findings || []).map(f => finding(f, () => this.on.select('finding', f.id, 0)));
    // A window keeps what was known when it was opened, however time goes on.
    return part('How far to trust it', el('p', { className: 'note', textContent: `As known at ${stamp(a.asOf)} UTC` }), ...doubts, ...rows(s.source, 'This source'), ...rows(s.feed, `${feedName(a.feed)} as a whole`), ...offsets,
      ...s.later ? [el('p', { className: 'note', textContent: `What is said of this source is from ${stamp(s.updated)}, after the selected time.` })] : []);
  }

  mti(a) {
    const d = a.data, col = KIND[a.kind];
    return [part('High range resolution profile', chart.profile(d.hrr, a.extent, col), el('p', { className: 'note', textContent: 'How strongly the target reflects at each distance. Its shape depends on which side the radar sees.' })),
      part('Seen from', chart.looking(d.bearing_to_radar_deg, d.grazing_deg, d.range_rate_mps, col, [a.major, a.minor, a.angle]))];
  }
  signal(a) {
    const d = a.data, p = d.parameters, col = 'var(--signal)';
    return [d.emitter_types?.length && part('What it may be', chart.bars(d.emitter_types, a.names, col)),
      p.pri_us > 0 && part('Pulses', chart.pulses(p, col)), p.scan_period_s > 0 && part('Strength over time', chart.scan(p, col))];
  }
  image(a, src, ds) {
    const photo = new Photo(src + '/picture', a.data, { open: id => this.open(id) });
    this.on.api(src + '/boxes').then(r => r.json()).then(b => photo.setBoxes(b)).catch(this.on.trouble);
    photo.toggle.hidden = true;
    return [photo.node];
  }
  found(a, src, ds) {
    const d = a.data, holder = el('div', { className: 'crop' });
    const of = `api/item/${ds}/${encodeURIComponent(d.image)}`;
    // Only the description says how large the image is.
    this.on.api(of).then(r => r.json()).then(i => {
      const photo = new Photo(of + '/picture', i.data, { open() {} });
      photo.k = 1; // until its size is known
      holder.replaceChildren(photo.node);
      photo.setBoxes([{ id: a.id, box: d.box_px, title: a.title, prob: d.confidence, kind: d.domain }], true);
      requestAnimationFrame(() => photo.lookAt(d.box_px));
    }).catch(() => holder.replaceChildren(el('p', { className: 'note', textContent: 'The image is no longer in S3.' })));
    const right = a.truth?.entities?.[0]?.right ? d.classes[0]?.name : '';
    return [holder, el('div', { className: 'actions' }, button('Open the whole image', () => this.open(d.image))), part('What it may be', chart.bars(d.classes, a.names, KIND[d.domain], right))];
  }
  report(a) {
    const d = a.data, card = el('div', { className: 'card' }), name = { AIS: 'MMSI', 'ADS-B': 'ICAO address', FLEET: 'Device' }[d.system] || 'Address';
    card.style.setProperty('--c', KIND[d.domain]);
    card.append(el('span', { className: 'sys', textContent: d.system }), el('strong', { textContent: d.name || d.callsign || d.address }),
      el('p', { textContent: [d.type, d.length_m > 0 && `${Math.round(d.length_m)} × ${Math.round(d.beam_m)} m`, d.status].filter(Boolean).join(' · ') || 'It gives no type.' }),
      facts([{ name, value: d.address }, { name: 'Callsign', value: d.callsign && d.callsign !== d.name ? d.callsign : '' }]));
    return [part('Who it says it is', card)];
  }
  track(a) {
    const d = a.data, list = el('div', { className: 'links' });
    for (const m of a.sources || []) list.append(this.link(m, m.name));
    const n = (d.sources || []).length;
    return [el('div', { className: 'actions' }, button('Select the track', () => this.on.select('track', d.id, 6))), d.classes?.length && part('What it may be', chart.bars(d.classes, a.names, KIND[a.kind])),
      part(n === 1 ? 'Made from 1 measurement' : `Made from ${n} measurements`, n ? list : el('p', { className: 'note', textContent: 'None since the last point: this is where the tracker expected it.' }))];
  }

  link(m, more) {
    const b = el('button', { className: 'hit' }, el('i', { className: 'sw', style: `--c:${FEED[m.feed]?.[1] || 'var(--soft)'}` }), `${FEED[m.feed]?.[0].replace(/s( in images)?$/, '$1') || m.feed}, ${clock(m.collected)}`, el('small', { textContent: more || '' }));
    b.onclick = () => this.open(m.id);
    return b;
  }
  used(a) {
    if (a.feed === 'tracks') return null;
    if (!a.usedBy?.length) return null;
    return part('Used by the tracker', el('div', { className: 'links' }, ...a.usedBy.slice(0, 5).map(t => {
      const b = el('button', { className: 'hit' }, `Track ${t.track}`, el('small', { textContent: `point at ${clock(t.t)}, ${t.status}` }));
      b.onclick = () => this.open(t.id);
      return b;
    })));
  }
  truth(a) {
    const t = a.truth, lies = a.about?.truth || [];
    if (!t && !lies.length) return null;
    const box = part(t?.entities.length > 1 ? 'What was really there' : t ? 'What it really was' : 'By the truth');
    box.classList.add('real');
    for (const l of lies) box.append(el('p', { className: 'lie', textContent: l }));
    if (!t) return box;
    if (t.note) box.append(el('p', { textContent: t.note }));
    for (const e of t.entities) {
      box.append(el('div', { className: 'who' }, el('strong', { textContent: e.title }), el('span', { textContent: `${e.name || ''} ${e.id}` })));
      const off = [];
      if (e.error != null) off.push(`The measured position is ${metres(e.error)} off` + (e.inside == null ? '.' : e.inside ? ', inside its uncertainty.' : ', outside its uncertainty.'));
      if (e.right != null) off.push(e.right ? 'The likeliest class is right.' : 'The likeliest class is wrong.');
      if (off.length) box.append(el('p', { textContent: off.join(' ') }));
      box.append(facts(e.facts), el('div', { className: 'actions' }, button('Follow it', () => this.on.select('truth', e.id, 0), 'Select this object on the map')));
    }
    return box;
  }
  file(a, src) {
    const raw = el('pre', { hidden: true, tabIndex: 0, ariaLabel: 'The file' });
    const show = button(a.feed === 'imagery' ? 'Show its description' : 'Show the file', () => {
      raw.hidden = !raw.hidden;
      // Long lists of numbers go on one line.
      raw.textContent ||= JSON.stringify(a.data, null, 1).replace(/\[\s+(-?[\d.e+-]+,?\s*)+\]/g, s => s.replace(/\s+/g, ' '));
      show.textContent = raw.hidden ? 'Show the file' : 'Hide the file';
    });
    const copy = button('Copy', async () => {
      try { await navigator.clipboard.writeText(a.key); } catch { const s = getSelection(); s.selectAllChildren(key); document.execCommand('copy'); s.removeAllRanges(); }
      copy.textContent = 'Copied'; setTimeout(() => copy.textContent = 'Copy', 1500);
    }, 'Copy the key');
    const key = el('code', { textContent: a.key });
    const size = a.size >= 1e6 ? (a.size / 1e6).toFixed(1) + ' MB' : Math.max(1, Math.round(a.size / 1000)) + ' kB';
    const save = el('a', { className: 'field', href: src + '/raw', textContent: `Download (${size})`, download: '' });
    const does = el('div', { className: 'actions' }, button('Go to it', () => this.on.goTo(a.lat, a.lon, a.feed === 'classification' ? 15 : a.feed === 'imagery' ? 12 : 9)),
      button('Go to its time', () => this.on.goAt(Date.parse(this.on.query().get('by') === 'arrival' ? a.available : a.collected) + 1000), 'Set the map to the moment of this measurement'));
    return part('File in S3', el('div', { className: 'key-row' }, key, copy), el('div', { className: 'actions' }, show, save), raw, does);
  }

  // history adds what a selected track or true object was measured by.
  async history(box, kind, id) {
    try {
      const h = await (await this.on.api(`api/history/${this.on.ds()}?${this.on.query()}`)).json();
      if (!h.items.length) return void box.append(el('p', { className: 'note', textContent: kind === 'truth' ? 'No sensor has measured it in the last 24 hours, as far as is known by now.' : 'It has no measurements that are known here.' }));
      const now = +this.on.query().get('t');
      const part = el('div', { className: 'history' }, el('h3', { textContent: kind === 'truth' ? 'When it was measured' : 'Its measurements' }), chart.timeline(h.items, now, FEED, i => this.open(i)));
      const list = el('div', { className: 'links' });
      if (h.points?.length) { const p = h.points[0], b = el('button', { className: 'hit' }, 'Newest track point', el('small', { textContent: `${clock(p.t)}, ${p.status}, ${p.hits} measurements so far` })); b.onclick = () => this.open(p.id); list.append(b); }
      const newest = [...h.items].sort((a, b) => Date.parse(b.collected) - Date.parse(a.collected));
      for (const m of newest.slice(0, 6)) list.append(this.link(m, `arrived ${lasted((Date.parse(m.available) - Date.parse(m.collected)) / 1000)} later`));
      part.append(list); box.append(part);
    } catch (e) { if (e.name !== 'AbortError') console.error(e); }
  }
}
