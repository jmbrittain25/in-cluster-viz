"""Real harbours. The outline of land, piers and breakwaters is the true one at 10 m
(ESA WorldCover 2021); berths, yards and buildings on it are invented."""
import math
import numpy as np
from affine import Affine
from rasterio import features
from scipy import ndimage
from shapely.geometry import MultiPolygon, Point, Polygon, shape
from shapely.ops import unary_union
from shapely.prepared import prep
from skimage.graph import MCP_Geometric
from frame import block_size, circle, frame, parkblock, rect, road

PORTS = [
    # name, lon, lat, uses: c containers, b bulk, t tankers, f ferries, n navy and coast guard, s small craft
    ("Piraeus containers", 23.605, 37.950, "cb"), ("Piraeus ferries", 23.632, 37.943, "fs"),
    ("Thessaloniki", 22.915, 40.633, "cbf"), ("Heraklion", 25.148, 35.346, "cfs"), ("Souda", 24.085, 35.487, "fnb"),
    ("Rhodes", 28.232, 36.448, "fs"), ("Kavala", 24.415, 40.932, "fs"), ("Volos", 22.945, 39.352, "bfs"),
    ("Alexandroupoli", 25.880, 40.840, "fbs"), ("Lavrio", 24.065, 37.712, "fs"), ("Izmir", 27.150, 38.445, "cbf"),
    ("Aliaga", 26.915, 38.770, "tbc"), ("Antalya", 30.612, 36.836, "cbs"), ("Mersin", 34.640, 36.798, "cbf"),
    ("Iskenderun", 36.185, 36.595, "bnt"), ("Tasucu", 33.882, 36.316, "fs"), ("Bandirma", 27.968, 40.356, "bf"),
    ("Gemlik", 29.115, 40.418, "cb"), ("Limassol", 33.015, 34.645, "cfn"), ("Larnaca", 33.645, 34.924, "ts"),
    ("Haifa", 35.010, 32.825, "cbn"), ("Ashdod", 34.643, 31.835, "cb"), ("Beirut", 35.522, 33.906, "cb"),
    ("Tripoli", 35.825, 34.457, "bs"), ("Latakia", 35.767, 35.525, "cb"), ("Tartus", 35.862, 34.910, "bt"),
    ("Alexandria", 29.865, 31.178, "cbfn"), ("Dekheila", 29.800, 31.140, "cbt"), ("Damietta", 31.757, 31.478, "cbt"),
    ("Port Said East", 32.350, 31.215, "c"), ("Marsa Matruh", 27.235, 31.364, "ns"), ("Tobruk", 23.985, 32.070, "tbs"),
]

R = 2300.0  # radius of a port's site
N = 500  # cells of 10 m across


