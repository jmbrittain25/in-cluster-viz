"""Makes the files that internal/hifi/world embeds: python3 build.py <folder of fetch.py> <data folder>.
Needs numpy, scipy, shapely, rasterio, scikit-image and networkx. Takes a few minutes."""
import base64, functools, gzip, json, math, multiprocessing as mp, os, sys
import numpy as np
import networkx as nx
import rasterio
from scipy.ndimage import map_coordinates
from scipy.spatial import cKDTree
from shapely.geometry import Polygon

import airfields, frame, ground, ports, roads, sea, surface

os.environ.setdefault("CURL_CA_BUNDLE", os.path.expanduser("~/.ccr/ca-bundle.crt"))
os.environ["GDAL_DISABLE_READDIR_ON_OPEN"] = "EMPTY_DIR"
src, dst = sys.argv[1], sys.argv[2]
W, S = 21.5, 29.5


@functools.lru_cache(None)
def tiles(la, lo):
    try:
        return rasterio.open(f"/vsicurl/https://esa-worldcover.s3.eu-central-1.amazonaws.com/v200/2021/map/ESA_WorldCover_10m_2021_v200_N{la:02d}E{lo:03d}_Map.tif")
    except rasterio.errors.RasterioIOError:
        return None


def window(site, r):
    """Cells of the 1/1200 grid within r of a site, with their local metres."""
    dr, dc = int(r / site.ky * 1200) + 2, int(r / site.kx * 1200) + 2
    r0, c0 = int((site.lat - S) * 1200), int((site.lon - W) * 1200)
    rows, cols = np.mgrid[r0 - dr:r0 + dr + 1, c0 - dc:c0 + dc + 1]
    e, n = (W + (cols + .5) / 1200 - site.lon) * site.kx, (S + (rows + .5) / 1200 - site.lat) * site.ky
    return (slice(r0 - dr, r0 + dr + 1), slice(c0 - dc, c0 + dc + 1)), e, n


def stamp(water, site, wet):
    """Puts a site's own water into the coarse mask."""
    w, e, n = window(site, site.radius)
    r, c = np.clip((n / 5 + 500).astype(int), 0, 999), np.clip((e / 5 + 500).astype(int), 0, 999)
    inside = np.hypot(e, n) < site.radius
    water[w] = np.where(inside, wet[r, c], water[w])


def level(h, sites):
    """Flattens the ground of sites. Bilinear heights are then exact within their
    radius. Where two are neighbours each takes what is nearer to it."""
    lon, lat = W + np.arange(h.shape[1]) / 120, S + np.arange(h.shape[0]) / 120
    near = np.full(h.shape, 1350.0)
    for s in sites:
        r0, r1 = np.searchsorted(lat, [s.lat - 0.06, s.lat + 0.06])
        c0, c1 = np.searchsorted(lon, [s.lon - 0.08, s.lon + 0.08])
        e, n = np.meshgrid((lon[c0:c1] - s.lon) * s.kx, (lat[r0:r1] - s.lat) * s.ky)
        d = np.hypot(e, n) - s.radius
        w = np.s_[r0:r1, c0:c1]
        h[w] = np.where(d < near[w], s.alt, h[w])
        near[w] = np.minimum(near[w], d)


