"""Real airfields: runways by their true ends (OurAirports). Taxiways, aprons and buildings
beside them are invented, and so is who uses which field."""
import csv, math
import numpy as np
from shapely.geometry import Polygon
from frame import block_size, circle, frame, parkblock, rect, road

# ident, uses: W wide and narrow gates (more letters, more gates), N narrow, R regional,
# G light aircraft and business jets, H helipads, M military apron
FIELDS = [("LGAV", "WWNNRGH"), ("LGTS", "WNRGH"), ("LGIR", "WNRH"), ("LGSA", "NRMH"), ("LGRP", "WNRG"), ("LGMT", "NRG"), ("LGSR", "NRG"),
          ("LGAL", "NRH"), ("LGTG", "MMHG"), ("LTBJ", "WNNRGH"), ("LTAI", "WWNNRG"), ("LTBS", "NNRG"), ("LTFE", "NNRG"), ("LTAC", "WNNRGH"),
          ("LTAG", "MMRH"), ("LTBR", "NRGH"), ("LTBG", "MMGH"), ("LTAN", "NRMH"), ("LCLK", "WNRGH"), ("LCPH", "NRMH"), ("HECA", "WWNNRGH"),
          ("HEBA", "WNRGH"), ("HEMM", "NRMH"), ("OLBA", "WNRGH"), ("LLBG", "WWNNRGH"), ("OJAI", "WNRMH")]
NAMES = {"LGAV": "Athens", "LGTS": "Thessaloniki", "LGIR": "Heraklion", "LGSA": "Chania", "LGRP": "Rhodes", "LGMT": "Mytilene", "LGSR": "Santorini",
         "LGAL": "Alexandroupoli", "LGTG": "Tanagra", "LTBJ": "Izmir", "LTAI": "Antalya", "LTBS": "Dalaman", "LTFE": "Milas", "LTAC": "Ankara",
         "LTAG": "Adana", "LTBR": "Yenisehir", "LTBG": "Bandirma", "LTAN": "Konya", "LCLK": "Larnaca", "LCPH": "Paphos", "HECA": "Cairo",
         "HEBA": "Alexandria", "HEMM": "Marsa Matruh", "OLBA": "Beirut", "LLBG": "Ben Gurion", "OJAI": "Queen Alia"}
YT = 185.0  # parallel taxiway from the runway's centre line
LANE = 82.0  # from there to the taxilane before the stands


def runways(folder):
    out = {}
    for r in csv.DictReader(open(f"{folder}/runways.csv")):
        if r["airport_ident"] in NAMES and r["closed"] == "0" and r["le_longitude_deg"] and r["he_longitude_deg"]:
            k = r["airport_ident"]
            if k not in out or float(r["length_ft"]) > float(out[k]["length_ft"]):
                out[k] = r
    return out