def local_cover(site, tiles):
    """Land cover at 10 m in the site's own axes, row 0 in the south."""
    x = (np.arange(N) - N / 2 + .5) * 10
    e, n = np.meshgrid(x, x)
    lon, lat = site.lon + e / site.kx, site.lat + n / site.ky
    out = np.zeros((N, N), np.uint8)
    for la0 in {int(v // 3 * 3) for v in (lat.min(), lat.max())}:
        for lo0 in {int(v // 3 * 3) for v in (lon.min(), lon.max())}:
            d = tiles(la0, lo0)
            c, r = np.floor((lon - lo0) * 12000).astype(int), np.floor((la0 + 3 - lat) * 12000).astype(int)
            ok = (c >= 0) & (c < 36000) & (r >= 0) & (r < 36000)
            if d is None or not ok.any():
                continue
            c0, r0, c1, r1 = c[ok].min(), r[ok].min(), c[ok].max() + 1, r[ok].max() + 1
            a = d.read(1, window=((r0, r1), (c0, c1)))
            out[ok] = a[r[ok] - r0, c[ok] - c0]
    return out


def land_polygons(cover):
    """The coast at 10 m as clean outlines, straight where the real one is straight."""
    wet = (cover == 80) | (cover == 0)
    lab, _ = ndimage.label(wet)
    size = np.bincount(lab.ravel())
    wet &= size[lab] > 150
    lab, _ = ndimage.label(~wet, np.ones((3, 3)))
    size = np.bincount(lab.ravel())
    wet |= size[lab] < 25
    T = Affine(10, 0, -N * 5, 0, 10, -N * 5)
    polys = [shape(g) for g, v in features.shapes((~wet).astype(np.uint8), transform=T, connectivity=4) if v == 1]
    disc = Point(0, 0).buffer(R + 60, 48)
    land = quay_walls(unary_union([p.simplify(11).buffer(0) for p in polys]), polys).intersection(disc)
    return MultiPolygon([p for p in getattr(land, "geoms", [land]) if p.geom_type == "Polygon" and p.area > 900])


def quay_walls(land, rough):
    """Ships, cranes and shadows make real quays ragged at 10 m. Where the coast keeps
    within 22 m of a line for 100 m or more it is taken for a wall and made straight."""
    fill, cut = [], []
    for p in rough:
        fine = np.array(p.exterior.coords)
        line = np.array(p.exterior.simplify(22).coords)
        if not p.exterior.is_ccw:
            fine, line = fine[::-1], line[::-1]  # anticlockwise: water on the right
        for a, b in zip(line[:-1], line[1:]):
            S = math.dist(a, b)
            if S < 100:
                continue
            d = (b - a) / S
            n = np.array([d[1], -d[0]])
            u, v = (fine - a) @ d, (fine - a) @ n
            v = v[(u > 0) & (u < S) & (np.abs(v) < 23)]
            if len(v) < 3:
                continue
            w = float(np.percentile(v, 80))
            q = lambda s, t: tuple(a + d * s + n * t)
            fill.append(Polygon([q(2, w), q(S - 2, w), q(S - 2, -30), q(2, -30)]))
            cut.append(Polygon([q(4, w), q(S - 4, w), q(S - 4, w + 24), q(4, w + 24)]))
    out = unary_union([land.difference(unary_union(cut))] + fill) if fill else land
    return out.buffer(3, join_style="mitre").buffer(-3, join_style="mitre").simplify(3)


def raster(geom, step=10):
    n = N * 10 // step
    T = Affine(step, 0, -N * 5, 0, step, -N * 5)
    return features.rasterize([(geom, 1)], out_shape=(n, n), transform=T).astype(bool)


def cell(e, n):
    return int(np.clip(n / 10 + N / 2, 0, N - 1)), int(np.clip(e / 10 + N / 2, 0, N - 1))


def straighten(cells, clear, floor):
    """The fewest straight legs that keep at least floor (or what the way itself has)."""
    p = [((c + .5 - N / 2) * 10, (r + .5 - N / 2) * 10) for r, c in cells]
    k = [clear[r, c] for r, c in cells]
    P, k = np.array(p), np.array(k)
    least = lambda i, j: min(floor, .8 * k[i:j + 1].min())

    def free(i, j):
        t = np.linspace(0, 1, max(2, int(np.hypot(*(P[j] - P[i])) / 8)) + 1)
        q = P[i] + (P[j] - P[i]) * t[:, None]
        g = np.clip((q / 10 + N / 2).astype(int), 0, N - 1)
        return clear[g[:, 1], g[:, 0]].min() >= least(i, j)

    keep, i = [0], 0
    while i < len(p) - 1:
        # Double the reach while the line stays free, then halve the step back.
        best, step = i + 1, 2
        while i + step < len(p) and free(i, i + step):
            best, step = i + step, step * 2
        lo, hi = best, min(i + step, len(p) - 1)
        while hi - lo > 1:
            mid = (lo + hi) // 2
            lo, hi = (mid, hi) if free(i, mid) else (lo, mid)
        if hi == len(p) - 1 and free(i, hi):
            lo = hi
        keep.append(lo)
        i = lo
    return [(p[i][0], p[i][1], float(k[i])) for i in keep]


def beam(L):
    return 46 if L > 270 else 43 if L > 220 else 34 if L > 170 else 25 if L > 80 else 10 if L > 30 else 7.5 if L > 15 else 4


BERTHS = {"c": (320, 320, 210), "b": (210, 145), "t": (265, 265), "f": (190, 190, 145), "n": (145, 52, 52), "s": (26, 26, 13)}


def berths(site, land, uses, rng):
    """Places ships along every straight edge that has room in front of it."""
    water = Point(0, 0).buffer(R - 80, 48).difference(land)
    taken, out = [], []
    off = lambda a, b: math.hypot(a[0] + b[0], a[1] + b[1]) / 2
    prepared = prep(water)
    edges = []
    for poly in land.geoms:
        c = list(poly.exterior.coords)
        if poly.exterior.is_ccw:
            c = c[::-1]  # clockwise: the outside is on the left
        edges += [(a, b) for a, b in zip(c[:-1], c[1:]) if math.dist(a, b) > 24 and off(a, b) < R * .8]
    edges.sort(key=lambda s: .15 * off(*s) - math.dist(*s))
    for a, b in edges:
        S = math.dist(a, b)
        d = ((b[0] - a[0]) / S, (b[1] - a[1]) / S)
        nrm = (-d[1], d[0])
        t = 5.0
        big = [L for u in uses if u != "s" for L in BERTHS[u]]
        while t < S - 14:
            want = [float(rng.choice(big))] if big else []
            want += [L for L in (210, 145, 52, 26, 13) if L < want[0]] if want else [52, 26, 13]
            if "s" not in uses and "n" not in uses:
                want = [L for L in want if L > 60]
            if sum(o[3] > 60 for o in out) >= 26:
                want = [L for L in want if L < 60]
            if sum(o[3] < 60 for o in out) >= 26:
                want = [L for L in want if L > 60]
            for L in want:
                g, B = L * 1.07 + 3, beam(L)
                if t + g > S:
                    continue
                q = lambda u, v: (a[0] + d[0] * u + nrm[0] * v, a[1] + d[1] * u + nrm[1] * v)
                way = Polygon([q(t, 1), q(t + g, 1), q(t + g, 3.2 * B + 12), q(t, 3.2 * B + 12)])
                if prepared.contains(way) and not any(way.intersects(o) for o in taken):
                    taken.append(way)
                    e, n = q(t + g / 2, B / 2 + 2.5)
                    e2, n2 = q(t + g / 2, 2 * B + 10)
                    out.append(((e, n), (e2, n2), math.atan2(*d) + (math.pi if rng.random() < .5 else 0), float(L), (a, b, t, g, d, nrm)))
                    t += g
                    break
            else:
                t += 12
    return out


def make(site, uses, tiles, exits, rng):
    """exits tells about the world outside: room at sea, distance to roads, roads that lead through."""
    cover = local_cover(site, tiles)
    land = land_polygons(cover)
    disc = Point(0, 0).buffer(R + 60, 48)
    site.add("water", disc, use=False)
    solid = raster(land)
    clear = ndimage.distance_transform_edt(~solid) * 10 - 5
    # The way out to sea: the widest place on the rim that the harbour reaches.
    x = (np.arange(N) - N / 2 + .5) * 10
    ee, nn = np.meshgrid(x, x)
    rr = np.hypot(ee, nn)
    cost = np.where((clear > 14) & (rr < R - 20), 1 + (70 / np.maximum(clear, 5))**2, -1)
    bs = berths(site, land, uses, rng)
    rim = (rr > R - 70) & (rr < R - 25) & (clear > 60)
    main = np.zeros_like(rim)
    lab, _ = ndimage.label(cost > 0)
    votes = np.bincount([lab[cell(*b[1])] for b in bs], minlength=lab.max() + 1)
    votes[0] = 0
    main = lab == votes.argmax()
    sea = exits["sea"](site, ee, nn) + np.minimum(clear, 800)
    k = np.where(rim & main, sea, -1).argmax()
    ex = np.unravel_index(k, rim.shape)
    if not (rim & main)[ex]:
        raise ValueError(site.name + ": no way out to sea")
    mcp = MCP_Geometric(cost)
    far, _ = mcp.find_costs([ex])
    site.extra["exit"] = [float(ee[ex]), float(nn[ex])]
    # Land first, then quays, so that yards know what is taken.
    thin = land.difference(land.buffer(-22).buffer(26, join_style="mitre"))
    for p in land.geoms:
        site.add("land", Polygon(p.exterior), 2.5, use=False)
    for p in land.geoms:
        for h in p.interiors:
            site.add("water", Polygon(h), use=False)
    for p in getattr(thin, "geoms", [thin]):
        if p.geom_type == "Polygon" and p.area > 1200 and p.length**2 / p.area > 30 and not p.interiors:
            site.add("breakwater", p, 4.0)
    site.free = prep(land.buffer(-4))
    for way in exits["through"](site):  # public roads that lead through
        for p in road(way, 9):
            p = p.intersection(land)
            if not p.is_empty and p.area > 60:
                site.add("road", p, gap=3)
    docks = []
    for at, off, h, L, edge in bs:
        r, c = cell(*off)
        if not np.isfinite(far[r, c]) or not main[r, c]:
            continue
        way = straighten(mcp.traceback((r, c))[::-1], clear, 110)
        tight = min(w[2] for w in way[1:]) if len(way) > 1 else 999
        if tight < max(beam(L) * .9, .16 * L):
            continue
        out = [[*at, 0.0], [*off, float(clear[r, c])]] + [list(w) for w in way[1:]]
        site.slots.append(dict(k="berth", e=at[0], n=at[1], h=math.degrees(h) % 360, m=L, i=[], o=out))
        docks.append((edge, L))
    aprons = []
    for (a, b, t, g, d, nrm), L in docks:
        q = lambda u, v: (a[0] + d[0] * u + nrm[0] * v, a[1] + d[1] * u + nrm[1] * v)
        deep = 42 if L > 60 else 9
        strip = Polygon([q(t, 0), q(t + g, 0), q(t + g, -deep), q(t, -deep)])
        aprons.append((strip.intersection(land), q, t, g, L))
    # Trucks: a yard with a road out of the port.
    yard_and_road(site, land, solid, aprons, exits, rng)
    for s, *_ in aprons:
        site.add("quay", s, 2.5)
    use = [u for u in uses if u in "cbtf"] or ["f"]
    for i, (s, q, t, g, L) in enumerate(sorted(aprons, key=lambda v: -v[4])):
        if L > 60:
            backland(site, q, t, g, use[i % len(use)], rng)
    if "s" in uses or "n" in uses:
        ramps(site, land, clear, mcp, far, main, rng)
    town(site, cover, rng)
    site.radius, site.alt = R, 2.5
    return ~raster(land, 5)


def yard_and_road(site, land, solid, aprons, exits, rng):
    room = ndimage.distance_transform_edt(solid) * 10
    big = [s for s, _, _, _, L in aprons if L > 60] or [s for s, *_ in aprons]
    quays = unary_union([s.buffer(6) for s, *_ in aprons] + site.used)
    x = (np.arange(N) - N / 2 + .5) * 10
    ee, nn = np.meshgrid(x, x)
    rr = np.hypot(ee, nn)
    out = exits["road"](site, ee, nn)  # distance to the road outside, by cell on the rim
    ok = (room > 25) & (rr < R - 15) & ~raster(unary_union([s.buffer(14) for s, *_ in aprons]))
    lab, _ = ndimage.label(ok)
    rim = ok & (rr > R - 60) & np.isfinite(out)
    best = None
    centre = unary_union(big).centroid
    for shape_ in ((9, 2), (6, 2), (5, 1)):
        for _ in range(900):
            r, c = rng.integers(0, N, 2)
            if room[r, c] < 45 or rr[r, c] > R - 250:
                continue
            f = frame(ee[r, c], nn[r, c], rng.random() * 2 * math.pi)
            w, h = block_size("truck", *shape_)
            foot = rect(f, -6, -40, w + 6, h + 6)
            if not land.contains(foot) or foot.intersects(quays):
                continue
            g = cell(*f(w / 2, -36))
            if not ok[g] or not (rim & (lab == lab[g])).any():
                continue
            d = foot.centroid.distance(centre)
            if best is None or d < best[0]:
                best = (d, f, shape_, foot, g)
        if best:
            break
    if not best:
        print("   no truck yard at", site.name)
        return
    _, f, sh, foot, g = best
    w, h = block_size("truck", *sh)
    block = raster(rect(f, -8, -24, w + 8, h + 8).buffer(4))
    cost = np.where(ok & ~block, 1 + (30 / np.maximum(room, 5))**2, -1)
    r2, c2 = cell(*f(w / 2, -44))
    g = (r2, c2) if cost[r2, c2] > 0 else g
    if cost[g] < 0:
        print("   yard is walled in at", site.name)
        return
    far, _ = (m := MCP_Geometric(cost)).find_costs([g])
    score = np.where(rim & np.isfinite(far), out + .3 * far, np.inf)
    ex = np.unravel_index(score.argmin(), score.shape)
    if not np.isfinite(score[ex]):
        print("   no road out of", site.name)
        return
    way = [(p[0], p[1]) for p in straighten(m.traceback(ex)[::-1], np.where(block, 0, room), 25)]
    way = way[:-1] + [f(w / 2, -30)]
    site.gate = way[0]
    parkblock(site, f, "truck", *sh, way)
    for p in road(way + [f(w / 2, -8)], 9):
        site.add("road", p.intersection(Point(0, 0).buffer(R + 60)))


def backland(site, q, t, g, use, rng):
    """What stands behind a berth."""
    m = t + g / 2
    box_ = lambda u0, v0, u1, v1: Polygon([q(u0, -v0), q(u1, -v0), q(u1, -v1), q(u0, -v1)])
    if use == "c":
        for u in np.arange(t + 40, t + g - 30, 95):
            site.add("crane", box_(u - 13, 4, u + 13, 34), 48, use=False)
        for v in np.arange(50, 420, 34):
            for u in np.arange(t + 4, t + g - 40, 130):
                p = box_(u, v, u + min(118, t + g - 4 - u), v + 24)
                if site.fits(p):
                    site.add("containers", p, float(rng.choice([5.2, 7.8, 10.4, 13.0])), gap=2)
    elif use == "t":
        for v in np.arange(80, 460, 74):
            for u in np.arange(t + 32, t + g - 20, 74):
                p = Point(*q(u, -v)).buffer(float(rng.choice([18, 22, 26])), 6)
                if site.fits(p):
                    site.add("tank", p, 15, gap=8)
    elif use == "b":
        for u in (t + g * .3, t + g * .7):
            site.add("crane", box_(u - 7, 5, u + 7, 25), 32, use=False)
        for v in np.arange(50, 260, 60):
            for u in np.arange(t + 4, t + g - 50, 110):
                p = box_(u, v, u + 95, v + 45)
                if site.fits(p):
                    site.add("yard" if rng.random() < .4 else "building", p, float(rng.uniform(9, 14)), gap=6)
                    if site.shapes[-1][0] == "yard":
                        k, _, c = site.shapes[-1]
                        site.shapes[-1] = (k, 0.0, c)
    else:
        for p in (box_(m - 45, 52, m + 45, 80), box_(m - 70, 90, m + 70, 150)):
            if site.fits(p):
                site.add("building" if p.area < 4000 else "yard", p, 11.0 if p.area < 4000 else 0.0, gap=5)


def ramps(site, land, clear, mcp, far, main, rng):
    """A slipway with two places on land for seaplanes and amphibians."""
    done = 0
    for poly in sorted(land.geoms, key=lambda p: -p.area):
        c = list(poly.exterior.coords)
        if poly.exterior.is_ccw:
            c = c[::-1]
        for a, b in sorted(zip(c[:-1], c[1:]), key=lambda s: math.hypot(*((np.add(*s)) / 2))):
            S = math.dist(a, b)
            if S < 38 or done == 2:
                continue
            d = ((b[0] - a[0]) / S, (b[1] - a[1]) / S)
            mid = ((a[0] + b[0]) / 2, (a[1] + b[1]) / 2)
            q = lambda u, v: (mid[0] + d[0] * u - d[1] * v, mid[1] + d[1] * u + d[0] * v)
            pad = Polygon([q(-18, -16), q(18, -16), q(18, -88), q(-18, -88)])
            slip = Polygon([q(-14, -16), q(14, -16), q(14, 12), q(-14, 12)])
            off = q(0, 60)
            if math.hypot(*off) > R - 200:
                continue
            r, k = cell(*off)
            if not site.fits(pad) or clear[r, k] < 35 or not main[r, k] or not np.isfinite(far[r, k]) or any(slip.intersects(u) for u in site.used):
                continue
            if any(math.dist(off, (s["e"], s["n"])) < 45 + s["m"] / 2 for s in site.slots if s["k"] == "berth"):
                continue
            way = straighten(mcp.traceback((r, k))[::-1], clear, 90)
            site.add("yard", pad, 0.0)
            site.add("quay", slip, 0.3)
            h = math.degrees(math.atan2(-d[1], d[0])) % 360
            e, n = q(0, -60)
            site.slot("ramp", e, n, h, 29, [], [[e, n, 0], [*q(0, 0), 0], [*off, float(clear[r, k])]] + [list(w) for w in way[1:]])
            done += 1


def town(site, cover, rng):
    """Houses where the land cover says built-up, trees where it is green."""
    built = ndimage.uniform_filter((cover == 50).astype(float), 5)
    green = ndimage.uniform_filter((cover == 10).astype(float), 5)
    ang = rng.random() * math.pi / 2
    f = frame(0, 0, ang)
    spots = [(u, v) for u in np.arange(-R, R, 74) for v in np.arange(-R, R, 58)]
    spots.sort(key=lambda s: math.hypot(*s) + rng.random() * 500)
    houses = trees = 0
    for u, v in spots:
        e, n = f(u, v)
        if math.hypot(e, n) > R - 60:
            continue
        r, c = cell(e, n)
        if built[r, c] > .7 and houses < 230:
            w, h = rng.uniform(12, 29), rng.uniform(9, 20)
            p = rect(f, u - w, v - h, u + w, v + h)
            if site.fits(p):
                houses += 1
                site.add("building", p, float(rng.choice([7, 10, 13, 16, 22])), use=False)
        elif green[r, c] > .5 and trees < 70:
            p = circle(f, u, v, rng.uniform(14, 26), 9)
            if site.fits(p):
                trees += 1
                site.add("trees", p, float(rng.uniform(5, 11)), use=False)