# ---- airfields
def one_airfield(i):
    k, uses = airfields.FIELDS[i]
    r = RW[k]
    lon = (float(r["le_longitude_deg"]) + float(r["he_longitude_deg"])) / 2
    lat = (float(r["le_latitude_deg"]) + float(r["he_latitude_deg"])) / 2
    s = frame.Site(f"A-{i + 1:02d}", airfields.NAMES[k], "airfield", lon, lat)
    cv = ports.local_cover(s, tiles)
    look = lambda e, n: cv[np.clip((np.asarray(n) / 10 + 250).astype(int), 0, 499), np.clip((np.asarray(e) / 10 + 250).astype(int), 0, 499)]
    land = ports.land_polygons(cv)
    airfields.make(s, r, uses, look, lambda lo, la: map_coordinates(H, [(np.atleast_1d(la) - S) * 120, (np.atleast_1d(lo) - W) * 120], order=1), np.random.default_rng(100 + i))
    # The base: real coast, with the airfield on dry land.
    core = ports.unary_union([Polygon(c) for _, _, c in s.shapes]).convex_hull.buffer(40)
    # No public road crosses this part; the gate lies outside it.
    shut = ports.unary_union([Polygon(c) for k, _, c in s.shapes if k not in ("road", "trees")]).convex_hull.buffer(5)
    disc = ports.Point(0, 0).buffer(s.radius + 60, 48)
    land = ports.unary_union([land, core]).intersection(disc)
    base = []
    wet = np.zeros((1000, 1000), bool)
    if disc.difference(land).area > 2000:
        wet = ~ports.raster(land, 5)
        base.append(("water", 0.0, list(disc.exterior.coords)[:-1]))
    for p in getattr(land, "geoms", [land]):
        base.append(("land", 0.0, list(p.exterior.coords)[:-1]))
    for p in getattr(land, "geoms", [land]):
        base += [("water", 0.0, list(q.coords)[:-1]) for q in p.interiors if Polygon(q).area > 900]
    s.shapes = base + s.shapes
    s.used = s.free = None
    return s, wet, [s.ll(*p) for p in shut.exterior.coords]


def polygon_cells(m, ring):
    from rasterio import features
    from affine import Affine
    a = np.array(ring)
    c0, r0 = int((a[:, 0].min() - W) * 1200) - 1, int((a[:, 1].min() - S) * 1200) - 1
    c1, r1 = int((a[:, 0].max() - W) * 1200) + 2, int((a[:, 1].max() - S) * 1200) + 2
    T = Affine(1 / 1200, 0, W + c0 / 1200, 0, 1 / 1200, S + r0 / 1200)
    k = features.rasterize([(Polygon(ring), 1)], out_shape=(r1 - r0, c1 - c0), transform=T)
    m[r0:r1, c0:c1] |= k.astype(np.uint8)


# ---- ports
def port_exits():
    nodes = np.array(list(G))
    sx = 111320 * math.cos(math.radians(35.5))
    tree = cKDTree(np.c_[nodes[:, 0] * sx, nodes[:, 1] * 111132])

    def road(site, ee, nn):
        rr = np.hypot(ee, nn)
        out = np.full(ee.shape, np.inf)
        k = (rr > ports.R - 60) & (rr < ports.R)
        lon, lat = site.ll(ee[k], nn[k])
        d, i = tree.query(np.c_[lon * sx, lat * 111132], k=8)
        near = np.hypot(*((nodes[i] - np.array([site.lon, site.lat])) * [site.kx, site.ky]).transpose(2, 0, 1)) > ports.R
        out[k] = np.where(near, d, np.inf).min(axis=1)
        return out

    def through(site):
        out = []
        for a, b in G.edges():
            p, q = site.en(*a), site.en(*b)
            if min(math.hypot(*p), math.hypot(*q)) < ports.R or (max(map(abs, p)) < 9000 and frame.LineString([p, q]).distance(ports.Point(0, 0)) < ports.R):
                out.append([p, q])
        return out

    def room(site, ee, nn):
        lon, lat = site.ll(ee, nn)
        # The room at sea 1.5 km further out.
        rr = np.maximum(np.hypot(ee, nn), 1)
        lon2, lat2 = site.ll(ee * (1 + 1500 / rr), nn * (1 + 1500 / rr))
        return SEA.at(lon, lat) + SEA.at(lon2, lat2)

    return dict(sea=room, road=road, through=through)


def one_port(i):
    n, lon, lat, uses = ports.PORTS[i]
    s = frame.Site(f"P-{i + 1:02d}", n, "port", lon, lat)
    wet = ports.make(s, uses, tiles, port_exits(), np.random.default_rng(i))
    s.used = s.free = None
    return s, wet


