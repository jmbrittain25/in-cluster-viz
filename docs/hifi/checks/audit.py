"""Independent audit of one run: reads its files as a tracker would and compares them with truth/.

    python3 audit.py [run directory] [--plots DIR]        default: the volume of the running S3 server
    python3 audit.py s3://bucket/runs/name                copied to a temporary folder first, one detection in ten (needs boto3 and . ./.env.dev)

Prints one line per check. Needs numpy, scipy, pyarrow, matplotlib, tifffile, sgp4.
"""
import collections, glob, math, os, sys, tempfile
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import numpy as np, json
import matplotlib
matplotlib.use('Agg')
import matplotlib.pyplot as plt
from matplotlib.path import Path
from scipy.stats import spearmanr, chi2
from sgp4.api import Satrec
from sgp4 import omm
from auditlib import *

INK, SOFT, GRID = '#191919', '#666666', '#e4e4e4'
HUE = ['#257de0', '#f47230', '#00b894', '#f2a600', '#ee7fac', '#008a17', '#6a4ce2', '#ec4647']
plt.rcParams.update({'font.size': 9, 'axes.edgecolor': SOFT, 'axes.labelcolor': INK, 'xtick.color': SOFT, 'ytick.color': SOFT,
                     'axes.grid': True, 'grid.color': GRID, 'grid.linewidth': .6, 'axes.axisbelow': True, 'axes.spines.top': False,
                     'axes.spines.right': False, 'figure.facecolor': 'white', 'savefig.dpi': 150, 'legend.frameon': False, 'axes.titlesize': 10,
                     'axes.titlelocation': 'left'})
rows = []


def check(name, expected, found, ok):
    rows.append((name, expected, found, ok))
    print(f"{'ok  ' if ok else 'LOOK'} {name:44s} want {expected:32s} found {found}", flush=True)


def pct(a, q):
    return ' / '.join(f'{x:.3g}' for x in np.percentile(a, q)) if len(a) else 'none'


def root(arg):
    if not arg.startswith('s3://'):
        return arg
    import boto3
    from concurrent.futures import ThreadPoolExecutor
    at = os.environ.get('S3_ENDPOINT')
    bucket, prefix = arg[5:].rstrip('/').split('/', 1)
    c = boto3.client('s3', endpoint_url=at if not at or '://' in at else 'http://' + at, region_name=os.environ.get('AWS_REGION', 'us-east-1'))
    d = tempfile.mkdtemp(prefix='audit-')
    keys = [prefix + '/clock.json']
    for sub in ('truth/', 'in/orbits/', 'in/signals/', 'in/imagery/', 'in/classification/', 'in/self_reports/', 'in/mti/'):
        for page in c.get_paginator('list_objects_v2').paginate(Bucket=bucket, Prefix=f'{prefix}/{sub}'):
            # one minute in ten of the many detections is enough
            keys += [o['Key'] for o in page.get('Contents', []) if sub != 'in/mti/' or o['Key'].split('/')[-2].endswith('0')]

    def get(k):
        f = d + k[len(prefix):]
        os.makedirs(os.path.dirname(f), exist_ok=True)
        c.download_file(bucket, k, f)
    with ThreadPoolExecutor(8) as pool:
        list(pool.map(get, keys))
    return d


class Mti:
    """A sample of detections as arrays, with the truth that belongs to them."""
    def __init__(m, r, n, rng, mask=None):
        m.d, m.k = r.load('mti', r.pick('mti', n * 10 if r.root.startswith(tempfile.gettempdir()) else n, rng, mask))
        g = m.g = lambda f: np.array([f(x) for x in m.d])
        ent, m.note = r.l['entity'][m.k], r.l['note'][m.k]
        m.real = np.array([x in r.num for x in ent])
        m.n = np.array([r.num.get(x, 0) for x in ent])
        E = [r.entities[r.ids[i]] for i in m.n]
        m.cls = np.array([e['class'] for e in E])
        m.len, m.wid = np.array([e['length_m'] for e in E]), np.array([e['width_m'] for e in E])
        ids, c = np.unique(r.l['id'], return_counts=True)
        shared = set(ids[c > 1])  # two entities in one detection
        m.solo = m.real & (m.note == '') & np.array([x['id'] not in shared for x in m.d])
        m.t, m.mode = g(lambda x: ms(x['collected'])), g(lambda x: x['mode'])
        lla = g(lambda x: [x['position'][q] for q in ('lon', 'lat', 'alt')])
        m.z, m.P = ecef(*lla.T), g(lambda x: x['platform']['pos_ecef'])
        m.C, m.E = cov(g(lambda x: x['position']['cov_ecef'])), enu(lla[:, 0], lla[:, 1])
        m.p, m.v, m.h, q = r.at(m.n, m.t)
        m.quiet, m.e = q & m.solo, m.z - m.p
        w = m.p - m.P
        m.dist = np.linalg.norm(w, axis=1)
        m.radial = np.einsum('ni,ni->n', m.v, w) / m.dist
        m.R, m.rr = g(lambda x: x['range_m']), g(lambda x: x['range_rate_mps'])
        m.look, m.gz = g(lambda x: x['bearing_to_radar_deg']), g(lambda x: x['grazing_deg'])
        m.aspect = angle(m.look - m.h)
        m.rcs, m.snr = g(lambda x: x['rcs_dbsm']), g(lambda x: x['snr_db'])


