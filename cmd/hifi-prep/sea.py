"""Sea lanes: the cheapest ways between all ports and the edges of the region, on a grid
of 1/100 degree, with straits and the canal found on the fine mask."""
import math
import numpy as np
from scipy import ndimage, sparse
from scipy.sparse.csgraph import dijkstra
from skimage.graph import MCP_Geometric

W, S = 21.5, 29.5
GATES = {"west": (21.62, 34.9), "north-west": (21.62, 36.2), "suez": (32.55, 29.66), "black sea": (29.4, 41.40)}
# Through narrow water: name, two ends in open water, box to search.
LANES = [("Suez Canal", (32.42, 31.46), (32.55, 29.75), (32.0, 29.6, 32.8, 31.55)), ("Dardanelles", (25.95, 40.03), (27.05, 40.55), (25.8, 39.85, 27.2, 40.7)),
         ("Bosporus", (28.97, 40.93), (29.2, 41.32), (28.8, 40.85, 29.4, 41.4))]


def metres(a, b):
    return math.hypot((a[0] - b[0]) * 111320 * math.cos(math.radians((a[1] + b[1]) / 2)), (a[1] - b[1]) * 111132)


class Sea:
    def __init__(self, water):
        self.fine = water
        wet = water.reshape(3600, 4, 4800, 4).min(axis=(1, 3))
        self.clear = ndimage.distance_transform_edt(np.pad(wet, 1), sampling=(370, 303))[1:-1, 1:-1].astype(np.float32)
        lab, _ = ndimage.label(wet)
        # The sea and not lakes. The canal and the Bosporus are too narrow to show on
        # this grid, so the seas behind them are named on their own.
        seas = {lab[1350, 2550], lab[int((29.75 - S) * 300), int((32.52 - W) * 300)], lab[int((41.4 - S) * 300), int((29.6 - W) * 300)]} - {0}
        self.clear[~np.isin(lab, list(seas))] = 0

    def at(self, lon, lat):
        r = np.clip(((np.asarray(lat) - S) * 300).astype(int), 0, 3599)
        c = np.clip(((np.asarray(lon) - W) * 300).astype(int), 0, 4799)
        return self.clear[r, c]

    def least(self, a, b):
        n = max(2, int(metres(a, b) / 350))
        t = np.linspace(0, 1, n)
        return self.at(a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t).min()

    def window(self, box):
        """The fine mask in a box with clearance in metres."""
        r0, r1, c0, c1 = int((box[1] - S) * 1200), int((box[3] - S) * 1200), int((box[0] - W) * 1200), int((box[2] - W) * 1200)
        m = self.fine[max(r0, 0):r1, max(c0, 0):c1]
        la = math.radians((box[1] + box[3]) / 2)
        cl = ndimage.distance_transform_edt(m, sampling=(92.6, 92.7 * math.cos(la)))
        ll = lambda r, c: (W + (max(c0, 0) + c + .5) / 1200, S + (max(r0, 0) + r + .5) / 1200)
        rc = lambda lon, lat: (int((lat - S) * 1200) - max(r0, 0), int((lon - W) * 1200) - max(c0, 0))
        return m, cl, ll, rc

    def thread(self, box, a, goal=None, want=500.0):
        """A way through narrow water from a to goal, or to the first open water."""
        m, cl, ll, rc = self.window(box)
        cost = np.where(m == 1, 1 + (want / np.maximum(cl, 60))**2, -1.0)
        s = np.unravel_index(np.where(m == 1, np.hypot(*(np.indices(m.shape) - np.array(rc(*a))[:, None, None])), 1e9).argmin(), m.shape)
        mcp = MCP_Geometric(cost)
        far, _ = mcp.find_costs([s])
        if goal:
            g = rc(*goal)
        else:
            r, c = np.indices(m.shape)
            lon, lat = W + 0, S + 0
            lo0, la0 = ll(0, 0)
            open_ = (self.at(lo0 + c / 1200, la0 + r / 1200) > 900) & self.main[np.clip(((la0 + r / 1200 - S) * 100).astype(int), 0, 1199), np.clip(((lo0 + c / 1200 - W) * 100).astype(int), 0, 1599)]
            g = np.unravel_index(np.where(open_, far, np.inf).argmin(), m.shape)
        if not np.isfinite(far[g]):
            raise ValueError(f"no way from {a}")
        cells = mcp.traceback(g)
        pts = [ll(*p) for p in cells]
        k = [float(cl[p]) for p in cells]

        def free(i, j):
            n = max(2, int(math.dist(cells[i], cells[j]) * 2))
            t = np.linspace(0, 1, n)
            r = np.round(cells[i][0] + (cells[j][0] - cells[i][0]) * t).astype(int)
            c = np.round(cells[i][1] + (cells[j][1] - cells[i][1]) * t).astype(int)
            return cl[r, c].min() >= min(want, .75 * min(k[i:j + 1]))

        keep, i = [0], 0
        while i < len(pts) - 1:
            step = 1
            while i + step * 2 < len(pts) and free(i, i + step * 2):
                step *= 2
            hi = min(i + step * 2, len(pts) - 1)
            lo = i + step
            while hi - lo > 1:
                mid = (lo + hi) // 2
                lo, hi = (mid, hi) if free(i, mid) else (lo, mid)
            if hi == len(pts) - 1 and free(i, hi):
                lo = hi
            keep.append(lo)
            i = lo
        # Clearance is that of the leg after the point, so ships keep to it on the whole leg.
        out = []
        for n, i in enumerate(keep):
            j = keep[min(n + 1, len(keep) - 1)]
            m = max(2, int(math.dist(cells[i], cells[j]) * 2))
            t = np.linspace(0, 1, m)
            r = np.round(cells[i][0] + (cells[j][0] - cells[i][0]) * t).astype(int)
            c = np.round(cells[i][1] + (cells[j][1] - cells[i][1]) * t).astype(int)
            out.append((*pts[i], float(cl[r, c].min())))
        return out

    def grid(self):
        lon, lat = W + (np.arange(1600) + .5) / 100, S + (np.arange(1200) + .5) / 100
        self.lon, self.lat = np.meshgrid(lon, lat)
        self.c = self.at(self.lon, self.lat)
        ok = self.c > 700
        rows, cols, val = [], [], []
        idx = np.arange(1600 * 1200).reshape(1200, 1600)
        for dr, dc in ((0, 1), (1, 0), (1, 1), (1, -1)):
            a = (slice(0, 1200 - dr), slice(max(0, -dc), 1600 - max(0, dc)))
            b = (slice(dr, 1200), slice(max(0, dc), 1600 - max(0, -dc)))
            both = ok[a] & ok[b]
            for t in (.25, .5, .75):
                both &= self.at(self.lon[a] + (self.lon[b] - self.lon[a]) * t, self.lat[a] + (self.lat[b] - self.lat[a]) * t) > 350
            d = np.hypot((self.lon[b] - self.lon[a]) * 111320 * np.cos(np.radians(self.lat[a])), (self.lat[b] - self.lat[a]) * 111132)
            w = d * (1 + 3 * np.exp(-np.minimum(self.c[a], self.c[b]) / 2500))
            rows.append(idx[a][both]); cols.append(idx[b][both]); val.append(w[both])
        self.graph = sparse.csr_matrix((np.concatenate(val), (np.concatenate(rows), np.concatenate(cols))), shape=(1600 * 1200,) * 2)
        n, lab = sparse.csgraph.connected_components(self.graph, directed=False)
        size = np.bincount(lab)
        self.main = (size[lab] > 400).reshape(1200, 1600) & ok

    def node(self, p):
        d = np.hypot((self.lon - p[0]) * .81, self.lat - p[1]) + 1e9 * ~self.main
        k = int(d.argmin())
        return k, (float(self.lon.flat[k]), float(self.lat.flat[k]))

    def routes(self, ends):
        """ends are names with an open-water point; all ways between them."""
        lanes = {}
        extra = []
        for name, a, b, box in LANES:
            way = self.thread(box, a, b, 400)
            (na, pa), (nb, pb) = self.node(a), self.node(b)
            assert metres(a, pa) < 4e3 and metres(b, pb) < 4e3, (name, pa, pb)
            L = sum(metres(p, q) for p, q in zip(way[:-1], way[1:]))
            lanes[na, nb] = way
            extra.append((na, nb, 1.2 * L))
            print("lane", name, len(way), "points", round(L / 1e3), "km, least room", round(min(p[2] for p in way)), "m")
        g = self.graph + sparse.csr_matrix(([e[2] for e in extra], ([e[0] for e in extra], [e[1] for e in extra])), shape=self.graph.shape)
        nodes = [self.node(p)[0] for p in ends]
        cost, prev = dijkstra(g, directed=False, indices=nodes, return_predecessors=True)
        out = {}
        for i in range(len(ends)):
            for j in range(i):
                if not np.isfinite(cost[i, nodes[j]]):
                    print("no route", i, j)
                    continue
                way, k = [nodes[j]], nodes[j]
                while k != nodes[i]:
                    k = int(prev[i, k])
                    way.append(k)
                out[i, j] = self.clean(way[::-1], lanes)  # from i to j
        return out

    def clean(self, way, lanes):
        out, run = [], [way[0]]

        def flush():
            p = [(float(self.lon.flat[k]), float(self.lat.flat[k])) for k in run]
            c = [float(self.c.flat[k]) for k in run]
            i = 0
            while i < len(p) - 1:
                best, j, miss = i + 1, i + 2, 0
                while j < len(p) and miss < 12:
                    if self.least(p[i], p[j]) >= min(3500, .75 * min(c[i:j + 1])):
                        best, miss = j, 0
                    else:
                        miss += 1
                    j += 1 if j - i < 30 else 5
                out.append((*p[i], float(max(200, min(self.least(p[i], p[best]), 9000)))))
                i = best
            out.append((*p[-1], 1500.0 if c[-1] > 1500 else c[-1]))

        for a, b in zip(way[:-1], way[1:]):
            l = lanes.get((a, b)) or (lanes[b, a][::-1] if (b, a) in lanes else None)
            if l:
                flush()
                if (b, a) in lanes:  # room belongs to the leg that follows
                    l = [(*p[:2], l[min(n + 1, len(l) - 1)][2]) for n, p in enumerate(l)]
                out += l
                run = [b]
            else:
                run.append(b)
        flush()
        return out