def anchorages(site, approach, rng):
    """Places to wait at anchor in open water near the port."""
    box = (site.lon - .12, site.lat - .1, site.lon + .12, site.lat + .1)
    ex, op = site.ll(*site.extra["exit"]), approach[-1][:2]
    line = frame.LineString([site.en(*p[:2]) for p in approach] + [site.en(*op)])
    got = []
    cand = [(rng.uniform(box[0], box[2]), rng.uniform(box[1], box[3])) for _ in range(1500)]
    cand.sort(key=lambda p: sea.metres(p, op))
    for p in cand:
        q = site.en(*p)
        if len(got) == 8 or math.hypot(*q) < ports.R + 700 or SEA.at(*p) < 700 or line.distance(ports.Point(q)) < 650:
            continue
        if any(math.dist(q, g) < 1150 for g in got) or SEA.least(p, op) < 350:
            continue
        got.append(q)
        site.slot("anchorage", *q, 0.0, 340.0, [], [])


def crossings(n=16):
    """Straight swims between two roads, 1.5 to 7 km of water with land at both ends only."""
    pts = [p for p in G if not any(math.hypot(*s.en(*p)) < s.radius + 900 for s in SITES)]
    xy = np.array([(p[0] * 111320 * math.cos(math.radians(p[1])), p[1] * 111132) for p in pts])
    tree = cKDTree(xy)
    rng = np.random.default_rng(5)
    out = []
    for i in rng.permutation(len(pts)):
        if len(out) == n:
            break
        a = pts[i]
        if any(sea.metres(a, o[0]) < 60e3 for o in out):
            continue
        for j in tree.query_ball_point(xy[i], 7600):
            b = pts[j]
            L = sea.metres(a, b)
            if L < 2000:
                continue
            t = (np.arange(int(L / 10)) + .5) / int(L / 10)
            w = LAND_W(a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t)
            flips = np.nonzero(np.diff(w.astype(int)))[0]
            if len(flips) != 2 or w[0] or w[-1] or t[flips[0]] * L > 1300 or (1 - t[flips[1]]) * L > 1300 or (t[flips[1]] - t[flips[0]]) * L < 1500:
                continue
            at = lambda x: (a[0] + (b[0] - a[0]) * x, a[1] + (b[1] - a[1]) * x)
            rise = max(HT(at(x)) for x in np.linspace(0, 1, 25))
            if abs(rise) > 60:
                continue
            out.append([a, at(t[flips[0]] + .5 / len(t)), at(t[flips[1]] + .5 / len(t)), b])
            break
    return out


def runs(site, approach):
    """A straight 3 km of open water near a port for seaplanes, clear of hills ahead."""
    op = approach[-1][:2]
    best = None
    rng = np.random.default_rng(int(site.lon * 1000))
    for _ in range(600):
        c = (op[0] + rng.normal(0, .025), op[1] + rng.normal(0, .02))
        h = rng.uniform(0, math.pi)
        kx, ky = frame.scale(c[1])
        end = lambda d: (c[0] + d * math.sin(h) / kx, c[1] + d * math.cos(h) / ky)
        if SEA.least(end(-1700), end(1700)) < 350 or SEA.least(op, c) < 300 or math.hypot(*site.en(*c)) < 4300:
            continue
        air = min(np.minimum(np.arange(2000, 20000, 500) * .05, 2500)[k] - HT(end(sg * d)) for sg in (-1, 1) for k, d in enumerate(np.arange(2000, 20000, 500)))
        if best is None or air - sea.metres(c, op) / 100 > best[0]:
            best = (air - sea.metres(c, op) / 100, c, h, air)
    return best and [best[1][0], best[1][1], math.degrees(best[2]), best[3]]


