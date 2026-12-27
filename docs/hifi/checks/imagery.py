"""Checks the imagery feed and draws the plots.

    go run ./docs/hifi/checks/imagerydump /tmp/imgdump      (about two minutes)
    python3 docs/hifi/checks/imagery.py /tmp/imgdump docs/hifi/plots/imagery

The Go program writes what the simulator made. Angles, sun, windows, delays,
places and speckle are worked out here anew; files are read with rasterio
(GDAL), so that the GeoTIFFs are checked by another reader than our own.
Needs: numpy scipy matplotlib pillow rasterio
"""
import json
import sys
from datetime import datetime, timezone

import matplotlib
import numpy as np
import rasterio
from PIL import Image
from scipy.ndimage import gaussian_filter, map_coordinates, sobel

matplotlib.use("Agg")
import matplotlib.dates as mdates
import matplotlib.pyplot as plt

src, out = sys.argv[1], sys.argv[2]
load = lambda n: json.load(open(f"{src}/{n}.json"))
shots, tasks, sats, sites, drawn = (load(n) for n in ("shots", "tasks", "satellites", "sites", "drawn"))
site = {s["Name"] + ("" if s["Kind"] == "ground" else " " + s["Kind"]): s for s in sites}
START = datetime(2027, 1, 4, tzinfo=timezone.utc)
when = lambda s: datetime.fromisoformat(s.replace("Z", "+00:00"))
since = lambda s: (when(s) - START).total_seconds()

INK, SOFT, GRID = "#191919", "#666666", "#e4e4e4"
BLUE, ORANGE, AQUA = "#257de0", "#f47230", "#00b894"
KIND = {"optical": BLUE, "sar": ORANGE}
plt.rcParams.update({"font.size": 9, "axes.edgecolor": "#bbbbbb", "axes.labelcolor": INK, "xtick.color": SOFT, "ytick.color": SOFT, "text.color": INK,
                     "axes.titlesize": 10, "axes.titleweight": "bold", "axes.titlelocation": "left", "axes.spines.top": False, "axes.spines.right": False,
                     "grid.color": GRID, "grid.linewidth": 0.6, "axes.axisbelow": True, "figure.facecolor": "white", "legend.frameon": False})
rows = []


def check(what, expected, got, ok):
    rows.append((what, expected, got, ok))
    print(f"{'ok  ' if ok else 'FAIL'} {what} | {expected} | {got}")


def save(fig, name, levels=64):
    """Pictures of noise do not pack; fewer grey levels keep files small."""
    p = f"{out}/{name}.png"
    fig.savefig(p, dpi=150, bbox_inches="tight")
    plt.close(fig)
    Image.open(p).convert("RGB").quantize(levels, dither=Image.Dither.NONE).save(p, optimize=True)


# ---------------------------------------------------------------- geometry
A, E2 = 6378137.0, 6.69437999014e-3
D = np.pi / 180


def ecef(lon, lat, h=0.0):
    s = np.sin(lat * D)
    n = A / np.sqrt(1 - E2 * s * s)
    return np.array([(n + h) * np.cos(lat * D) * np.cos(lon * D), (n + h) * np.cos(lat * D) * np.sin(lon * D), (n * (1 - E2) + h) * s])


def angles(lon, lat, h, pos):
    """Elevation and bearing of pos from a place, degrees."""
    d = np.array(pos) - ecef(lon, lat, h)
    d /= np.linalg.norm(d)
    sl, cl, so, co = np.sin(lat * D), np.cos(lat * D), np.sin(lon * D), np.cos(lon * D)
    e, n, u = np.array([-so, co, 0]) @ d, np.array([-sl * co, -sl * so, cl]) @ d, np.array([cl * co, cl * so, sl]) @ d
    return np.arcsin(u) / D, np.arctan2(e, n) / D % 360