def make(site, r, uses, cover, height, rng):
    """cover(e, n) is the land cover at points, height(lon, lat) the ground in metres."""
    a = site.en(float(r["le_longitude_deg"]), float(r["le_latitude_deg"]))
    b = site.en(float(r["he_longitude_deg"]), float(r["he_latitude_deg"]))
    hdg = math.atan2(b[0] - a[0], b[1] - a[1])
    L = min(3600.0, math.dist(a, b))
    fwd, left = (math.sin(hdg), math.cos(hdg)), (-math.cos(hdg), math.sin(hdg))

    def dry(side):
        x, y = np.meshgrid(np.linspace(-L / 2, L / 2, 60), np.linspace(230, 620, 12) * side)
        c = cover(x * fwd[0] + y * left[0], x * fwd[1] + y * left[1])
        # Keep off water, and lean to where buildings are: that is the real side.
        return -3 * ((c == 80) | (c == 0)).mean() + (c == 50).mean()

    side = 1 if dry(1) >= dry(-1) else -1
    P = lambda x, y: (x * fwd[0] + side * y * left[0], x * fwd[1] + side * y * left[1])  # y grows to the apron side
    box_ = lambda x0, y0, x1, y1: Polygon([P(x0, y0), P(x1, y0), P(x1, y1), P(x0, y1)])
    far = 690.0
    site.add("field", box_(-L / 2 - 150, -150, L / 2 + 150, YT + 45), use=False)
    site.add("runway", box_(-L / 2, -24, L / 2, 24), use=False)
    site.add("taxiway", box_(-L / 2 + 5, YT - 12, L / 2 - 5, YT + 12), use=False)
    conn = [-L / 2 + 18, -L * .17, L * .17, L / 2 - 18]
    for x in conn:
        site.add("taxiway", box_(x - 13, 20, x + 13, YT), use=False)
    # Aprons side by side: gate rows by what parks there: (length, pitch, number, lane half width)
    kinds = {"W": (72, 72, 5, 36), "N": (43, 47, 9, 30), "R": (29.5, 36, 6, 24), "G": (21, 26, 7, 20), "M": (21, 27, 10, 20), "T": (43, 50, 4, 30), "L": (9.5, 15, 14, 16), "D": (21, 24, 4, 20)}
    rows = []
    for u in uses:
        if u == "M":
            rows += ["M", "T", "D"] if rows.count("M") == 0 else ["M"]
        elif u == "G":
            rows += ["G", "L"]
        elif u != "H":
            rows.append(u)
    # Not longer than the runway: drop from the end.
    wide = lambda rs: sum(kinds[k][1] * kinds[k][2] + 130 for k in rs)
    while wide(rows) > L - 60 and len(rows) > 1:
        rows.pop()
    aprons, x = [], -wide(rows) / 2 + 65
    yl = YT + LANE
    for k in rows:
        size, pitch, n, half = kinds[k]
        x1 = x + pitch * n
        front = yl + half + size + 9
        site.add("apron", box_(x - 52, yl - half, x1 + 52, front), use=False)
        for c in (x - 32, x1 + 32):
            site.add("taxiway", box_(c - 11, YT, c + 11, yl), use=False)
        for i in range(n):
            gx, gy = x + (i + .5) * pitch, yl + half + size / 2 + 1
            e, nn = P(gx, gy)
            u = P(gx, gy + 1)
            h = math.degrees(math.atan2(u[0] - e, u[1] - nn)) % 360
            site.slot("gate" if k in "WN" else "stand", e, nn, h, size, [], [])
            site.slots[-1].update(x=gx, y=gy, a=len(aprons), mil=k in "MTD")
            if k == "M":  # a shelter behind each
                site.add("hangar", box_(gx - 10, front + 6, gx + 10, front + 32), 7)
        if k in "WN":
            site.add("building", box_(x - 5, front, x1 + 5, front + (55 if k == "W" else 38)), 19 if k == "W" else 14)
        elif k != "M":
            for i in range(max(1, int((x1 - x) // 75))):
                site.add("hangar", box_(x + i * 75, front + 14, x + i * 75 + 62, front + 62), 13 if k != "L" else 7)
        aprons.append([x - 32, x1 + 32])
        x = x1 + 130
    if "H" in uses:
        # Across the runway from the aprons, by its middle: clear of taxiing aircraft.
        for i in range(6):
            e, nn = P(-180 + i * 60, -230)
            site.add("apron", box_(-180 + i * 60 - 15, -245, -180 + i * 60 + 15, -215), use=False)
            site.slot("helipad", e, nn, math.degrees(hdg) % 360, 22, [], [])
            site.slots[-1].update(mil="M" in uses)
        site.add("hangar", box_(-120, -330, -40, -290), 11)
        site.add("hangar", box_(0, -330, 80, -290), 11)
    site.add("building", box_(-wide(rows) / 2 - 60, 420, -wide(rows) / 2 - 44, 436), 42)
    for i in range(4):
        site.add("tank", circle(P, L / 2 - 260 + i * 34, 470, 12), 12)
    # A car park behind, with the road out.
    cols, nr = 14, 3
    w, h = block_size("car", cols, nr)
    base = 545.0
    o = P(-w / 2 * side, base) if side > 0 else P(w / 2, base)
    o = P(-w / 2, base) if side < 0 else P(w / 2, base)
    # Block axes: v away from the runway; u is to the right of that.
    v = math.atan2(*(np.subtract(P(0, 1), P(0, 0))))
    f = frame(0, 0, v)
    c = P(0, base)
    f = frame(c[0] - w / 2 * math.cos(v), c[1] + w / 2 * math.sin(v), v)
    # Turn it round: its front road lies on the far side.
    v2 = v + math.pi
    c2 = P(0, base + h)
    f = frame(c2[0] - w / 2 * math.cos(v2), c2[1] + w / 2 * math.sin(v2), v2)
    gate = f(w / 2, -120)
    parkblock(site, f, "car", cols, nr, [gate, f(w / 2, -30)])
    for p in road([gate, f(w / 2, -8)], 8):
        site.add("road", p)
    site.gate = gate
    for i in range(-6, 7):
        for j in range(2):
            p = circle(P, i * 95 + 40, base + 20 + j * 55, float(rng.uniform(9, 17)), 9)
            if site.fits(p) and abs(i * 95 + 40) > w / 2 + 25:
                site.add("trees", p, float(rng.uniform(5, 9)), use=False)
    for q0, q1 in (((-L / 2 - 170, -170), (L / 2 + 170, -170)), ((-L / 2 - 170, -170), (-L / 2 - 170, 520)), ((L / 2 + 170, -170), (L / 2 + 170, 520))):
        if "H" in uses and q0[1] == q1[1]:
            q0, q1 = (q0[0], -350), (q1[0], -350)
        site.add("wall", Polygon([P(q0[0] - .3, q0[1] - .3), P(q1[0] + .3, q0[1] - .3), P(q1[0] + .3, q1[1] + .3), P(q0[0] - .3, q1[1] + .3)]), 2.4, use=False)
    site.alt = float(r["le_elevation_ft"] or r["he_elevation_ft"] or 30) * .3048
    if not r["le_elevation_ft"]:
        site.alt = float(max(2, height(site.lon, site.lat)))
    site.radius = math.hypot(L / 2 + 180, 700)

    def margin(sign, slope, start):
        """Least height over the ground of a straight way in or out over one end."""
        d = np.arange(2500, 26000, 400.0)
        x = sign * (L / 2 + d)
        lon, lat = site.lon + x * fwd[0] / site.kx, site.lat + x * fwd[1] / site.ky
        return float((site.alt + np.minimum((d + start) * slope, 3500) - height(lon, lat)).min())

    # Index 0 is the end where the lower numbered runway starts.
    site.extra["air"] = dict(len=L, hdg=math.degrees(hdg) % 360, side=side, yt=YT, yl=yl, aprons=aprons, conn=conn, mil="M" in uses,
                             land=[margin(-1, .0524, 300), margin(1, .0524, 300)], leave=[margin(1, .075, -900), margin(-1, .075, -900)])