def ground_sites():
    towns = [f for f in json.load(open(src + "/towns.geojson"))["features"]]
    towns = [(f["geometry"]["coordinates"], f["properties"]["name"]) for f in towns]
    towns = [t for t in towns if 22.3 < t[0][0] < 36.8 and 30.3 < t[0][1] < 40.8]
    rng = np.random.default_rng(3)
    order = rng.permutation(len(towns))
    edges = [(a, b) for a, b, d in G.edges(data=True) if d["k"] < 3 and not d["bridge"] and d["d"] > 700]
    mids = np.array([((a[0] + b[0]) / 2, (a[1] + b[1]) / 2) for a, b in edges])
    out = []
    for i in order:
        if len(out) == 26:
            break
        (lon, lat), name = towns[i]
        if any(math.hypot((s.lon - lon) * 91e3, (s.lat - lat) * 111e3) < 75e3 for s in out):
            continue
        d = np.hypot((mids[:, 0] - lon) * 91e3, (mids[:, 1] - lat) * 111e3)
        for k in np.argsort(d):
            if d[k] < 3200:
                continue
            if d[k] > 14e3:
                break
            a, b = edges[k]
            m = tuple(np.round(mids[k], 6))
            kx, ky = frame.scale(m[1])
            t = math.atan2((b[0] - a[0]) * kx, (b[1] - a[1]) * ky)
            ang = t + (math.pi / 2 if rng.random() < .5 else -math.pi / 2)
            c = (m[0] + 200 * math.sin(ang) / kx, m[1] + 200 * math.cos(ang) / ky)
            s = frame.Site(f"G-{len(out) + 1:02d}", name, "ground", *c)
            if any(math.hypot(*o.en(*c)) < o.radius + 1500 for o in SITES):
                continue
            g = [(HT((c[0] + x / kx, c[1] + y / ky))) for x in (-400, 0, 400) for y in (-400, 0, 400)]
            wetness = LAND_W(c[0] + np.array([-500, 0, 500, 0, 0]) / kx, c[1] + np.array([0, 500, 0, -500, 0]) / ky)
            if max(g) - min(g) > 28 or wetness.any():
                continue
            kind = ground.KINDS[len(out) % 4]
            ground.make(s, kind, ang, rng)
            near = [e for e in np.argsort(np.hypot(*(mids - c).T))[:60] if e != k]
            line = lambda e: frame.LineString([s.en(*edges[e][0]), s.en(*edges[e][1])])
            if any(line(e).distance(ports.Point(0, 0)) < s.radius for e in near):
                continue
            s.name = f"{name} {kind}"
            s.alt = float(np.round(np.mean(g)))
            s.shapes.insert(0, ("land", 0.0, list(ports.Point(0, 0).buffer(s.radius + 30, 24).exterior.coords)[:-1]))
            s.used = s.free = None
            # The gate goes to the middle of that road.
            G.remove_edge(a, b)
            for q in (a, b):
                G.add_edge(m, q, k=2, d=roads.dist(m, q), bridge=False)
            G.add_edge(s.ll(*s.gate), m, k=4, d=roads.dist(s.ll(*s.gate), m), bridge=False)
            out.append(s)
            break
    return out


def pack_site(s, wet):
    r1 = lambda p: [round(v, 1) for q in p for v in q]
    slots = []
    for t in s.slots:
        d = dict(k=t["k"], e=round(t["e"], 2), n=round(t["n"], 2), h=round(t["h"], 2), m=t["m"])
        if t["i"]:
            d["i"] = r1(t["i"])
        if t["o"]:
            d["o"] = r1(t["o"])
        for k in ("x", "y", "a", "mil"):
            if k in t:
                d[k] = t[k]
        slots.append(d)
    o = dict(id=s.id, name=s.name, kind=s.kind, lon=round(s.lon, 6), lat=round(s.lat, 6), alt=round(s.alt, 1), radius=round(s.radius),
             shapes=[dict(k=k, h=round(h, 1), p=r1(p)) for k, h, p in s.shapes], slots=slots, **{k: v for k, v in s.extra.items()})
    if s.gate:
        o["gate"] = [round(v, 1) for v in s.gate]
    if wet is not None and wet.any():
        o["water"] = base64.b64encode(np.packbits(wet, bitorder="little").tobytes()).decode()
    return o


