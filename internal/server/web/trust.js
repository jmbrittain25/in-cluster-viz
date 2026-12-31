// The Trust window: what consistency checks have found, and how far they trust
// each feed and each source of it, as of the selected time.
import { el, svg, num, stamp, FEED } from './kit.js';
import { chart } from './scores.js';

const CLAIMS = [['position', 'Position', 'where things are'], ['class', 'Kind and size', 'what things are'], ['identity', 'Identity', 'who they are']];
export const KINDS = {
  false_position: 'False position', copied_id: 'Copied address', id_change: 'Changed address',
  false_type: 'False type', offset: 'Sensor offset', overconfident: 'Overconfident classifier',
};
export const feedName = f => FEED[f]?.[0] || f;
export const percent = v => Math.round(v * 100) + '%';
const VERDICT = { right: 'Right', partly: 'Partly right', wrong: 'Wrong', unknown: 'Cannot be told' };

// The sign of a warning, as on the map.
export const sign = () => svg('svg', { viewBox: '0 0 12 12', class: 'sign', 'aria-hidden': 'true' },
  svg('path', { d: 'M6 .8 11.6 11H.4z', fill: 'var(--warn)' }), svg('path', { d: 'M6 4.3v3.2', stroke: '#10161d', 'stroke-width': 1.5 }), svg('circle', { cx: 6, cy: 9.2, r: .85, fill: '#10161d' }));

// meter shows a trust from 0 to 1 as a bar with its number. The colour adds to
// the number, it does not stand alone.
export function meter(v) {
  const bar = el('i'); bar.style.width = Math.max(2, v * 100) + '%';
  bar.style.background = v >= .8 ? 'var(--good)' : v >= .5 ? 'var(--warn)' : 'var(--bad)';
  return el('span', { className: 'meter' }, el('span', {}, bar), el('b', { textContent: percent(v) }));
}

export const verdict = f => f.verdict ? el('span', { className: 'verdict ' + f.verdict, textContent: VERDICT[f.verdict] || f.verdict, title: f.why || '' }) : null;

// finding is one of them as a button, the same wherever it shows.
export function finding(f, open) {
  const b = el('button', { className: 'finding' + (f.withdrawn ? ' withdrawn' : '') },
    sign(),
    el('span', { className: 'what' },
      el('strong', { textContent: f.title }),
      f.withdrawn ? el('span', { className: 'tag', textContent: 'withdrawn' }) : null,
      verdict(f),
      el('small', { textContent: f.detail }),
      el('small', { textContent: `${feedName(f.feed)} · ${percent(f.probability)} sure · ${stamp(f.issued)}${f.version > 1 ? ', changed' : ''}` }),
      f.why ? el('small', { className: 'why', textContent: 'By the truth: ' + f.why }) : null));
  b.onclick = () => open(f);
  return b;
}

// spark draws how the trust in one source went, from 0 at the foot to 1.
function spark(history) {
  const xs = history.map(p => Date.parse(p.t)), x0 = xs[0], x1 = Math.max(xs.at(-1), x0 + 1);
  const d = history.map((p, i) => (i ? 'L' : 'M') + (1 + (xs[i] - x0) / (x1 - x0) * 62).toFixed(1) + ',' + (15 - p.trust * 14).toFixed(1)).join('');
  const s = svg('svg', { class: 'spark', viewBox: '0 0 64 16', role: 'img', 'aria-label': `Trust since ${stamp(history[0].t)}, from ${percent(history[0].trust)} to ${percent(history.at(-1).trust)}` }, svg('path', { d }));
  s.append(svg('title', {}, `${percent(history[0].trust)} at ${stamp(history[0].t)}, ${percent(history.at(-1).trust)} at ${stamp(history.at(-1).t)}`));
  return s;
}

const table = (head, rows) => el('table', {},
  el('thead', {}, el('tr', {}, ...head.map(h => el('th', { textContent: h })))),
  el('tbody', {}, ...rows));
const cell = (...kids) => el('td', {}, ...kids);
const part = (title, note, ...kids) => el('section', {}, el('h3', { textContent: title }), note ? el('p', { className: 'note', textContent: note }) : null, ...kids);

// A row that leads somewhere on the map.
function leads(row, open) {
  row.classList.add('leads');
  row.tabIndex = 0;
  row.onclick = open;
  row.onkeydown = e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); open(); } };
  return row;
}