def sun(lon, lat, t):
    """NOAA's solar calculator (after Meeus), without refraction."""
    jc = (t.timestamp() / 86400 + 2440587.5 - 2451545) / 36525
    l0 = (280.46646 + jc * (36000.76983 + jc * 0.0003032)) % 360
    m = 357.52911 + jc * (35999.05029 - 0.0001537 * jc)
    e = 0.016708634 - jc * 0.000042037
    c = np.sin(m * D) * (1.914602 - jc * 0.004817) + np.sin(2 * m * D) * 0.019993 + np.sin(3 * m * D) * 0.000289
    lam = l0 + c - 0.00569 - 0.00478 * np.sin((125.04 - 1934.136 * jc) * D)
    eps = 23.4393 - 0.0130042 * jc + 0.00256 * np.cos((125.04 - 1934.136 * jc) * D)
    dec = np.arcsin(np.sin(eps * D) * np.sin(lam * D))
    y = np.tan(eps / 2 * D) ** 2
    eqt = 4 / D * (y * np.sin(2 * l0 * D) - 2 * e * np.sin(m * D) + 4 * e * y * np.sin(m * D) * np.cos(2 * l0 * D) - y * y / 2 * np.sin(4 * l0 * D) - 1.25 * e * e * np.sin(2 * m * D))
    minutes = t.hour * 60 + t.minute + t.second / 60
    ha = ((minutes + eqt + 4 * lon) / 4 - 180) * D
    el = np.arcsin(np.sin(lat * D) * np.sin(dec) + np.cos(lat * D) * np.cos(dec) * np.cos(ha))
    az = np.arctan2(-np.sin(ha) * np.cos(dec), np.sin(dec) * np.cos(lat * D) - np.cos(dec) * np.cos(ha) * np.sin(lat * D))
    return el / D, az / D % 360


wrap = lambda d: (d + 180) % 360 - 180
el_err, az_err, sun_err, orbit_err, inc, sun_el = [], [], [], [], {"optical": [], "sar": []}, []
for s in shots:
    im = s["Image"]
    lon, lat = np.mean(im["corners"], axis=0)
    st = site[im["target"]]
    el, az = angles(lon, lat, st["Alt"], im["platform"]["pos_ecef"])
    el_err.append(el - im["grazing_deg"])
    az_err.append(wrap(az - im["bearing_to_sensor_deg"]))
    inc[im["kind"]].append(90 - el)
    se, sa = sun(lon, lat, when(im["collected"]))
    sun_err.append(max(abs(se - im["sun_elevation_deg"]), abs(wrap(sa - im["sun_azimuth_deg"]))))
    if im["kind"] == "optical":
        sun_el.append(se)
    p = np.array(sats[im["sensor"]])
    i = np.searchsorted(p[:, 0], since(im["collected"]))
    w = slice(max(0, i - 4), i + 4)
    if p[w][-1, 0] - p[w][0, 0] == 210:
        t = (p[w][:, 0] - since(im["collected"])) / 100
        orbit_err.append(np.linalg.norm([np.polyval(np.polyfit(t, p[w][:, k], 6), 0) for k in (1, 2, 3)] - np.array(im["platform"]["pos_ecef"])))
n_opt, n_sar = len(inc["optical"]), len(inc["sar"])
days = max(p[-1][0] for p in sats.values()) / 86400
check("Images", "150 to 300 in 3 days", f"{len(shots)} ({n_opt} optical, {n_sar} SAR) in {days:.0f} days", 150 <= len(shots) * 3 / days <= 330)
check("Angle and bearing to the sensor, from positions", "< 0.05°", f"{np.abs(el_err).max():.3f}°, {np.abs(az_err).max():.3f}°", max(np.abs(el_err).max(), np.abs(az_err).max()) < 0.05)
check("Satellite position against its track", "< 5 m", f"{max(orbit_err):.2f} m", max(orbit_err) < 5)
check("Sun, against NOAA's formulas", "< 0.05°", f"{max(sun_err):.3f}°", max(sun_err) < 0.05)
check("Incidence of SAR", "20° to 45°", f"{min(inc['sar']):.1f}° to {max(inc['sar']):.1f}°", min(inc["sar"]) > 19.5 and max(inc["sar"]) < 45.5)
check("Incidence of optical", "up to 38°", f"{min(inc['optical']):.1f}° to {max(inc['optical']):.1f}°", max(inc["optical"]) < 38.5)
check("Sun in optical images", "above 12°", f"{min(sun_el):.1f}° to {max(sun_el):.1f}°", min(sun_el) > 11.5)