def formats(r, rng):
    bad = collections.Counter()
    ids = r.l['id']
    for feed in ('mti', 'signals', 'imagery', 'classification', 'self_reports'):
        files = []
        for h in rng.permutation(glob.glob(f'{r.root}/in/{feed}/*/*'))[:120]:
            files += glob.glob(h + '/*')[:60]
        for f in files:
            if feed == 'imagery':
                import tifffile
                with tifffile.TiffFile(f) as t:
                    x = json.loads(t.pages[0].tags[270].value)
            else:
                x = json.load(open(f))
            a = x['available'].rstrip('Z').replace('-', '').replace(':', '')
            a = a if '.' in a else a + '.000'
            a = a.split('.')[0] + '.' + a.split('.')[1].ljust(3, '0')
            name = os.path.basename(f)
            bad['name'] += name.rsplit('.', 1)[0] != f"{a}_{x['id']}" or f.split('/')[-3:-1] != [a[:8], a[9:13]]
            bad['order'] += ms(x['available']) < ms(x['collected'])
            bad['feed'] += x['feed'] != feed
            text = json.dumps(x)
            bad['not finite'] += 'NaN' in text or 'Infinity' in text
            bad['names an entity'] += any(w in text for w in ('"E-0', 'entity', 'truth', 'false_alarm', 'spurious'))
            if 'position' in x:
                bad['covariance'] += np.linalg.eigvalsh(cov(x['position']['cov_ecef']))[0] <= 0
        check(f'format, {feed} ({len(files)} files)', 'no fault', str(dict(+bad)) if +bad else 'none', not +bad)
        bad.clear()
    # what order says
    for feed in ('mti', 'signals'):
        k = np.flatnonzero((r.l['feed'] == feed) & (r.l['entity'] != ''))
        k = k[np.argsort(np.array([int(x[4:]) for x in ids[k]]))]
        n = np.array([r.num[x] for x in r.l['entity'][k]])
        same = (np.diff(r.l['collected'][k]) == 0) & (np.diff(n) != 0)
        up = (np.diff(n)[same] > 0).mean()
        check(f'leak, {feed}: number rises with ID', '0.5', f'{up:.3f} of {same.sum()} pairs', abs(up - .5) < .05)
    adr = [(e['class'], int(e['address'], 16)) for e in r.entities.values() if e['kind'] == 'ground']
    up = np.mean([b[1] > a[1] for a, b in zip(adr, adr[1:])])
    check('leak, fleet address rises with number', '0.5', f'{up:.3f}', abs(up - .5) < .05)


def latency(r, out):
    fig, ax = plt.subplots(figsize=(7.5, 4))
    want = dict(mti=(0, 60, 's', 1, 'seconds'), signals=(1, 24*60, 'min', 60, 'minutes to hours'), self_reports=(.5, 24*60, 'min', 60, 'minutes to hours'),
                imagery=(1, 72, 'h', 3600, 'hours to days'))
    for i, (feed, (lo, hi, unit, k, text)) in enumerate(want.items()):
        m = r.l['feed'] == feed
        d = np.sort((r.l['available'][m] - r.l['collected'][m]) / 1000)
        if not len(d):
            continue
        check(f'latency, {feed}, {unit}, p1/50/99/max', text, pct(d / k, [1, 50, 99, 100]), np.percentile(d / k, 1) >= lo and d[-1] / k <= hi)
        ax.plot(d, np.linspace(0, 1, len(d)), color=HUE[i], lw=2)
        y = (.35, .8, .5, .5)[i]
        x = d[int(y * len(d))]
        ax.annotate(feed.replace('_', ' '), (x, y), xytext=((8, -4) if i != 2 else (-8, 4)), textcoords='offset points', ha='left' if i != 2 else 'right', color=INK)
    ax.set_xscale('log')
    ax.set_xticks([1, 10, 60, 600, 3600, 6*3600, 86400, 3*86400], ['1 s', '10 s', '1 min', '10 min', '1 h', '6 h', '1 d', '3 d'])
    ax.minorticks_off()
    ax.set(xlabel='from collection to delivery', ylabel='share of files delivered', title='Delay by feed: seconds, minutes to hours, hours to days', ylim=(0, 1))
    fig.tight_layout(); fig.savefig(out + '/latency.png'); plt.close(fig)


