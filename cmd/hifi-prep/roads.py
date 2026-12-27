"""The road graph: Natural Earth lines joined at crossings, moved onto dry land, with a
small grid of streets around each town and a link to each site."""
import json, math
import numpy as np
import networkx as nx
from scipy import ndimage
from shapely.geometry import LineString, shape
from shapely.ops import unary_union

W, S = 21.5, 29.5
KIND = {"Major Highway": 0, "Secondary Highway": 1, "Road": 2, "Unknown": 2, "Track": 3}  # 4 is a street


class Land:
    """bar is ground that no road may cross, such as runways."""

    def __init__(self, water, bar):
        self.bar = bar
        water = water | bar
        # A quarter of the cells, enough for roads; the nearest dry cell for each wet one.
        self.m = water[::2, ::2] | water[1::2, ::2] | water[::2, 1::2] | water[1::2, 1::2]
        d, i = ndimage.distance_transform_edt(ndimage.binary_dilation(self.m, iterations=2), return_indices=True)
        self.near = i
        self.full = water

    def wet(self, lon, lat, m=None):
        r = np.clip(((np.asarray(lat) - S) * 1200).astype(int), 0, 14399)
        c = np.clip(((np.asarray(lon) - W) * 1200).astype(int), 0, 19199)
        return (self.full if m is None else m)[r, c] == 1

    def dry(self, lon, lat):
        r = np.clip(((lat - S) * 600).astype(int), 0, 7199)
        c = np.clip(((lon - W) * 600).astype(int), 0, 9599)
        r2, c2 = self.near[0][r, c], self.near[1][r, c]
        move = (r2 != r) | (c2 != c)
        return np.where(move, W + (c2 + .5) / 600, lon), np.where(move, S + (r2 + .5) / 600, lat)


def dist(a, b):
    return math.hypot((a[0] - b[0]) * 111320 * math.cos(math.radians((a[1] + b[1]) / 2)), (a[1] - b[1]) * 111132)


def crosses(land, a, b, m=None):
    """Metres of water or barred ground on a straight line."""
    d = dist(a, b)
    n = max(2, int(d / 60))
    t = (np.arange(n) + .5) / n
    return land.wet(a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t, m).mean() * d


def build(path, land):
    lines = []
    for f in json.load(open(path))["features"]:
        k = KIND.get(f["properties"]["type"])
        if k is None or not f["geometry"]:
            continue
        g = shape(f["geometry"])
        for l in getattr(g, "geoms", [g]):
            p = [q[:2] for q in l.coords if 21.7 < q[0] < 37.3 and 29.7 < q[1] < 41.3]
            if len(p) > 1:
                lines.append((k, LineString(p)))
    kinds = [k for k, _ in lines]
    from shapely.strtree import STRtree
    tree = STRtree([l for _, l in lines])
    noded = unary_union([l for _, l in lines])
    G = nx.Graph()
    for l in noded.geoms:
        mid = l.interpolate(.5, normalized=True)
        k = kinds[tree.nearest(mid)]
        # A point each 250 m, put on land, then thinned out again.
        n = max(1, int(dist(l.coords[0], l.coords[-1]) / 250), int(l.length * 100e3 / 250))
        p = np.array([l.interpolate(i / n, normalized=True).coords[0] for i in range(n + 1)])
        lo, la = land.dry(p[:, 0], p[:, 1])
        pts = thin(np.c_[lo, la], land)
        for a, b in zip(pts[:-1], pts[1:]):
            join(G, a, b, k, land)
    return G


def thin(p, land, tol=60.0):
    """Drops points within tol of the line, never making it cross water."""
    keep = [0]
    i = 0
    while i < len(p) - 1:
        j = i + 1
        while j + 1 < len(p) and j - i < 24:
            a, b = p[i], p[j + 1]
            sx = 111320 * math.cos(math.radians(a[1]))
            d = np.array([(b[0] - a[0]) * sx, (b[1] - a[1]) * 111132])
            q = np.c_[(p[i:j + 1, 0] - a[0]) * sx, (p[i:j + 1, 1] - a[1]) * 111132]
            L = np.hypot(*d)
            if L < 1 or np.abs(q[:, 0] * d[1] - q[:, 1] * d[0]).max() / L > tol or crosses(land, a, b) > 0:
                break
            j += 1
        keep.append(j)
        i = j
    return [tuple(np.round(p[k], 5)) for k in keep]


def join(G, a, b, kind, land):
    a, b = tuple(map(float, a)), tuple(map(float, b))
    if a == b:
        return True
    w = crosses(land, a, b)
    if w > 2600 or w > 0 and crosses(land, a, b, land.bar) > 0:
        return False
    G.add_edge(a, b, k=kind, d=dist(a, b), bridge=w > 0)
    return True


def mend(G, land, reach=6000):
    """Joins loose parts to the rest where a short dry line exists."""
    from scipy.spatial import cKDTree
    for _ in range(4):
        comps = sorted(nx.connected_components(G), key=len, reverse=True)
        if len(comps) == 1:
            return
        where = {n: i for i, c in enumerate(comps) for n in c}
        nodes = list(G)
        xy = np.array([(n[0] * 111320 * math.cos(math.radians(35.5)), n[1] * 111132) for n in nodes])
        t = cKDTree(xy)
        for i, c in enumerate(comps[1:], 1):
            best = None
            for n in c:
                q = (n[0] * 111320 * math.cos(math.radians(35.5)), n[1] * 111132)
                for d, k in zip(*t.query(q, k=12, distance_upper_bound=reach)):
                    if np.isfinite(d) and where[nodes[k]] != i and (best is None or d < best[0]) and crosses(land, n, nodes[k]) == 0:
                        best = (d, n, nodes[k])
            if best:
                join(G, best[1], best[2], 2, land)


def link(G, land, p, reach=40000, kind=2):
    """Connects a point to the graph by the shortest dry line."""
    near = sorted(G, key=lambda n: dist(n, p))[:60]
    for n in near:
        if dist(n, p) < reach and crosses(land, p, n) == 0:
            join(G, tuple(p), n, kind, land)
            return dist(n, p)
    return None


def town(G, land, p, pop):
    """A small grid of streets around the road point nearest to a town's centre."""
    c = min(G, key=lambda n: dist(n, p))
    if dist(c, p) > 8000:
        return None
    q = max(G[c], key=lambda n: G[c][n]["d"])
    sx = 111320 * math.cos(math.radians(c[1]))
    ang = math.atan2((q[0] - c[0]) * sx, (q[1] - c[1]) * 111132)
    k = 2 if pop < 60e3 else 3 if pop < 400e3 else 5
    step = 130.0
    s, co = math.sin(ang), math.cos(ang)
    at = {}
    for i in range(-k, k + 1):
        for j in range(-k, k + 1):
            u, v = i * step, j * step
            n = c if i == j == 0 else (round(c[0] + (u * co + v * s) / sx, 6), round(c[1] + (-u * s + v * co) / 111132, 6))
            if not land.wet(n[0], n[1]):
                at[i, j] = n
    kerb = []
    for (i, j), a in at.items():
        for b in ((i + 1, j), (i, j + 1)):
            if b in at and crosses(land, a, at[b]) == 0:
                if not G.has_edge(a, at[b]):
                    G.add_edge(a, at[b], k=4, d=dist(a, at[b]), bridge=False)
                    kerb.append((a, at[b]))
    return c, kerb
