"""Local metres at a place, the same as internal/geo.Offset does it, and what the site makers share."""
import math
import numpy as np
from shapely.geometry import Polygon, LineString, box
from shapely import affinity
from shapely.strtree import STRtree

A, E2 = 6378137.0, (1 / 298.257223563) * (2 - 1 / 298.257223563)


def scale(lat):
    s, c = math.sin(math.radians(lat)), math.cos(math.radians(lat))
    w = math.sqrt(1 - E2 * s * s)
    return A / w * c * math.pi / 180, A * (1 - E2) / w**3 * math.pi / 180


class Site:
    def __init__(self, sid, name, kind, lon, lat):
        self.id, self.name, self.kind, self.lon, self.lat = sid, name, kind, lon, lat
        self.kx, self.ky = scale(lat)
        self.shapes, self.slots, self.used, self.free = [], [], [], None
        self.gate, self.extra, self.alt, self.radius = None, {}, 0.0, 0.0

    def ll(self, e, n):
        return self.lon + e / self.kx, self.lat + n / self.ky

    def en(self, lon, lat):
        return (lon - self.lon) * self.kx, (lat - self.lat) * self.ky

    def add(self, kind, poly, h=0.0, use=True, gap=0.0):
        """Draws a shape; use keeps later things off it."""
        for p in getattr(poly, "geoms", [poly]):
            if p.is_empty or p.geom_type != "Polygon":
                continue
            self.shapes.append((kind, h, list(p.exterior.coords)[:-1]))
        if use:
            self.used.append(poly.buffer(gap) if gap else poly)

    def fits(self, poly):
        """On free land, and clear of everything placed so far."""
        return (self.free is None or self.free.contains(poly)) and not any(poly.intersects(u) for u in self.used)

    def slot(self, kind, e, n, hdg, maxlen, into, out):
        self.slots.append(dict(k=kind, e=e, n=n, h=hdg, m=maxlen, i=into, o=out))


def frame(e0, n0, ang):
    """Maps block axes u, v to east, north: v points along bearing ang (radians)."""
    s, c = math.sin(ang), math.cos(ang)
    return lambda u, v: (e0 + u * c + v * s, n0 - u * s + v * c)


def rect(f, u0, v0, u1, v1):
    return Polygon([f(u0, v0), f(u1, v0), f(u1, v1), f(u0, v1)])


def circle(f, u, v, r, k=16):
    return Polygon([f(u + r * math.cos(2 * math.pi * i / k), v + r * math.sin(2 * math.pi * i / k)) for i in range(k)])


def road(pts, w):
    """One quad for each stretch, a little longer than it, so that bends close."""
    out = []
    for (a, b), (c, d) in zip(pts[:-1], pts[1:]):
        if math.hypot(c - a, d - b) > 0.5:
            out.append(LineString([(a, b), (c, d)]).buffer(w / 2, cap_style="square"))
    return out


SIZES = {"car": (6.2, 3.0, 7.0, 7.0), "truck": (19.0, 5.0, 18.0, 13.0), "van": (12.5, 4.5, 13.0, 11.0)}  # slot length, width, aisle, lane


def block_size(kind, cols, rows):
    sl, sw, aw, lw = SIZES[kind]
    return cols * sw + 2 * lw, rows * (sl + aw) + aw


def parkblock(site, f, kind, cols, rows, gate_pts):
    """Rows of drive-through slots: in on the left, out on the right, all one way.
    gate_pts lead from the public road to the front road at (width/2, -8)."""
    sl, sw, aw, lw = SIZES[kind]
    w, h = block_size(kind, cols, rows)
    site.add("yard", rect(f, 0, 0, w, h))
    site.add("road", rect(f, 0, -8 - lw / 2, w, 0))
    g = [tuple(p) for p in gate_pts] + [f(w / 2, -8)]
    for k in range(rows):
        lo, hi = aw / 2 + k * (sl + aw), aw / 2 + (k + 1) * (sl + aw)
        for i in range(cols):
            u, v = lw + (i + .5) * sw, lo + aw / 2 + sl / 2
            into = g + [f(lw / 2, -8), f(lw / 2, lo), f(u, lo), f(u, v)]
            out = [f(u, v), f(u, hi), f(w - lw / 2, hi), f(w - lw / 2, -8)] + g[::-1]
            e, n = f(u, v)
            e2, n2 = f(u, v + 1)
            site.slot("parking", e, n, math.degrees(math.atan2(e2 - e, n2 - n)) % 360, sl - 1.2, into, out)