if __name__ == "__main__":
    mp.set_start_method("fork")
    H = surface.dry(np.load(src + "/height.npy"))
    water = surface.clean_water(np.load(src + "/water.npy"))
    HT = lambda p: float(map_coordinates(H, [[(p[1] - S) * 120], [(p[0] - W) * 120]], order=1)[0])
    LAND_W = lambda lon, lat: water[np.clip(((np.asarray(lat) - S) * 1200).astype(int), 0, 14399), np.clip(((np.asarray(lon) - W) * 1200).astype(int), 0, 19199)] == 1
    RW = airfields.runways(src)
    with mp.Pool(3) as pool:
        air = pool.map(one_airfield, range(len(airfields.FIELDS)), 1)
    bar = np.zeros_like(water)
    for s, wet, core in air:
        stamp(water, s, wet)
        polygon_cells(bar, core)
    print("airfields", len(air), flush=True)
    land = roads.Land(water, bar)
    G = roads.build(src + "/roads.geojson", land)
    roads.mend(G, land)
    print("roads", len(G), G.number_of_edges(), flush=True)
    SEA = sea.Sea(water)
    with mp.Pool(3) as pool:
        har = pool.map(one_port, range(len(ports.PORTS)), 1)
    for s, wet in har:
        stamp(water, s, wet)
    print("ports", len(har), flush=True)
    SITES = [s for s, *_ in air] + [s for s, _ in har]
    SEA = sea.Sea(water)
    SEA.grid()
    ends, approach = [], []
    for s, _ in har:
        p = s.ll(*s.extra["exit"])
        way = SEA.thread((p[0] - .33, p[1] - .3, p[0] + .33, p[1] + .3), p)
        way[0] = (*p, way[0][2])
        k, q = SEA.node(way[-1][:2])
        way.append((*q, 900.0))
        approach.append(way)
        ends.append(q)
        s.extra["approach"] = [[round(a, 6), round(b, 6), round(c)] for a, b, c in way]
        anchorages(s, way, np.random.default_rng(int(p[0] * 1e4)))
        if any(t["k"] == "ramp" for t in s.slots):
            s.extra["run"] = runs(s, way)
        print("  ", s.name, len(way), round(sum(sea.metres(a, b) for a, b in zip(way[:-1], way[1:])) / 1e3, 1), "km to open water;",
              sum(t["k"] == "anchorage" for t in s.slots), "anchorages; run", s.extra.get("run") and round(s.extra["run"][3]), flush=True)
    gates = list(sea.GATES.items())
    routes = SEA.routes(ends + [p for _, p in gates])
    print("sea routes", len(routes), flush=True)
    gs = ground_sites()
    level(H, SITES + gs)
    print("ground sites", len(gs), [s.name for s in gs])
    # Everything onto the road network.
    for s in SITES:
        if s.gate:
            print("  link", s.name, roads.link(G, land, s.ll(*s.gate)))
    streets = []
    for f in json.load(open(src + "/towns.geojson"))["features"]:
        p = f["geometry"]["coordinates"]
        if not (22.1 < p[0] < 36.9 and 30.1 < p[1] < 40.9):
            continue
        c = min(G, key=lambda n: roads.dist(n, p))
        if any(math.hypot(*s.en(*c)) < s.radius + 900 for s in SITES + gs):
            continue
        t = roads.town(G, land, p, f["properties"]["pop_max"])
        if t:
            streets.append(dict(name=f["properties"]["name"], at=t[0], kerb=t[1], pop=f["properties"]["pop_max"]))
    cr = crossings()
    print("towns", len(streets), "crossings", len(cr))
    node = {n: i for i, n in enumerate(G)}
    out = dict(sites=[pack_site(s, w) for s, w in har] + [pack_site(s, w) for s, w, _ in air] + [pack_site(s, None) for s in gs],
               nodes=[round(v, 6) for n in G for v in n], edges=[v for a, b, d in G.edges(data=True) for v in (node[a], node[b], d["k"] + 8 * d["bridge"])],
               towns=[dict(name=t["name"], pop=t["pop"], at=node[t["at"]], kerb=[node[x] for e in t["kerb"] for x in e]) for t in streets],
               gates=[[k, *p] for k, p in gates], routes=[dict(a=i, b=j, p=[[round(x, 5), round(y, 5), round(c)] for x, y, c in w]) for (i, j), w in routes.items()],
               crossings=[[round(v, 6) for p in c for v in p] for c in cr], lakes=surface.lakes(H, water))
    raw = json.dumps(out, separators=(",", ":"), default=lambda v: v.item()).encode()
    open(dst + "/places.json.gz", "wb").write(gzip.compress(raw, 9, mtime=0))
    print("places", len(raw), os.path.getsize(dst + "/places.json.gz"))
    surface.pack(H, water, dst)
    np.save(src + "/water_final.npy", water)