def mti(r, rng, out):
    m = Mti(r, 45000, rng)
    d = np.linalg.norm(m.z - m.P, axis=1) - m.R
    check('MTI range equals |position - radar|, m', '< 0.2', f'{abs(d).max():.2f}', abs(d).max() < .2)
    l = rot(m.E, m.P - m.z)
    b = abs(angle(np.degrees(np.arctan2(l[:, 0], l[:, 1])) - m.look)).max()
    gz = abs(np.degrees(np.arcsin(l[:, 2] / np.linalg.norm(l, axis=1))) - m.gz).max()
    check('MTI bearing, grazing against geometry, deg', '< 0.01', f'{b:.4f}, {gz:.4f}', max(b, gz) < .01)
    sats = satellites(r)
    k = rng.choice(len(m.d), 300)
    e = np.array([np.linalg.norm(where(sats(m.d[i]['sensor'], m.t[i]), m.t[i]) - m.P[i]) for i in k])
    check('MTI platform against own SGP4, m', '< 20 (reported with ~3 m noise)', pct(e, [50, 100]), e.max() < 20)
    nees = np.einsum('ni,nij,nj->n', m.e, np.linalg.inv(m.C), m.e)
    zr = (m.rr - m.radial) / m.g(lambda x: x['range_rate_sigma_mps'])
    zd = (m.R - m.dist) / m.g(lambda x: x['range_sigma_m'])
    fig, axs = plt.subplots(1, 3, figsize=(11, 3.6))
    for i, mode in enumerate(('ground', 'maritime', 'air')):
        s = m.quiet & (m.mode == mode)
        if s.sum() < 20:
            continue
        check(f'MTI {mode}: NEES p50 / p95', '2.37 / 7.8 (chi2, 3)', pct(nees[s], [50, 95]) + f' (n {s.sum()})', np.percentile(nees[s], 95) < 10)
        check(f'MTI {mode}: rate error / sigma', '1.0', f'{1.4826*np.median(abs(zr[s])):.2f}', .85 < 1.4826*np.median(abs(zr[s])) < 1.15)
        check(f'MTI {mode}: range error / sigma, mean, sd', '0, 1.0', f'{np.median(zd[s]):.2f}, {1.4826*np.median(abs(zd[s]-np.median(zd[s]))):.2f}', True)
        y = np.linspace(0, 1, s.sum())
        axs[0].plot(np.sort(nees[s]), y, color=HUE[i], lw=2, label=mode)
        axs[1].plot(np.sort(zr[s]), y, color=HUE[i], lw=2)
        axs[2].plot(np.sort(zd[s]), y, color=HUE[i], lw=2)
    x = np.linspace(0, 15, 200)
    axs[0].plot(x, chi2.cdf(x, 3), color=INK, lw=1, ls='--', label='theory')
    from scipy.stats import norm
    for a, t in zip(axs[1:], ('range rate error / its sigma', 'range error / its sigma')):
        u = np.linspace(-4, 4, 200)
        a.plot(u, norm.cdf(u), color=INK, lw=1, ls='--')
        a.set(xlim=(-4, 4), xlabel=t)
    axs[0].set(xlim=(0, 15), xlabel='squared position error in sigmas (NEES)', ylabel='share of detections', title='MTI errors against the stated covariance')
    axs[0].legend(loc='lower right')
    fig.tight_layout(); fig.savefig(out + '/mti_errors.png'); plt.close(fig)
    slow = m.solo & (np.linalg.norm(m.v, axis=1) < .3) & m.quiet
    check('MTI: detections of things at rest', '0', f'{slow.sum()} of {m.quiet.sum()}', slow.sum() <= 3)
    check('MTI: least |rate| ground / maritime / air', '0.8 / 0.5 / 15', ' / '.join(f'{abs(m.rr[m.mode == q]).min():.2f}' for q in ('ground', 'maritime', 'air')), True)

    # shape
    a = np.radians(m.aspect)
    pred = (m.len * abs(np.cos(a)) + m.wid * abs(np.sin(a))) * np.cos(np.radians(m.gz))
    def extent(x):
        p = np.array(x['hrr']['profile_dbsm'])
        i = np.flatnonzero(p > max(x['hrr']['noise_dbsm'] + 10, p.max() - 35))
        return (i[-1] - i[0] + 1) * x['hrr']['bin_m'] if len(i) else 0
    ext = np.array([extent(x) for x in m.d])
    fig, axs = plt.subplots(1, 2, figsize=(11, 4.2))
    big = {'container_ship': 0, 'ferry': 1, 'patrol_boat': 2}
    ok = m.solo & (m.snr > 32) & (ext < 80 * np.where(m.mode == 'ground', 1, 99))  # the ground mode keeps 85 m at most
    cut = m.solo & (m.mode == 'ground') & (pred > 100)
    check('HRR of long ships in the ground mode, m', 'as in other modes', f'{pct(ext[cut], [50, 100])} for {pct(pred[cut], [50])} (n {cut.sum()})', cut.sum() < 5 or np.median(ext[cut] / pred[cut]) > .6)
    for c, i in big.items():
        s = np.flatnonzero(ok & (m.cls == c))[:500]
        axs[0].scatter(pred[s], ext[s], s=9, color=HUE[i], alpha=.55, lw=0, label=c.replace('_', ' '))
    axs[0].plot([0, 400], [0, 400], color=INK, lw=1, ls='--')
    axs[0].annotate('equal', (330, 330), xytext=(-6, 6), textcoords='offset points', ha='right', color=SOFT)
    axs[0].set(xlabel='true length and width seen along the line of sight, m', ylabel='extent of the HRR profile, m', title='HRR extent follows the projected size', xlim=(0, 400), ylim=(0, 400))
    axs[0].legend(loc='upper left', markerscale=2)
    s = ok & np.isin(m.cls, ['container_ship', 'tanker', 'bulk_carrier', 'ferry', 'frigate'])
    q = np.percentile(ext[s] / pred[s], [10, 50, 90])
    check('HRR extent / projected size, ships', 'about 0.7 to 1', f'{q[0]:.2f} / {q[1]:.2f} / {q[2]:.2f}, rank corr {spearmanr(ext[s], pred[s])[0]:.2f}', .7 < q[1] < 1.1)
    off = abs(m.aspect)
    mid = np.arange(5, 180, 10)
    for i, c in enumerate(('container_ship', 'tractor_trailer', 'fishing_boat')):
        s = m.solo & (m.cls == c)
        y = [np.median(m.rcs[s & (abs(off - x) < 5)]) if (s & (abs(off - x) < 5)).sum() > 4 else np.nan for x in mid]
        axs[1].plot(mid, y, color=HUE[i], lw=2, marker='o', ms=4)
        at = (12, 14, 4)[i]
        axs[1].annotate(c.replace('_', ' '), (mid[at], y[at]), xytext=(0, (10, -16, 14)[i]), textcoords='offset points', ha='center', color=INK)
        f, z = np.nanmedian(m.rcs[s & (abs(off - 90) < 4)]) if (s & (abs(off - 90) < 4)).any() else np.nan, np.median(m.rcs[s & (abs(off - 45) < 15)])
        check(f'RCS broadside against 45 deg, {c}', 'several dB more', f'{f:.1f} against {z:.1f} dBsm', not f < z + 2)
    axs[1].set(xlabel='aspect: 0 nose, 90 broadside, 180 tail, deg', ylabel='median RCS, dBsm', title='RCS by aspect: a flash at broadside, least off the nose', xticks=range(0, 181, 30))
    fig.tight_layout(); fig.savefig(out + '/shape.png'); plt.close(fig)
    repeat(r, m, ok, rng)


