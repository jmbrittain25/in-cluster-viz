// Small helpers that several parts of the page share.
const NS = 'http://www.w3.org/2000/svg';
export const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids.filter(k => k != null)); return e; };
export const svg = (tag, attrs = {}, ...kids) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); e.append(...kids.filter(k => k != null)); return e; };
export const num = n => n >= 1e9 ? (n / 1e9).toFixed(2) + ' billion' : n >= 1e6 ? (n / 1e6).toFixed(1) + ' million' : n.toLocaleString('en-US');
export const clock = t => new Date(t).toISOString().slice(11, 19);
export const stamp = t => new Date(t).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' }) + ' ' + clock(t);
export const KIND = { ground: 'var(--ground)', maritime: 'var(--maritime)', air: 'var(--air)' };
export const FEED = {
  mti: ['Radar detections', '#6aabf1'], signals: ['Signals', 'var(--signal)'], imagery: ['Images', 'var(--image)'],
  classification: ['Objects in images', '#d08be8'], self_reports: ['Self reports', '#f0986a'],
};
// ticks gives round values between two numbers, about n of them.
export function ticks(lo, hi, n = 5) {
  const raw = (hi - lo) / n, p = 10 ** Math.floor(Math.log10(raw)), step = [1, 2, 5, 10].map(k => k * p).find(s => s >= raw);
  const out = [];
  for (let v = Math.ceil(lo / step - 1e-9) * step; v <= hi + step * 1e-9; v += step) out.push(+v.toFixed(10));
  return out;
}
// lasted puts seconds in words.
export const lasted = s => s < 1 ? '<1 s' : s < 90 ? Math.round(s) + ' s' : s < 5400 ? Math.round(s / 60) + ' min' : s < 172800 ? (s / 3600).toFixed(1).replace('.0', '') + ' h' : (s / 86400).toFixed(1) + ' days';