# ---------------------------------------------------------------- tasks
last, versions = {}, {}
for t in tasks:
    versions.setdefault(t["id"], []).append(t)
    last[t["id"]] = t
used = [s["Image"]["task"] for s in shots]
in_window = sum(when(last[s["Image"]["task"]]["start"]) <= when(s["Image"]["collected"]) <= when(last[s["Image"]["task"]]["end"]) for s in shots)
chain = all([t["version"] for t in v] == list(range(1, len(v) + 1)) for v in versions.values())
gone = {i for i, t in last.items() if t["status"] == "cancelled"}
check("Images within the window of their task", "all", f"{in_window} of {len(shots)}", in_window == len(shots) and len(set(used)) == len(used))
check("Cancelled tasks that have an image", "0", str(len(gone & set(used))), not gone & set(used))
check("Versions count up from 1", "all", "all" if chain else "no", chain)
print(f"     {len(versions)} tasks, {len(gone)} cancelled, {sum(len(v) > 1 for v in versions.values()) - len(gone)} moved, {len({t['id'] for t in tasks if 'ad hoc' in t['name']})} ad hoc")
gap = 1e9
for n in sats:
    t = sorted(since(s["Image"]["collected"]) for s in shots if s["Image"]["sensor"] == n)
    gap = min([gap, *np.diff(t)])
check("Shortest time between two images of a satellite", "> 7 s (settle and dwell)", f"{gap:.1f} s", gap > 7)

names = sorted(sats)
fig, (ax, bx) = plt.subplots(1, 2, figsize=(11, 3.8), gridspec_kw={"width_ratios": [2.4, 1]})
clon, clat = 29.5, 35.5
for i, n in enumerate(names):
    p = np.array(sats[n])
    c = ecef(clon, clat)
    up = c / np.linalg.norm(c)
    d = p[:, 1:] - c
    view = (d @ up) / np.linalg.norm(d, axis=1) > np.sin(20 * D)
    edge = np.flatnonzero(np.diff(np.r_[0, view, 0]))
    for a, b in zip(edge[::2], edge[1::2]):
        ax.barh(i, max(p[b - 1, 0] - p[a, 0], 600) / 86400, left=p[a, 0] / 86400, height=0.72, color="#e9e9e9", zorder=1)
for t in last.values():
    if t["status"] == "cancelled":
        ax.plot(since(t["start"]) / 86400, names.index(t["satellite"]) - 0.27, "x", color=SOFT, ms=4, mew=0.9, zorder=2)
for s in shots:
    ax.plot(since(s["Image"]["collected"]) / 86400, names.index(s["Image"]["sensor"]) + 0.1, "|", color=KIND[s["Image"]["kind"]], ms=11, mew=1.1, zorder=3)