function feeds(d) {
  const by = new Map(d.feeds.map(t => [t.feed + ' ' + t.claim, t]));
  const names = [...new Set([...d.feeds.map(t => t.feed)])].sort((a, b) => Object.keys(FEED).indexOf(a) - Object.keys(FEED).indexOf(b));
  if (!names.length) return el('p', { className: 'note', textContent: 'Nothing has been learned about any feed by the selected time.' });
  return table(['Feed', ...CLAIMS.map(c => c[1])], names.map(f => {
    const sw = el('i', { className: 'sw' }); sw.style.background = FEED[f]?.[1] || 'var(--soft)';
    return el('tr', {}, cell(sw, ' ' + feedName(f)), ...CLAIMS.map(([claim]) => {
      const t = by.get(f + ' ' + claim);
      return t ? el('td', { title: `from ${num(Math.round(t.observations))} observations` }, meter(t.trust)) : cell('–');
    }));
  }));
}

function learned(d) {
  const charts = CLAIMS.map(([claim, title, what]) => {
    const series = [...new Set(d.history.filter(h => h.claim === claim).map(h => h.feed))].map(f => ({
      name: feedName(f), color: FEED[f]?.[1] || 'var(--soft)',
      pts: d.history.filter(h => h.claim === claim && h.feed === f).map(h => ({ x: Date.parse(h.t), y: h.trust })),
    }));
    return series.some(s => s.pts.length > 1) ? chart(title, 'Trust in ' + what, series, percent, { max: 1, hold: true, width: 320, height: 150 }) : null;
  }).filter(Boolean);
  if (!charts.length) return null;
  const used = new Set(d.history.map(h => h.feed));
  const key = el('div', { className: 'legend' }, ...Object.keys(FEED).filter(f => used.has(f)).map(f => { const i = el('i'); i.style.background = FEED[f][1]; return el('span', {}, i, feedName(f)); }));
  return part('How trust was learned', 'The trust in each feed over simulated time, up to the selected time. It starts from a prior and moves as evidence comes in.', key, el('div', { className: 'charts trust-charts' }, ...charts));
}

function sources(d, on) {
  if (!d.sources.length) return null;
  const all = d.sources.length > 12;
  const row = s => {
    const name = [s.name && s.name !== s.source ? s.name : null, s.source].filter(Boolean).join(' · ');
    const r = el('tr', {}, cell(name), cell(feedName(s.feed)), cell(CLAIMS.find(c => c[0] === s.claim)?.[1] || s.claim), cell(meter(s.trust)), cell(s.history?.length > 1 ? spark(s.history) : ''), cell(num(Math.round(s.observations))));
    return s.track || s.item || s.lon || s.lat ? leads(r, () => on.source(s)) : r;
  };
  const t = table(['Source', 'Feed', 'What it claims', 'Trust', 'Over time', 'Observations'], d.sources.slice(0, 12).map(row));
  const more = all ? el('button', { className: 'field', textContent: `Show all ${d.sources.length}` }) : null;
  if (more) more.onclick = () => { t.tBodies[0].replaceChildren(...d.sources.map(row)); more.remove(); };
  return part('Sources in doubt', 'The least trusted first. Pick one to see it on the map.', el('div', { className: 'wide' }, t), more);
}

const METRES = v => Math.abs(v) >= 9950 ? (v / 1000).toFixed(0) + ' km' : Math.abs(v) >= 1000 ? (v / 1000).toFixed(1) + ' km' : Math.round(v) + ' m';
export const offset = (east, north) => `${METRES(Math.abs(east))} ${east < 0 ? 'west' : 'east'}, ${METRES(Math.abs(north))} ${north < 0 ? 'south' : 'north'}`;

function offsets(d) {
  if (!d.offsets.length) return null;
  return part('Constant offsets', 'Sensors and providers that place things consistently off. Corrected ones have the error taken out before their places are used.',
    el('div', { className: 'wide' }, table(['Source', 'Feed', 'Offset found', 'Known to', 'Observations', 'Corrected', ...d.truth ? ['Really'] : []], d.offsets.map(o =>
      el('tr', {}, cell(o.source), cell(feedName(o.feed)), cell(offset(o.east_m, o.north_m)), cell('± ' + METRES(o.sigma_m)), cell(num(o.observations)), cell(o.applied ? 'yes' : 'no'),
        ...d.truth ? [cell(o.true && (o.true[0] || o.true[1]) ? offset(o.true[0], o.true[1]) : 'no offset')] : [])))));
}