def ncc(a, b):
    f = lambda q: (lambda x: x - x.mean())(10 ** (np.array(q) / 20))
    a, b = f(a), f(b)
    k = 2 * max(len(a), len(b))
    return np.fft.irfft(np.fft.rfft(a, k) * np.conj(np.fft.rfft(b, k))).max() / np.linalg.norm(a) / np.linalg.norm(b)


def repeat(r, m, ok, rng):
    prof = lambda i: m.d[i]['hrr']['profile_dbsm']
    by = collections.defaultdict(list)
    for i in np.flatnonzero(ok):
        by[m.n[i], m.mode[i]].append(i)
    near, far, dr = [], [], []
    for li in by.values():
        for x, i in enumerate(li[:40]):
            for j in li[:x]:
                da = abs(angle(m.aspect[i] - m.aspect[j]))
                if da < 1 and abs(m.gz[i] - m.gz[j]) < 3:
                    near.append(ncc(prof(i), prof(j))); dr.append(m.rcs[i] - m.rcs[j])
                elif da > 60 and len(far) < 4000:
                    far.append(ncc(prof(i), prof(j)))
    k = rng.permutation(np.flatnonzero(ok))[:3000]
    other = [ncc(prof(i), prof(j)) for i, j in zip(k[::2], k[1::2]) if m.cls[i] != m.cls[j] and m.mode[i] == m.mode[j] and abs(angle(m.aspect[i] - m.aspect[j])) < 15]
    a, b, c = np.median(near), np.median(far), np.median(other)
    check('HRR likeness: same aspect / other aspect / other class', 'high / low / low', f'{a:.2f} / {b:.2f} / {c:.2f}', a > b + .2 and a > c + .2)
    check('RCS of one entity again within 1 deg, rms dB', '1 to 6', f'{np.std(dr)/2**.5:.1f} each', 0.5 < np.std(dr) < 6)


def satellites(r):
    """Orbits in force at a time: elements are published anew every few hours."""
    sets = []
    for f in sorted(glob.glob(r.root + '/in/orbits/*')):
        sats = {}
        for o in json.load(open(f)):
            s = Satrec()
            omm.initialize(s, {k: str(v) for k, v in o.items()})
            sats[o['OBJECT_NAME']] = s
        t = os.path.basename(f).split('.')[0]
        sets.append((ms(f'{t[:4]}-{t[4:6]}-{t[6:11]}:{t[11:13]}:{t[13:15]}'), sats))
    return lambda name, t: next(x for at, x in reversed(sets) if at <= t)[name]