ax.set_yticks(range(len(names)), names)
ax.set_xlabel("days since 4 January 2027, 00:00 UTC")
ax.set_xlim(0, days)
ax.set_title("Images fall in the short passes over the region")
h = [plt.Line2D([], [], marker="s", ls="", color="#d9d9d9", ms=8), *(plt.Line2D([], [], marker="|", ls="", color=KIND[k], ms=10, mew=1.6) for k in KIND), plt.Line2D([], [], marker="x", ls="", color=SOFT, ms=5)]
ax.legend(h, ["pass over the region", "optical image", "SAR image", "cancelled task"], ncol=4, loc="upper center", bbox_to_anchor=(0.5, -0.16))
# One pass from near.
runs = {}
for k, s in enumerate(shots):
    runs.setdefault((s["Image"]["sensor"], int(since(s["Image"]["collected"]) // 2400)), []).append(k)
run = max((v for (n, _), v in runs.items() if n.startswith("EO")), key=len)
el_of = lambda k: 90 - shots[k]["Image"]["grazing_deg"]
t0 = min(since(shots[k]["Image"]["collected"]) for k in run)
bx.plot([since(shots[k]["Image"]["collected"]) - t0 for k in run], [el_of(k) for k in run], "o", color=BLUE, ms=6, mec="white")
bx.set(ylim=(0, 42), xlabel="seconds since the first image", ylabel="angle from the vertical, degrees", title=f"One pass of {shots[run[0]]['Image']['sensor']}")
bx.grid(True)
fig.tight_layout()
save(fig, "timeline")

# ---------------------------------------------------------------- delay
delay = np.array([(when(s["Image"]["available"]) - when(s["Image"]["collected"])).total_seconds() / 3600 for s in shots])
q = np.percentile(delay, [10, 50, 99])
check("Delay: 10 %, median, 99 %", "about 3, 8 and 48 h", f"{q[0]:.1f}, {q[1]:.1f}, {q[2]:.1f} h", 2 < q[0] < 4.5 and 6 < q[1] < 10 and 25 < q[2] < 61)
fig, (a, b) = plt.subplots(1, 2, figsize=(10, 3.2))
a.hist(delay, bins=np.arange(0, 62, 2), color=BLUE, rwidth=0.9)
top = a.get_ylim()[1]
for v, name in zip(q[:2], ("10 % within", "median")):
    a.plot([v, v], [0, top * (0.95 if name == "median" else 1.05)], color=INK, lw=0.9)
    a.annotate(f"{name}: {v:.1f} h", (v, top), (14, top * (0.95 if name == "median" else 1.05)), va="center", fontsize=8, arrowprops={"arrowstyle": "-", "color": SOFT, "lw": 0.6})
a.set(xlabel="hours from collection to delivery", ylabel="images", title="Delivery takes hours to days")
prio = np.array([last[s["Image"]["task"]]["priority"] for s in shots])
ps = [p for p in range(1, 6) if (prio == p).sum() > 2]
b.boxplot([delay[prio == p] for p in ps], tick_labels=[f"{p}\n({(prio == p).sum()})" for p in ps], widths=0.5, showfliers=False, medianprops={"color": ORANGE, "lw": 2}, boxprops={"color": SOFT}, whiskerprops={"color": SOFT}, capprops={"color": SOFT})
b.set(xlabel="priority of the task, 1 is most urgent (images)", ylabel="hours", title="Urgent images come first")
for x in (a, b):
    x.grid(axis="y")
save(fig, "delay")

# ---------------------------------------------------------------- files
by_id = {s["Image"]["id"]: s for s in shots}


class Pic:
    def __init__(self, i):
        self.shot, self.im = by_id[i], by_id[i]["Image"]
        with rasterio.open(f"{src}/{i}.tif") as f:
            self.pix, self.t, self.crs, self.tags = f.read(1).astype(np.float32), f.transform, f.crs, f.tags()
        self.site = site[self.im["target"]]
        lat = self.site["Lat"]
        w = np.sqrt(1 - E2 * np.sin(lat * D) ** 2)
        self.m = np.array([A / w * np.cos(lat * D) * D, A * (1 - E2) / w**3 * D])  # metres a degree

    def pixel(self, e, n):
        """Pixel, by the file's own transform, of local metres of the site."""
        x, y = ~self.t @ (self.site["Lon"] + np.asarray(e) / self.m[0], self.site["Lat"] + np.asarray(n) / self.m[1])
        return np.asarray(x), np.asarray(y)

    def crop(self, e, n, half, px):
        """North up, px a side, around local metres."""
        g = (np.arange(px) + 0.5) / px * 2 * half - half
        ee, nn = np.meshgrid(e + g, n - g)
        x, y = self.pixel(ee, nn)
        a = self.pix
        k = 2 * half / px / self.im["gsd_m"]
        if k > 1.3:
            a = np.sqrt(gaussian_filter(a**2, k / 2.4)) if self.im["kind"] == "sar" else gaussian_filter(a, k / 2.4)
        return map_coordinates(a, [y - 0.5, x - 0.5], order=1, mode="constant", cval=0)


def grey(a, kind):
    v = a[a > 0]
    if not len(v):
        return np.zeros_like(a)
    lo, hi = np.percentile(v, [0.3, 99.2 if kind == "sar" else 99.8])
    return np.clip((a - lo) / max(hi - lo, 1), 0, 1) ** (0.65 if kind == "sar" else 0.85)


pics = {i: Pic(i) for i in drawn}
off, size = [], []
for i, p in pics.items():
    n = p.im["width"]
    c = np.array([p.t @ q for q in ((0, 0), (n, 0), (n, n), (0, n))])
    off.append(np.abs((c - p.im["corners"]) * p.m).max())
    size.append(len(open(f"{src}/{i}.tif", "rb").read()) / 1e6)
    assert p.crs.to_epsg() == 4326 and json.loads(p.tags["TIFFTAG_IMAGEDESCRIPTION"]) == p.im
check("Corners by GDAL against the description", "< 0.01 m, EPSG:4326", f"{max(off):.1e} m", max(off) < 0.01)
check("Size of a file", "4 to 12 MB", f"{min(size):.1f} to {max(size):.1f} MB", 4 < min(size) and max(size) < 12.5)


def local_edges(p, step=0.5):
    """Points on outlines whose place in the image is known: runways and the like
    at ground level, and the coast on its quay wall, which leans by a known bit."""
    pts = []
    b, el = p.im["bearing_to_sensor_deg"] * D, p.im["grazing_deg"] * D
    k = np.tan(el) if p.im["kind"] == "sar" else -1 / np.tan(el)
    lean = np.array([np.sin(b), np.cos(b)]) * k
    for s in p.site["Shapes"]:
        if s["Kind"] in ("apron", "runway", "taxiway", "land") and s["Height"] < 3:
            q = np.array(s["Poly"])
            for a, c in zip(q, np.roll(q, -1, 0)):
                n = int(np.hypot(*(c - a)) / step) + 1
                pts.append(a + (c - a) * np.linspace(0, 1, n)[:, None] + s["Height"] * lean)
    e = np.concatenate(pts)
    x, y = p.pixel(e[:, 0], e[:, 1])
    k = (x > 40) & (y > 40) & (x < p.im["width"] - 40) & (y < p.im["width"] - 40)
    return e[k]


def shift_of(p):
    """Error of the image's place: the move that puts known outlines onto edges."""
    e = local_edges(p)
    if len(e) < 1500:
        return None
    e = e[np.random.default_rng(1).permutation(len(e))[:12000]]
    a = p.pix if p.im["kind"] == "optical" else np.log(gaussian_filter(p.pix, 2) + 1)
    a = gaussian_filter(a, 1.0)
    g = np.hypot(sobel(a, 0), sobel(a, 1))
    g = np.minimum(g, np.percentile(g, 97))
    r = np.arange(-8, 8.01, 0.5)
    score = np.zeros((len(r), len(r)))
    for i, de in enumerate(r):
        for j, dn in enumerate(r):
            x, y = p.pixel(e[:, 0] + de, e[:, 1] + dn)
            score[i, j] = map_coordinates(g, [y - 0.5, x - 0.5], order=1).mean()
    i, j = np.unravel_index(score.argmax(), score.shape)
    return np.array([r[i], r[j]]), score


found = {i: shift_of(p) for i, p in pics.items()}
errs = []
for i, f in found.items():
    if f is not None:
        errs.append(np.hypot(*(f[0] - by_id[i]["Shift"])))
        print(f"     {i} {pics[i].im['kind']:7} cloud {pics[i].im['cloud_fraction']:.2f} shift seen {f[0]} true {np.round(by_id[i]['Shift'], 2)}")
if not errs:
    sys.exit('no image with outlines to measure')
clear = [e for e, (i, f) in zip(errs, [(i, f) for i, f in found.items() if f is not None]) if pics[i].im["cloud_fraction"] < 0.1]
check("Shift of the image, measured from known outlines", "within 1 m of the true one", f"{np.median(clear):.2f} m typical, {max(clear):.2f} m at worst", np.median(clear) < 1)
sh = {k: np.array([s["Shift"] for s in shots if s["Image"]["kind"] == k]) for k in KIND}
ce = {k: np.percentile(np.hypot(*v.T), 90) for k, v in sh.items()}
check("CE90 of all images", "optical 3 to 5 m, SAR 1 to 2 m", f"{ce['optical']:.1f} m, {ce['sar']:.1f} m", 3 < ce["optical"] < 5.5 and 1 < ce["sar"] < 2.4)

# ---------------------------------------------------------------- the same place by both
for kind in ("port", "airfield", "ground"):
    ps = [p for p in pics.values() if p.shot["Site"] == kind and p.im["cloud_fraction"] < 0.06]
    pair = {}
    for p in ps:
        pair.setdefault(p.im["kind"], p)
    if len(pair) < 2:
        continue
    fig, axs = plt.subplots(1, 2, figsize=(9.6, 5))
    mid = np.mean([(np.mean(p.im["corners"], 0) - [p.site["Lon"], p.site["Lat"]]) * p.m for p in pair.values()], 0)
    for x, k in zip(axs, ("optical", "sar")):
        p = pair[k]
        x.imshow(grey(p.crop(*mid, 620, 900), k), cmap="gray", extent=[-620, 620, -620, 620], vmin=0, vmax=1)
        x.set_title(f"{'Optical' if k == 'optical' else 'SAR'}, {when(p.im['collected']):%d %b %H:%M} UTC", fontsize=9)
        b = p.im["bearing_to_sensor_deg"] * D
        x.annotate("", xy=(530 * np.sin(b) * 0.98, 530 * np.cos(b) * 0.98), xytext=(400 * np.sin(b), 400 * np.cos(b)), arrowprops={"arrowstyle": "simple,head_width=0.9,head_length=0.9", "fc": "white", "ec": "black", "lw": 1})
        x.set_xlabel("metres east")
    axs[0].set_ylabel("metres north")
    fig.suptitle(f"{pair['sar'].im['target']}: north up; the arrow points to the sensor", x=0.01, ha="left", fontsize=10, weight="bold")
    fig.tight_layout()
    save(fig, f"pair_{kind}", 20)

# ---------------------------------------------------------------- objects
want = ["container_ship", "bulk_carrier", "tanker", "ferry", "fishing_boat", "frigate", "airliner", "widebody", "transport", "turboprop", "helicopter", "fighter",
        "tractor_trailer", "box_truck", "car", "tracked_vehicle", "radar_vehicle", "bus"]
best = {}
for p in pics.values():
    for o in p.shot["Objects"]:
        key = (o["Class"], p.im["kind"])
        m = o["Length"] / p.im["gsd_m"]
        if o["Visible"] > 0.9 and min(o["X"], o["Y"], p.im["width"] - o["X"], p.im["width"] - o["Y"]) > m and o["Moving"] < 1:
            best.setdefault(key, (p, o))
show = [c for c in want if (c, "optical") in best and (c, "sar") in best][:8]
if show:
    fig, axs = plt.subplots(2, len(show), figsize=(1.45 * len(show), 3.4), squeeze=False)
    for j, c in enumerate(show):
        for i, k in enumerate(("optical", "sar")):
            p, o = best[(c, k)]
            r = int(max(o["Length"] * 0.75, 12) / p.im["gsd_m"])
            x, y = int(o["X"]), int(o["Y"])
            a = p.pix[max(0, y - r) : y + r, max(0, x - r) : x + r]
            axs[i, j].imshow(grey(a, k), cmap="gray", vmin=0, vmax=1, interpolation="nearest")
            axs[i, j].set(xticks=[], yticks=[])
            axs[i, j].spines[:].set_visible(False)
            if i == 0:
                axs[i, j].set_title(f"{c.replace('_', ' ')}\n{2 * r * p.im['gsd_m']:.0f} m wide", fontsize=7.5, weight="normal")
    axs[0, 0].set_ylabel("optical")
    axs[1, 0].set_ylabel("SAR")
    fig.suptitle("Objects, each cut out around the X and Y that the classifier gets", x=0.01, ha="left", fontsize=10, weight="bold")
    fig.tight_layout()
    save(fig, "objects", 32)

# ---------------------------------------------------------------- geolocation picture
i = min((i for i in found if found[i] is not None and pics[i].im["cloud_fraction"] < 0.1), key=lambda i: (pics[i].im["kind"] != "optical", pics[i].shot["Site"] != "airfield"), default=None)
if i:
    p, (d, score) = pics[i], found[i]
    fig, (a, b) = plt.subplots(1, 2, figsize=(10, 4.4), gridspec_kw={"width_ratios": [1.25, 1]})
    e = local_edges(p)
    x, y = p.pixel(e[:, 0], e[:, 1])
    k = (x > 200) & (y > 200) & (x < p.im["width"] - 200) & (y < p.im["width"] - 200)
    # A place where outlines meet.
    near = [((np.abs(x[k] - x[k][q]) < 80) & (np.abs(y[k] - y[k][q]) < 80)).sum() for q in range(0, k.sum(), 97)]
    q = np.argmax(near) * 97
    cx, cy, r = int(x[k][q]), int(y[k][q]), 90
    a.imshow(grey(p.pix[cy - r : cy + r, cx - r : cx + r], p.im["kind"]), cmap="gray", extent=[cx - r, cx + r, cy + r, cy - r], interpolation="nearest")
    a.plot(x, y, ".", ms=1.6, color=ORANGE, label="outlines by the file's transform")
    x2, y2 = p.pixel(e[:, 0] + d[0], e[:, 1] + d[1])
    a.plot(x2, y2, ".", ms=1.6, color=AQUA, label="moved by the measured shift")
    a.set(xlim=(cx - r, cx + r), ylim=(cy + r, cy - r), xlabel="pixels", ylabel="pixels", title=f"{p.im['target']}")
    a.legend(loc="upper center", bbox_to_anchor=(0.5, -0.13), ncol=2, markerscale=6)
    b.imshow(score.T, origin="lower", extent=[-8.25, 8.25, -8.25, 8.25], cmap="Blues")
    b.plot(*p.shot["Shift"], "+", color=ORANGE, ms=13, mew=2, label="true shift")
    b.set(xlabel="metres east", ylabel="metres north", title="How well outlines fit edges, by shift")
    b.legend(loc="upper center", bbox_to_anchor=(0.5, -0.13))
    fig.tight_layout()
    save(fig, "geolocation")

# ---------------------------------------------------------------- speckle
enl = []
for p in pics.values():
    if p.im["kind"] == "sar":
        a = p.pix[: p.pix.shape[0] // 40 * 40, : p.pix.shape[1] // 40 * 40] ** 2
        a = a.reshape(a.shape[0] // 40, 40, -1, 40)
        m, v = a.mean((1, 3)), a.var((1, 3))
        enl.append(np.percentile(m * m / v, 85))
check("Looks in even areas of SAR images (mean²/variance of power)", "3 (three looks)", ", ".join(f"{e:.2f}" for e in enl), all(2.3 < e < 3.6 for e in enl))

c = [p for p in pics.values() if p.im["cloud_fraction"] > 0.1]
if c:
    p = c[0]
    fig, a = plt.subplots(figsize=(6, 6.2))
    n = p.im["width"]
    k = n // 768
    a.imshow(grey(p.pix[: n // k * k, : n // k * k].reshape(n // k, k, n // k, k).mean((1, 3)), "optical"), cmap="gray")
    a.set(xticks=[], yticks=[], title=f"{p.im['target']}, {p.im['cloud_fraction']:.0%} cloud, sun {p.im['sun_elevation_deg']:.0f}° high in the {'south-east' if p.im['sun_azimuth_deg'] < 170 else 'south' if p.im['sun_azimuth_deg'] < 190 else 'south-west'}")
    save(fig, "cloud", 32)

with open(f"{src}/checks.md", "w") as f:
    f.write("| Check | Expected | Got |\n|---|---|---|\n")
    for w, e, g, ok in rows:
        f.write(f"| {w} | {e} | {g}{'' if ok else ' (**not as expected**)'} |\n")
sys.exit(0 if all(r[3] for r in rows) else 1)