function findings(d, on) {
  if (!d.findings.length) return part('Findings', '', el('p', { className: 'note', textContent: 'No finding had been issued by the selected time.' }));
  const list = el('div', { className: 'findings' });
  const counts = {};
  for (const f of d.findings) counts[f.kind] = (counts[f.kind] || 0) + 1;
  let kind = '', withdrawn = true;
  const show = () => {
    const of = d.findings.filter(f => (!kind || f.kind === kind) && (withdrawn || !f.withdrawn));
    list.replaceChildren(...of.map(f => finding(f, on.finding)), ...of.length ? [] : [el('p', { className: 'note', textContent: 'None of this kind.' })]);
  };
  const chips = el('div', { className: 'chips', role: 'group', ariaLabel: 'Kinds of finding' });
  const chip = (k, name, n) => {
    const b = el('button', { className: 'chip', textContent: `${name} ${n}`, ariaPressed: String(k === kind) });
    b.onclick = () => { kind = k; for (const c of chips.querySelectorAll('button')) c.ariaPressed = String(c === b); show(); };
    return b;
  };
  chips.append(chip('', 'All', d.findings.length), ...Object.keys(counts).map(k => chip(k, KINDS[k] || k, counts[k])));
  if (d.findings.some(f => f.withdrawn)) {
    const box = el('input', { type: 'checkbox', checked: true, onchange: e => { withdrawn = e.target.checked; show(); } });
    chips.append(el('label', { className: 'row' }, box, el('span', { textContent: 'with withdrawn ones' })));
  }
  show();
  const more = d.total > d.findings.length ? `The newest ${d.findings.length} of ${num(d.total)}. ` : '';
  return part('Findings', more + 'Pick one to see it on the map.', chips, list);
}

function missed(d, on) {
  const all = [...d.missed || [], ...d.unfound || []];
  if (!d.truth) return null;
  if (!all.length) return part('Not found', '', el('p', { className: 'note', textContent: 'Nothing that the simulator falsified has gone unnoticed by the selected time.' }));
  return part('Not found', 'What the simulator falsified, or offset, that no open finding names yet.', el('ul', { className: 'missed' }, ...all.map(m => {
    const b = el('button', { className: 'hit' }, el('strong', { textContent: m.title + ' ' }), m.words, ...m.from && Date.parse(m.from) > 0 ? [el('small', { textContent: 'since ' + stamp(m.from) })] : []);
    if (m.entity && m.kind !== 'offset') b.onclick = () => on.truth(m.entity); else b.disabled = true;
    return el('li', {}, b);
  })));
}

// showTrust fills the window. on has finding, source and truth, which go to one
// on the map.
export function showTrust(box, d, on) {
  const as = el('p', { className: 'note', textContent: `As known at ${stamp(d.at)} UTC, the selected time.` });
  if (!d.checked) {
    box.replaceChildren(as, el('p', { textContent: 'No consistency check has looked at this run, so there is nothing to say about how far its feeds can be trusted.' }),
      ...d.truth ? [missed(d, on)].filter(Boolean) : []);
    return;
  }
  const open = d.findings.filter(f => !f.withdrawn).length;
  const tile = (n, label) => el('div', { className: 'tile' }, el('b', { textContent: n }), el('span', { textContent: label }));
  const tiles = el('div', { className: 'tiles' }, tile(num(open), 'findings believed now'), tile(num(d.findings.length - open), 'withdrawn'),
    tile(num(new Set(d.sources.filter(s => s.trust < .5).map(s => s.feed + ' ' + s.source)).size), 'sources trusted below 50%'), tile(num(d.offsets.length), 'constant offsets found'),
    ...d.truth ? [tile(`${d.verdicts?.[0] || 0} / ${d.verdicts?.[1] || 0} / ${d.verdicts?.[2] || 0}`, 'right, partly right and wrong, by the truth'), tile(num((d.missed?.length || 0) + (d.unfound?.length || 0)), 'falsified things not found')] : []);
  const later = d.later ? el('p', { className: 'note warning', textContent: `The sources and offsets are those of the check's report of ${stamp(d.updated)}, after the selected time: nothing older is known.` }) : null;
  box.replaceChildren(...[as, tiles,
    part('How far each feed is trusted', 'The chance that what a feed says is sound, learned from how it agrees with the others. Hover for how much it rests on.', el('div', { className: 'wide' }, feeds(d))),
    learned(d), later, sources(d, on), offsets(d), findings(d, on), missed(d, on)].filter(Boolean));
}