def where(s, t):
    jd = 2440587.5 + t / 864e5
    j = math.floor(jd)
    _, x, _ = s.sgp4(j, jd - j)
    T = (jd - 2451545.0) / 36525
    th = math.radians((67310.54841 + (876600*3600 + 8640184.812866)*T + .093104*T*T) % 86400 / 240)
    c, s = math.cos(th), math.sin(th)
    x = np.array(x) * 1e3
    return np.array([c*x[0] + s*x[1], -s*x[0] + c*x[1], x[2]])


def lonlat(p):
    lon, h = np.arctan2(p[..., 1], p[..., 0]), np.hypot(p[..., 0], p[..., 1])
    la = np.arctan2(p[..., 2], h * (1 - E2))
    for _ in range(4):
        N = A / np.sqrt(1 - E2 * np.sin(la) ** 2)
        alt = h / np.cos(la) - N
        la = np.arctan2(p[..., 2], h * (1 - E2 * N / (N + alt)))
    return np.degrees(lon), np.degrees(la), alt


def signals(r, rng):
    d, k = r.load('signals', r.pick('signals', 15000, rng, r.l['entity'] != ''))
    if len(d) < 500:
        return print('     too few signals yet')
    n, note = np.array([r.num[x] for x in r.l['entity'][k]]), r.l['note'][k]
    p, _, _, _ = r.at(n, np.array([(ms(x['collected']) + ms(x['end'])) // 2 for x in d]))
    lon, lat, alt = lonlat(p)
    inside = np.mean([Path(x['region']).contains_point(q) for x, q in zip(d, zip(lon, lat))])
    check('signals: emitter inside the stated region', '> 0.98', f'{inside:.3f} of {len(d)}', inside > .98)
    g = [i for i, x in enumerate(d) if x.get('position')]
    z = np.array([[d[i]['position'][q] for q in ('lon', 'lat', 'alt')] for i in g])
    E = enu(z[:, 0], z[:, 1])
    e = rot(E, ecef(*z.T) - p[g])[:, :2]
    C = np.einsum('nij,njk,nlk->nil', E, cov([d[i]['position']['cov_ecef'] for i in g]), E)[:, :2, :2]
    q = np.einsum('ni,nij,nj->n', e, np.linalg.inv(C), e)
    for name, s in (('surface', alt[g] < 300), ('aloft', alt[g] >= 300)):
        check(f'signals: ellipse, {name}, NEES p50 / p95', '1.39 / 6.0 (chi2, 2)', pct(q[s], [50, 95]) + f' (n {s.sum()})', np.percentile(q[s], 95) < 9)
    b = [i for i, x in enumerate(d) if x.get('bearing')]
    sl, sb, _ = lonlat(np.array([d[i]['platform']['pos_ecef'] for i in b]))
    a, f, x, y = map(np.radians, (sl, sb, lon[b], lat[b]))
    true = np.degrees(np.arctan2(np.sin(x - a) * np.cos(y), np.cos(f) * np.sin(y) - np.sin(f) * np.cos(y) * np.cos(x - a)))
    e = angle(np.array([d[i]['bearing']['azimuth_deg'] for i in b]) - true) / np.array([d[i]['bearing']['sigma_deg'] for i in b])
    check('signals: bearing error / sigma', '1.0', f'{e.std():.2f} (n {len(b)})', .85 < e.std() < 1.15)
    for em in ('marine_navigation_radar_s', 'mobile_air_surveillance_radar', 'l_band_satellite_terminal'):
        by = collections.defaultdict(list)
        for i in np.flatnonzero(note == em):
            by[n[i]].append(d[i]['parameters']['frequency_mhz'])
        by = [v for v in by.values() if len(v) > 3]
        if len(by) > 2:
            w, o = np.median([np.std(v) for v in by]), np.std([np.median(v) for v in by])
            check(f'fingerprint {em}: MHz', 'steady, unlike others', f'{w:.3f} within one, {o:.1f} between', w < o / 10)
    top = np.mean([note[i] in [y['name'] for y in d[i]['emitter_types'][:2]] for i in range(len(d))])
    check('signals: true type among first two guesses', '> 0.95', f'{top:.3f}', top > .95)
    never = {e['class'] for e in r.entities.values()} - {r.entities[r.ids[i]]['class'] for i in n}
    print('     classes never heard:', sorted(never) or 'none')


def reports(r, rng):
    d, k = r.load('self_reports', r.pick('self_reports', 25000, rng))
    if len(d) < 500:
        return print('     too few self reports yet')
    n = np.array([r.num[x] for x in r.l['entity'][k]])
    p, v, _, quiet = r.at(n, np.array([ms(x['collected']) for x in d]))
    z = np.array([[x['position'][q] for q in ('lon', 'lat', 'alt')] for x in d])
    E = enu(z[:, 0], z[:, 1])
    e = rot(E, ecef(*z.T) - p)
    C = np.einsum('nij,njk,nlk->nil', E, cov([x['position']['cov_ecef'] for x in d]), E)[:, :2, :2]
    q = np.einsum('ni,nij,nj->n', e[:, :2], np.linalg.inv(C), e[:, :2])
    system, sp = np.array([x['system'] for x in d]), np.linalg.norm(rot(E, v)[:, :2], axis=1)
    for s_ in np.unique(system):
        s = quiet & (system == s_)
        check(f'{s_}: error m p50/p95, NEES p50 / p95', '1.39 / 6.0', f"{pct(np.hypot(*e[s, :2].T), [50, 95])}, {pct(q[s], [50, 95])}", np.percentile(q[s], 95) < 8)
        w = abs(np.array([x['speed_mps'] for x in d]) - sp)[s]
        check(f'{s_}: speed error, max m/s', '< 2', f'{w.max():.2f}', w.max() < 2)
    lon = z[system == 'AIS', 0] * 6e5
    check('AIS on its grid of 1/10,000 minute', '< 0.05 steps off', f'{abs(lon - np.round(lon)).max():.2f}', abs(lon - np.round(lon)).max() < .05)
    al = np.flatnonzero(r.l['feed'] == 'self_reports')
    count = np.bincount([r.num[x] for x in r.l['entity'][al]], minlength=len(r.ids))
    pol = np.array([r.entities[x]['self_reports'].split()[0] for x in r.ids])
    check('reports per entity: never / sometimes / always', '0 / some / more', ' / '.join(f'{count[pol == x].mean():.1f}' for x in ('never', 'sometimes', 'always')),
          count[pol == 'never'].sum() == 0 and count[pol == 'sometimes'].mean() < count[pol == 'always'].mean())


def truth(r):
    s = r.s
    cls = np.array([r.entities[x]['class'] for x in r.ids])
    v = np.hypot(s['ve'], s['vn'])
    P = ecef(s['lon'], s['lat'], s['alt'])
    step = np.linalg.norm(np.diff(P, axis=1), axis=2) / 60
    top = np.maximum(v[:, 1:], v[:, :-1])
    j = step - top > np.maximum(25, .5 * top)
    check('truth: jumps between minutes', '0', str(int(j.sum())), j.sum() == 0)
    limit = dict(car=40, tractor_trailer=28, container_ship=13, tanker=9, bulk_carrier=9, fast_boat=26, airliner=290, widebody=310 , helicopter=90, drone=90, tracked_vehicle=20, amphibious_vehicle=25)
    over = {c: round(float(np.nanmax(v[cls == c])), 1) for c, x in limit.items() if (cls == c).any() and np.nanmax(v[cls == c]) > x}
    check('truth: classes over their speed limit', 'none', str(over or 'none'), not over)


def imagery(r, out):
    """Classified boxes against truth: does each box sit on what truth/links says it is?"""
    d, k = r.load('classification', np.flatnonzero(r.l['feed'] == 'classification'))
    if len(d) < 50:
        return print('     too few classifications yet')
    ent = r.l['entity'][k]
    im = {}
    import tifffile
    for f in glob.glob(r.root + '/in/imagery/*/*/*'):
        with tifffile.TiffFile(f) as t:
            x = json.loads(t.pages[0].tags[270].value)
        x['file'] = f
        im[x['id']] = x
    early = sum(ms(x['available']) < ms(im[x['image']]['available']) for x in d if x['image'] in im)
    lag = np.array([(ms(x['available']) - ms(im[x['image']]['available'])) / 6e4 for x in d if x['image'] in im])
    check('classification after its image, min p5/50/95', '> 0, minutes', pct(lag, [5, 50, 95]), early == 0)
    real = np.array([x in r.num for x in ent])
    n = np.array([r.num.get(x, 0) for x in ent])
    cls = np.array([r.entities[r.ids[i]]['class'] for i in n])
    p, _, h, _ = r.at(n, np.array([ms(x['collected']) for x in d]))
    z = np.array([[x['position'][q] for q in ('lon', 'lat', 'alt')] for x in d])
    e = np.linalg.norm(rot(enu(z[:, 0], z[:, 1]), ecef(*z.T) - p)[:, :2], axis=1)
    top = np.array([x['classes'][0]['name'] for x in d])
    prob, conf = np.array([x['classes'][0]['probability'] for x in d]), np.array([x['confidence'] for x in d])
    check('classification: real objects', '> 0.8', f'{real.mean():.2f} of {len(d)}', real.mean() > .8)
    check('classification: distance to truth, m p50/95', 'few m', pct(e[real], [50, 95]), np.median(e[real]) < 15)
    L = np.array([x['length_m'] for x in d]) / np.array([r.entities[r.ids[i]]['length_m'] for i in n])
    check('classification: length / true, p5/50/95', 'about 1', pct(L[real], [5, 50, 95]), .85 < np.median(L[real]) < 1.15)
    turn = abs((np.array([x['heading_deg'] for x in d]) - h + 90) % 180 - 90)
    check('classification: heading error, deg p50/90', 'few', pct(turn[real], [50, 90]), np.median(turn[real]) < 10)
    right = top == cls
    check('classification: first guess right / its probability', 'equal', f'{right[real].mean():.2f} / {prob[real].mean():.2f}', abs(right[real].mean() - prob[real].mean()) < .1)
    check('classification: confidence, real against false', 'higher', f'{conf[real].mean():.2f} against {conf[~real].mean():.2f}; {real.mean():.2f} real at mean {conf.mean():.2f}', conf[real].mean() > conf[~real].mean())
    fig, axs = plt.subplots(1, 2, figsize=(9, 4))
    for a, q, y, t in ((axs[0], prob[real], right[real], 'class probability'), (axs[1], conf, real, 'confidence')):
        bins = np.linspace(.0, 1, 11)
        b = np.clip(np.digitize(q, bins) - 1, 0, 9)
        x = [i for i in range(10) if (b == i).sum() >= 15]
        a.plot([0, 1], [0, 1], color=INK, lw=1, ls='--')
        m_, c = np.array([y[b == i].mean() for i in x]), np.array([(b == i).sum() for i in x])
        a.errorbar([q[b == i].mean() for i in x], m_, 2*np.sqrt(m_*(1-m_)/c), color=HUE[0], marker='o', ms=6, lw=2)
        a.set(xlabel='stated ' + t, ylabel='share that was right', title=f'{t.capitalize()}: stated against true', xlim=(0, 1), ylim=(0, 1.02))
    fig.tight_layout(); fig.savefig(out + '/classifier.png'); plt.close(fig)


FOLLOW = ('container_ship', 'airliner', 'radar_vehicle', 'amphibious_vehicle', 'seaplane')


def follow(r, out):
    """Five entities through every feed: when each was seen, and how far off."""
    feeds = ['mti', 'signals', 'self_reports', 'classification']
    links = r.l
    fig, axs = plt.subplots(5, 1, figsize=(11, 12), sharex=True)
    for ax, c in zip(axs, FOLLOW):
        have = collections.defaultdict(lambda: np.zeros(4))
        for f, e in zip(links['feed'], links['entity']):
            if f in feeds and e in r.entities and r.entities[e]['class'] == c:
                have[e][feeds.index(f)] += 1
        if not have:
            continue
        who = max(have, key=lambda e: ((have[e] > 0).sum(), min(have[e][0], 400)))
        err = []
        for i, f in enumerate(feeds):
            k = np.flatnonzero((links['feed'] == f) & (links['entity'] == who) & (links['note'] != 'rotating_part'))
            d, k = r.load(f, k[:: max(1, len(k) // 1500)])  # all of them, or a fair share
            d = [x for x in d if x.get('position')]
            if not d:
                continue
            t = np.array([ms(x['collected']) for x in d])
            p, _, _, _ = r.at(np.full(len(t), r.num[who]), t)
            z = np.array([[x['position'][q] for q in ('lon', 'lat', 'alt')] for x in d])
            e = np.linalg.norm(rot(enu(z[:, 0], z[:, 1]), ecef(*z.T) - p)[:, :2], axis=1)
            ax.scatter((t - r.t[0]) / 36e5, np.maximum(e, .3), s=16, color=HUE[i], lw=.4, edgecolor='white', label=f.replace('_', ' '))
            err.append(f'{f} {len(d)}x {np.median(e):.0f} m')
        n = r.num[who]
        v = np.hypot(r.s['ve'][n], r.s['vn'][n]) > .5
        ax.fill_between((r.t - r.t[0]) / 36e5, .2, .3, where=v, color=SOFT, lw=0)
        ax.set(yscale='log', ylim=(.2, 5e4), title=f"{c.replace('_', ' ')} {who} ({r.entities[who]['self_reports']} self reports)", ylabel='off truth, m')
        check(f'follow {c} {who}', 'all feeds near truth', ', '.join(err), True)
    axs[0].legend(*[[x for x in y] for y in zip(*{l: h for h, l in sum([list(zip(*a.get_legend_handles_labels())) for a in axs], [])}.items())][::-1], ncol=4, loc='upper right')
    axs[-1].set_xlabel('hours since the start (grey bar at the bottom: truly moving)')
    fig.tight_layout(); fig.savefig(out + '/follow.png'); plt.close(fig)


def affine(page):
    g = page.tags
    if 'ModelTransformationTag' in g:
        m = np.array(g['ModelTransformationTag'].value).reshape(4, 4)
        return m[:2, :2], m[:2, 3]
    s, q = g['ModelPixelScaleTag'].value, g['ModelTiepointTag'].value
    return np.diag([s[0], -s[1]]), np.array([q[3] - q[0]*s[0], q[4] + q[1]*s[1]])


def pictures(r, out):
    """Six classified objects cut out of the raw images: box, true middle, and where shadows must point."""
    import tifffile
    want = [('optical', 'airliner'), ('optical', 'container_ship'), ('optical', 'tracked_vehicle'), ('sar', 'widebody'), ('sar', 'tanker'), ('sar', 'fighter')]
    d, k = r.load('classification', np.flatnonzero(r.l['feed'] == 'classification'))
    if not d:
        return
    ent = r.l['entity'][k]
    file = {os.path.basename(f).split('_')[1][:-4]: f for f in glob.glob(r.root + '/in/imagery/*/*/*')}
    kind = {i: json.loads(tifffile.TiffFile(f).pages[0].tags[270].value) for i, f in file.items()}
    fig, axs = plt.subplots(2, 3, figsize=(10, 7.2))
    for ax, (sort, c) in zip(axs.flat, want):
        ax.set_axis_off()
        have = [(x, e) for x, e in zip(d, ent) if x['image'] in kind and kind[x['image']]['kind'] == sort and e in r.entities and r.entities[e]['class'] == c]
        if not have:
            continue
        def room(q):
            m, b = kind[q[0]['image']], q[0]['box_px']
            return min(b[0], b[1], m['width'] - b[2], m['height'] - b[3], 200)
        x, e = max(have, key=room)
        m, b = kind[x['image']], x['box_px']
        page = tifffile.TiffFile(file[x['image']]).pages[0]
        a, (G, O) = page.asarray().astype(float), affine(page)
        w = max(30, .8 * max(b[2] - b[0], b[3] - b[1]))
        cx, cy = (b[0] + b[2]) / 2, (b[1] + b[3]) / 2
        x0, y0 = max(0, int(cx - w)), max(0, int(cy - w))
        cut = a[y0:int(cy + w), x0:int(cx + w)]
        cut = 20 * np.log10(np.maximum(cut, 1)) if sort == 'sar' else cut
        lo, hi = np.percentile(cut, [1, 99.5])
        ax.imshow(cut, cmap='gray', vmin=lo, vmax=hi, extent=(x0 - .5, x0 + cut.shape[1] - .5, y0 + cut.shape[0] - .5, y0 - .5), interpolation='nearest')
        ax.add_patch(plt.Rectangle((b[0], b[1]), b[2] - b[0], b[3] - b[1], fill=False, color=HUE[1], lw=1.2))
        p, _, _, _ = r.at([r.num[e]], np.array([ms(m['collected'])]))
        q = np.linalg.solve(G, np.array([v[0] for v in lonlat(p)[:2]]) - O)
        ax.plot(*q, 'o', mfc='none', color=HUE[2], ms=7, mew=1.5)
        # away from the sun, or from the radar
        to = np.radians((m['sun_azimuth_deg'] if sort == 'optical' else m['bearing_to_sensor_deg']) + 180)
        v = np.linalg.solve(G, [np.sin(to) / np.cos(np.radians(O[1])), np.cos(to)])
        v *= .35 * w / np.linalg.norm(v)
        at = np.array([x0 + .25 * cut.shape[1], y0 + .8 * cut.shape[0]])
        ax.annotate('', at + v, at, arrowprops=dict(arrowstyle='->', color=HUE[3], lw=1.8))
        ax.set_title(f"{sort}: {c.replace('_', ' ')}, true length {r.entities[e]['length_m']:.0f} m,\nbox reads {x['classes'][0]['name'].replace('_', ' ')} {x['classes'][0]['probability']:.2f}", fontsize=9)
    fig.suptitle('Raw images: classified box (orange), true middle (green), way the shadow must fall (yellow)', x=.01, ha='left', fontsize=10)
    fig.tight_layout(h_pad=2.5); fig.savefig(out + '/imagery.png', dpi=100)
    from PIL import Image
    pal = Image.new('P', (1, 1))  # greys and the three marks, for a small file
    pal.putpalette([v for i in range(45) for v in [round(i * 255 / 44)] * 3] + [int(HUE[i][j:j+2], 16) for i in (1, 2, 3) for j in (1, 3, 5)])
    Image.open(out + '/imagery.png').convert('RGB').quantize(palette=pal, dither=0).save(out + '/imagery.png', optimize=True)
    plt.close(fig)


def main():
    args = [a for a in sys.argv[1:] if not a.startswith('--')]
    here = os.path.dirname(os.path.abspath(__file__))
    out = here + '/../plots/audit'
    if '--plots' in sys.argv:
        out = sys.argv[sys.argv.index('--plots') + 1]
        args.remove(out)
    os.makedirs(out, exist_ok=True)
    r = Run(root(args[0] if args else '/var/lib/docker/volumes/in-cluster-viz-hifi_s3/_data/viz/runs/full'))
    print('run', r.clock['run'], 'at', r.clock['now'], 'files linked', len(r.l['id']))
    rng = np.random.default_rng(1)
    formats(r, rng); latency(r, out); truth(r); mti(r, rng, out); signals(r, rng); reports(r, rng); imagery(r, out); pictures(r, out); follow(r, out)
    print(f'{sum(not x[3] for x in rows)} of {len(rows)} checks need a look')


if __name__ == '__main__':
    main()
