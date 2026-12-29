"""Reading a run for audit.py: truth, links, files and WGS84 arithmetic. Independent of the simulator's code."""
import glob, json, os
import numpy as np
import pyarrow.parquet as pq

A, F = 6378137.0, 1 / 298.257223563
E2 = F * (2 - F)


def ecef(lon, lat, alt):
    lo, la = np.radians(lon), np.radians(lat)
    n = A / np.sqrt(1 - E2 * np.sin(la) ** 2)
    return np.stack([(n + alt) * np.cos(la) * np.cos(lo), (n + alt) * np.cos(la) * np.sin(lo),
                     (n * (1 - E2) + alt) * np.sin(la)], -1)


def enu(lon, lat):
    """Rows are the east, north and up unit vectors: enu @ ecef vector = local vector."""
    lo, la = np.radians(lon), np.radians(lat)
    s, c, S, C, z = np.sin(lo), np.cos(lo), np.sin(la), np.cos(la), np.zeros_like(np.asarray(lo, float))
    return np.stack([np.stack([-s, c, z], -1), np.stack([-S * c, -S * s, C], -1), np.stack([C * c, C * s, S], -1)], -2)


def cov(c):
    c = np.asarray(c, float)
    return c[..., [0, 1, 2, 1, 3, 4, 2, 4, 5]].reshape(c.shape[:-1] + (3, 3))


def rot(m, v):
    return np.einsum('...ij,...j->...i', m, v)


def angle(a):
    return (np.asarray(a) + 180) % 360 - 180


def ms(s):
    return np.datetime64(s.rstrip('Z'), 'ms').astype(np.int64)


class Run:
    def __init__(self, root):
        self.root = root
        self.clock = json.load(open(root + '/clock.json'))
        self.entities = {e['id']: e for e in json.load(open(root + '/truth/entities.json'))}
        self.ids = list(self.entities)
        self.num = {k: i for i, k in enumerate(self.ids)}
        self.sites = json.load(open(root + '/truth/sites.json'))
        self.links = {}
        parts = [pq.read_table(f) for f in sorted(glob.glob(root + '/truth/links/*.parquet'))]
        self.l = {k: np.concatenate([self._col(p, k) for p in parts]) for k in ('id', 'feed', 'entity', 'note', 'collected', 'available')}
        self._states()

    @staticmethod
    def _col(t, k):
        c = t.column(k)
        if k in ('t', 'collected', 'available'):
            return c.to_numpy().astype('datetime64[ms]').astype(np.int64)
        v = c.to_numpy()
        return v.astype(str) if v.dtype == object else v

    def _states(self):
        ts = [pq.read_table(f) for f in sorted(glob.glob(self.root + '/truth/states/*.parquet'))]
        s = {}
        for k in ('t', 'lon', 'lat', 'alt', 've', 'vn', 'vu', 'heading_deg', 'pitch_deg', 'roll_deg', 'phase', 'site'):
            s[k] = np.concatenate([self._col(t, k) for t in ts])
        obj = np.concatenate([t.column('object').combine_chunks().dictionary_encode().to_pandas().map(self.num).to_numpy() for t in ts]) \
            if False else np.concatenate([np.array([self.num[x] for x in t.column('object').to_pylist()]) for t in ts])
        self.t = np.unique(s['t'])
        shape = (len(self.ids), len(self.t))
        k = obj, np.searchsorted(self.t, s['t'])
        self.s = {}
        for f, v in s.items():
            if f != 't':
                a = np.full(shape, '' if v.dtype.kind == 'U' else np.nan, dtype=v.dtype if v.dtype.kind == 'U' else (float if f in ('lon', 'lat') else 'f4'))
                a[k] = v
                self.s[f] = a

    def at(self, n, t):
        """True position, velocity (ECEF), heading, and how far a straight line and a cubic differ, for entity numbers at times."""
        n, t = np.asarray(n), np.asarray(t)
        j = np.clip(np.searchsorted(self.t, t, 'right') - 1, 0, len(self.t) - 2)
        h = (self.t[j + 1] - self.t[j]) / 1000.0
        u = np.clip((t - self.t[j]) / 1000.0 / h, 0, 1)
        def pv(i):
            lon, lat = self.s['lon'][n, i], self.s['lat'][n, i]
            v = np.stack([self.s[k][n, i] for k in ('ve', 'vn', 'vu')], -1)
            return ecef(lon, lat, self.s['alt'][n, i]), np.einsum('...ji,...j->...i', enu(lon, lat), v)
        p0, v0 = pv(j)
        p1, v1 = pv(j + 1)
        u, h = u[:, None], h[:, None]
        p = (2*u**3 - 3*u**2 + 1)*p0 + (u**3 - 2*u**2 + u)*h*v0 + (-2*u**3 + 3*u**2)*p1 + (u**3 - u**2)*h*v1
        v = ((6*u**2 - 6*u)*(p0 - p1)/h + (3*u**2 - 4*u + 1)*v0 + (3*u**2 - 2*u)*v1)
        chord = np.linalg.norm((p1 - p0)/h - (v0 + v1)/2, axis=1)  # m/s: how badly the minute fits steady motion
        dh = angle(self.s['heading_deg'][n, j + 1] - self.s['heading_deg'][n, j])
        head = self.s['heading_deg'][n, j] + u[:, 0]*dh
        quiet = (chord < 0.15 + 0.004*np.linalg.norm(v0, axis=1)) & (np.linalg.norm(v1 - v0, axis=1) < 0.3 + 0.01*np.linalg.norm(v0, axis=1)) & (abs(dh) < 3)
        return p, v, head, quiet

    def path(self, feed, i, ext='json'):
        """The file of link i, whose name follows from what the feed promises."""
        a = str(np.datetime64(int(self.l['available'][i]), 'ms')).replace('-', '').replace(':', '')
        return f"{self.root}/in/{feed}/{a[:8]}/{a[9:13]}/{a}_{self.l['id'][i]}.{ext}"

    def load(self, feed, idx):
        out, keep = [], []
        for i in idx:
            try:
                out.append(json.load(open(self.path(feed, i))))
                keep.append(i)
            except FileNotFoundError:
                pass
        return out, np.array(keep, int)

    def pick(self, feed, n, rng, mask=None):
        m = self.l['feed'] == feed
        if mask is not None:
            m &= mask
        k = np.flatnonzero(m)
        return np.sort(rng.choice(k, n, replace=False)) if len(k) > n else k
