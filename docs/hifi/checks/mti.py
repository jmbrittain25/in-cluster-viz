#!/usr/bin/env python3
"""Checks of the MTI feed from the files of a run, joined with its truth.

    . ./.env.dev
    go run ./cmd/sim hifi -run runs/mti-check -duration 6h -speed 0 -fresh
    mkdir -p /tmp/mti && MTI_DUMP=/tmp/mti MTI_DUMP_SECONDS=7200 go test -run TestDump ./internal/hifi/mti
    python3 docs/hifi/checks/mti.py runs/mti-check /tmp/mti

The run gives the detections, the truth and the orbits. The dump gives what files
do not hold: every dwell and every chance to detect something. Only the plot of
RCS uses the simulator's own signature values; everything else is worked out here.
"""
import collections, json, os, sys
from concurrent.futures import ThreadPoolExecutor
import csv
import datetime as dt
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.colors import LinearSegmentedColormap
import numpy as np
import pyarrow.fs as fs
import pyarrow.parquet as pq
from scipy import stats

RUN, DUMP = sys.argv[1], sys.argv[2]
OUT = os.path.join(os.path.dirname(__file__), "..", "plots", "mti")
os.makedirs(OUT, exist_ok=True)
BLUE, ORANGE, AQUA, INK, GREY = "#257de0", "#f47230", "#00b894", "#191919", "#666666"
MODE = {"ground": BLUE, "maritime": AQUA, "air": ORANGE}
SEQ = LinearSegmentedColormap.from_list("blue", ["#f3f8fe", "#a9ccf5", "#257de0", "#0c3a75"])
plt.rcParams.update({"figure.dpi": 150, "savefig.dpi": 150, "font.size": 9, "axes.spines.top": False, "axes.spines.right": False,
                     "axes.edgecolor": "#c8c8c8", "axes.labelcolor": GREY, "xtick.color": GREY, "ytick.color": GREY, "text.color": INK,
                     "axes.titlesize": 10, "axes.titlelocation": "left", "axes.grid": True, "grid.color": "#ececec", "grid.linewidth": 0.7,
                     "axes.axisbelow": True, "legend.frameon": False, "lines.linewidth": 1.6})
W, E, S, N = 22, 37, 30, 41
A, F = 6378137.0, 1 / 298.257223563
E2 = F * (2 - F)
results = []


def note(what, expected, got):
    results.append((what, expected, got))
    print(f"{what:58s} expected {expected:28s} got {got}")


def save(fig, name):
    fig.savefig(os.path.join(OUT, name + ".png"), bbox_inches="tight", facecolor="white")
    plt.close(fig)
    if name == "dwells":  # thousands of see-through edges: 128 colours keep the file small
        from PIL import Image
        path = os.path.join(OUT, name + ".png")
        Image.open(path).convert("RGB").quantize(128).save(path, optimize=True)


def ecef(lon, lat, alt):
    lo, la = np.radians(lon), np.radians(lat)
    n = A / np.sqrt(1 - E2 * np.sin(la) ** 2)
    return np.stack([(n + alt) * np.cos(la) * np.cos(lo), (n + alt) * np.cos(la) * np.sin(lo), (n * (1 - E2) + alt) * np.sin(la)], -1)


def enu(lon, lat):
    lo, la = np.radians(lon), np.radians(lat)
    z = np.zeros_like(lo)
    return np.stack([np.stack([-np.sin(lo), np.cos(lo), z], -1),
                     np.stack([-np.sin(la) * np.cos(lo), -np.sin(la) * np.sin(lo), np.cos(la)], -1),
                     np.stack([np.cos(la) * np.cos(lo), np.cos(la) * np.sin(lo), np.sin(la)], -1)], -2)


# --- load -------------------------------------------------------------------
s3 = fs.S3FileSystem(endpoint_override=os.environ["S3_ENDPOINT"], scheme="http", access_key=os.environ["AWS_ACCESS_KEY_ID"],
                     secret_key=os.environ["AWS_SECRET_ACCESS_KEY"], region="us-east-1")
ROOT = os.environ["S3_BUCKET"] + "/" + RUN


def read(path):
    with s3.open_input_stream(path) as f:
        return f.read()


def table(folder):
    paths = sorted(x.path for x in s3.get_file_info(fs.FileSelector(f"{ROOT}/truth/{folder}")))
    parts = [pq.read_table(p, filesystem=s3).to_pydict() for p in paths]
    return {k: np.concatenate([np.asarray(p[k]) for p in parts if len(p[k])]) for k in parts[0]}


files = [x for x in s3.get_file_info(fs.FileSelector(f"{ROOT}/in/mti", recursive=True)) if x.type == fs.FileType.File]
with ThreadPoolExecutor(32) as pool:
    det = [json.loads(b) for b in pool.map(lambda x: read(x.path), files)]
det.sort(key=lambda d: d["id"])
sizes = np.array([x.size for x in files])
links, states = table("links"), table("states")
entities = {e["id"]: e for e in json.loads(read(f"{ROOT}/truth/entities.json"))}
behind = collections.defaultdict(list)
for i in np.flatnonzero(links["feed"] == "mti"):
    behind[links["id"][i]].append((links["entity"][i], links["note"][i]))
ms = lambda s: int(dt.datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp() * 1000 + 0.5)
for d in det:
    d["t"], d["due"] = ms(d["collected"]), ms(d["available"])
start = min(d["t"] for d in det) // 3600000 * 3600000
hours = (max(d["t"] for d in det) - start) / 3.6e6
print(f"{len(det)} files over {hours:.2f} h")

# True states at the time of each detection: cubic between the saved minutes.
T = states["t"].astype("datetime64[ms]").astype(np.int64)
order = np.lexsort((T, states["object"]))
rows = {}
for k in ("object", "lon", "lat", "alt", "ve", "vn", "vu", "heading_deg", "pitch_deg", "roll_deg", "phase", "type"):
    states[k] = states[k][order]
T = T[order]
names, first, count = np.unique(states["object"], return_index=True, return_counts=True)
span = {n: (a, a + c) for n, a, c in zip(names, first, count)}
POS = ecef(states["lon"], states["lat"], states["alt"].astype(float))
VEL = np.einsum("nji,nj->ni", enu(states["lon"], states["lat"]), np.stack([states["ve"], states["vn"], states["vu"]], -1).astype(float))


def truth(name, t):
    """Position, velocity and state row, or None when the minute held a turn."""
    a, b = span[name]
    i = a + np.searchsorted(T[a:b], t, side="right") - 1
    if i + 1 >= b or i < a:
        return None
    h = (T[i + 1] - T[i]) / 1000
    x = (t - T[i]) / 1000 / h
    p0, p1, v0, v1 = POS[i], POS[i + 1], VEL[i] * h, VEL[i + 1] * h
    # A turn or a stop within the minute: the states before and after disagree
    # with straight motion, and nothing says what happened between.
    # (The Earth's curve alone bends a minute of an airliner's way by 15 m.)
    far = 8 + 0.0015 * np.linalg.norm(p1 - p0)
    if np.linalg.norm(p1 - p0 - v0) > far or np.linalg.norm(p1 - p0 - v1) > far:
        return None
    p = (1 + 2 * x) * (1 - x) ** 2 * p0 + x * (1 - x) ** 2 * v0 + x * x * (3 - 2 * x) * p1 + x * x * (x - 1) * v1
    v = (6 * x * x - 6 * x) * p0 + (1 - 4 * x + 3 * x * x) * v0 + (6 * x - 6 * x * x) * p1 + (3 * x * x - 2 * x) * v1
    return p, v / h, i


# --- errors -----------------------------------------------------------------
err = collections.defaultdict(lambda: collections.defaultdict(list))
joined = []
kinds = collections.Counter()
for d in det:
    who = behind.get(d["id"], [])
    real = [w for w, _ in who if w]
    tag = who[0][1] if who else "?"
    kinds[tag or ("merged" if len(real) > 1 else "single")] += 1
    d["real"], d["tag"] = real, tag
    if len(real) != 1 or tag:
        continue
    x = truth(real[0], d["t"])
    if x is None:
        continue
    p, v, i = x
    q = d["position"]
    c = q["cov_ecef"]
    C = np.array([[c[0], c[1], c[2]], [c[1], c[3], c[4]], [c[2], c[4], c[5]]])
    e = ecef(np.float64(q["lon"]), np.float64(q["lat"]), np.float64(q["alt"])) - p
    los = p - np.array(d["platform"]["pos_ecef"])
    r = np.linalg.norm(los)
    los /= r
    m = d["mode"]
    layover = m != "air" and states["type"][i] == "air"
    k = "misplaced aircraft" if layover else m
    err[k]["nees"].append(e @ np.linalg.solve(C, e))
    err[k]["range"].append((d["range_m"] - r) / d["range_sigma_m"])
    err[k]["rate"].append((d["range_rate_mps"] - v @ los) / d["range_rate_sigma_mps"])
    err[k]["rate_raw"].append(d["range_rate_mps"] - v @ los)
    err[k]["cross"].append(d["cross_range_sigma_m"])
    err[k]["miss"].append(np.linalg.norm(e - (e @ p) * p / (p @ p)))
    # Aspect: the direction to the radar in body axes.
    R = enu(states["lon"][i], states["lat"][i])
    a = R @ -los
    head = np.radians(states["heading_deg"][i])
    joined.append((d, entities[real[0]], np.degrees(np.arctan2(a @ [np.cos(head), -np.sin(head), 0], a @ [np.sin(head), np.cos(head), 0])),
                   np.degrees(np.arcsin(a[2])), i, r))

fig, ax = plt.subplots(2, 3, figsize=(10, 5.6), sharey="row")
for j, m in enumerate(MODE):
    n = np.array(err[m]["nees"])
    x = np.linspace(0.02, 18, 300)
    ax[0, j].hist(np.clip(n, 0, 17.9), bins=np.arange(0, 18.5, 0.5), density=True, color=MODE[m], alpha=0.55, rwidth=0.92)
    ax[0, j].plot(x, stats.chi2.pdf(x, 3), color=INK)
    ax[0, j].set_title(f"{m}: median {np.median(n):.2f} of {len(n)}")
    ax[0, j].set_xlabel("squared position error over covariance (NEES)")
    z = np.array(err[m]["rate"])
    x = np.linspace(-5, 5, 300)
    ax[1, j].hist(np.clip(z, -4.99, 4.99), bins=np.linspace(-5, 5, 51), density=True, color=MODE[m], alpha=0.55, rwidth=0.92)
    ax[1, j].plot(x, stats.norm.pdf(x), color=INK)
    ax[1, j].set_title(f"range rate: sd {z.std():.2f}; raw rms {np.sqrt(np.mean(np.square(err[m]['rate_raw']))):.2f} m/s")
    ax[1, j].set_xlabel("range rate error over its sigma")
    near = n[n < stats.chi2.ppf(.999, 3)]
    note(f"NEES, {m}, median of {len(n)}", "2.37", f"{np.median(n):.2f}")
    note(f"  mean within the 99.9% ellipsoid, {m}", "2.98", f"{near.mean():.2f}")
    note(f"  share beyond the 99.9% ellipsoid, {m}", "0.001", f"{1 - len(near) / len(n):.4f}")
    note(f"  within 95% ellipsoid, {m}", "0.95", f"{np.mean(n < stats.chi2.ppf(.95, 3)):.3f}")
    note(f"  range error / sigma, {m}", "rms 1", f"{np.sqrt(np.mean(np.square(err[m]['range']))):.2f}")
    note(f"  range rate error / sigma, {m}", "rms 1", f"{np.sqrt(np.mean(np.square(z))):.2f}")
    note(f"  horizontal miss, {m}", "", f"median {np.median(err[m]['miss']):.0f} m, 95% {np.percentile(err[m]['miss'], 95):.0f} m")
ax[0, 0].set_ylabel("share per unit"); ax[1, 0].set_ylabel("share per unit")
fig.suptitle("Errors against the stated covariance (black: theory)", x=0.07, ha="left", fontsize=11)
fig.tight_layout()
save(fig, "errors")
if err["misplaced aircraft"]["nees"]:
    note("aircraft put on the ground by a ground or maritime dwell", "few", f"{len(err['misplaced aircraft']['nees'])} of {len(det)}")
for k, v in sorted(kinds.items()):
    note(f"files: {k}", "", f"{v} ({100 * v / len(det):.2f}%)")
still = collections.Counter()
for d in det:
    for w in d["real"]:
        if d["tag"]:
            continue
        a, b = span[w]
        i = min(a + np.searchsorted(T[a:b], d["t"], side="right") - 1, b - 2)
        # Standing at both ends of the minute, at the same place.
        if np.linalg.norm(VEL[i]) < 0.05 and np.linalg.norm(VEL[i + 1]) < 0.05 and np.linalg.norm(POS[i + 1] - POS[i]) < 0.5:
            still[states["phase"][i]] += 1
note("detections of standing entities (not counting turning parts)", "0", str(sum(still.values())) + (f" {dict(still)}" if still else ""))
note("file size", "2 to 4 kB", f"mean {sizes.mean():.0f}, 95% {np.percentile(sizes, 95):.0f}, most {sizes.max()} bytes")

# --- when, how often, how late ----------------------------------------------
fig, ax = plt.subplots(1, 3, figsize=(11, 3.4))
t = np.array([d["t"] for d in det])
b = np.arange(0, hours + 1 / 6, 1 / 6)
for m in MODE:
    c, _ = np.histogram((np.array([d["t"] for d in det if d["mode"] == m]) - start) / 3.6e6, b)
    ax[0].plot(b[:-1] + 1 / 12, c / 600, color=MODE[m], label=m)
ax[0].set(xlabel="hours since the start", ylabel="detections a second, 10 min means", title="Rate by mode", ylim=(0, None)); ax[0].set_ylim(0, ax[0].get_ylim()[1] * 1.3); ax[0].legend(fontsize=8, ncol=3, loc="upper center")
sec, per = np.unique(t // 1000, return_counts=True)
note("detections a second", "about 5", f"mean {len(det) / hours / 3600:.2f}, busiest second {per.max()}")
note("files in 72 h at this rate", "1.0 to 1.5 million", f"{len(det) / hours * 72 / 1e6:.2f} million")
seen = collections.defaultdict(list)
for d in det:
    if not d["tag"]:
        for w in d["real"]:
            seen[w].append(d["t"])
gap = collections.defaultdict(list)
moving = collections.Counter()
for w, v in seen.items():
    a, bb = span[w]
    tm, sp = T[a:bb], np.linalg.norm(VEL[a:bb], axis=1)
    moving[entities[w]["kind"]] += 1
    v = np.array(v)
    for p, q in zip(v[:-1], v[1:]):
        w0 = sp[(tm >= p) & (tm <= q)]
        if len(w0) == 0 or w0.min() > 0.5:  # it kept moving
            gap[entities[w]["kind"]].append((q - p) / 60000)
for k in MODE:
    g = np.sort(gap[k])
    if len(g):
        ax[1].plot(g, np.linspace(0, 1, len(g)), color=MODE[k], label=k)
        note(f"time between detections while moving, {k}", "a few minutes", f"median {np.median(g):.1f}, mean {g.mean():.1f}, 90% {np.percentile(g, 90):.1f} min")
ax[1].set(xscale="log", xlim=(0.05, 200), xlabel="minutes to the next detection", ylabel="share of gaps up to this", title="Revisit of an entity on the move")
ax[1].set_xticks([0.1, 1, 10, 100], ["0.1", "1", "10", "100"]); ax[1].legend(fontsize=8)
late = np.array([d["due"] - d["t"] for d in det]) / 1000
ax[2].hist(np.clip(late, 0, 31), bins=np.arange(0, 32, 0.5), color=BLUE, rwidth=0.9, log=True)
ax[2].set(xlabel="seconds from collection to delivery", ylabel="files", title=f"Latency: median {np.median(late):.1f} s, 95% {np.percentile(late, 95):.1f} s")
note("latency", "2 to 8 s, rarely up to 30", f"2.5% {np.percentile(late, 2.5):.1f}, median {np.median(late):.1f}, 97.5% {np.percentile(late, 97.5):.1f}, most {late.max():.1f} s")
fig.tight_layout(); save(fig, "rates")

# --- probability of detection -----------------------------------------------
ch = list(csv.DictReader(open(DUMP + "/chances.csv")))
col = lambda k: np.array([float(c[k]) for c in ch])
hit = np.array([c["detected"] == "true" for c in ch])
masked = np.array([c["masked"] == "true" for c in ch])
mode, cls = np.array([c["mode"] for c in ch]), np.array([c["class"] for c in ch])
rate, energy, rng, kept = np.abs(col("rate")), col("energy"), col("range_m") / 1000, col("kept")
fig, ax = plt.subplots(1, 3, figsize=(11, 3.5), sharey=True)


def curve(a, x, use, edges, color, label):
    mid, p, n = [], [], []
    for lo, hi in zip(edges[:-1], edges[1:]):
        k = use & (x >= lo) & (x < hi)
        if k.sum() >= 25:
            mid.append((lo + hi) / 2); p.append(hit[k].mean()); n.append(k.sum())
    p, n = np.array(p), np.array(n)
    if len(p):
        a.errorbar(mid, p, np.sqrt(p * (1 - p) / n), color=color, label=label, marker="o", ms=4, capsize=0)
    return mid, p


sets = [("vehicles", (mode == "ground") & np.isin(cls, ["car", "pickup", "box_truck", "bus", "tractor_trailer", "tracked_vehicle", "radar_vehicle"]), BLUE),
        ("small boats", (mode == "maritime") & np.isin(cls, ["fishing_boat", "fast_boat"]), AQUA), ("aircraft", mode == "air", ORANGE)]
for name, use, c in sets:
    k = use & ~masked & (rng < 2200)
    curve(ax[0], rate, k, [0, .5, 1, 1.5, 2, 3, 4, 5, 6, 8, 10, 13, 16, 20, 25, 30, 35, 40, 45], c, name)
ax[0].set(xlabel="radial speed, m/s", ylabel="share detected", title="Slow in range rate: lost in clutter", ylim=(0, 1.02)); ax[0].legend(fontsize=8)
for name, use, c in sets:
    curve(ax[1], rng, use & ~masked & (rate > np.where(mode == "air", 45, 5)), np.arange(1000, 3300, 200), c, name)
ax[1].set(xlabel="slant range, km", title="Fast enough, by distance")


def marcum(n, snr, limit):
    k = np.arange(400)[:, None]
    snr = np.minimum(snr, 200)
    return (stats.poisson.pmf(k, snr) * stats.gamma.sf(limit, n + k)).sum(0)


snr = 10 * np.log10(np.maximum(energy, 1e-3))
for name, use, c in sets:
    # Only the detector: past the clutter notch and past the gates on speed.
    curve(ax[2], snr, use & ~masked & (rate > np.where(mode == "air", 46, 8)) & (rate < np.where(mode == "air", 440, 43)), np.arange(8, 32, 1.0), c, name)
x = np.linspace(8, 32, 100)
looks = {"ground": 72, "air": 60}
for (m, n), style in zip(looks.items(), ("-", "--")):
    lim = stats.gamma.isf(2e-10, n)
    ax[2].plot(x, marcum(n, 10 ** (x / 10), lim), color=INK, ls=style, lw=1.2, label=f"Marcum, {n} looks")
ax[2].set(xlabel="energy over noise and clutter, dB", title="Against theory at Pfa 2e-10"); ax[2].legend(fontsize=8)
k = (mode == "air") & (rate > 46) & (rate < 440)
note("detections of aircraft past the gates", "Marcum sum " + f"{marcum(60, energy[k], stats.gamma.isf(2e-10, 60)).sum():.0f}", str(hit[k].sum()))
fig.tight_layout(); save(fig, "detection")

# --- RCS against aspect ------------------------------------------------------
fig, ax = plt.subplots(1, 3, figsize=(11, 3.5))
asp, rcs = np.abs(col("aspect")), 10 * np.log10(np.maximum(col("rcs"), 1e-4))
for a, (c, title) in zip(ax, [("tractor_trailer", "Tractor-trailer"), ("fishing_boat", "Fishing boat"), ("airliner", "Airliner")]):
    pts = [(abs(z), d["rcs_dbsm"]) for d, e, z, el, i, r in joined if e["class"] == c]
    if not pts:
        continue
    pts = np.array(pts)
    a.scatter(pts[::max(1, len(pts) // 1500), 0], pts[::max(1, len(pts) // 1500), 1], s=6, color="#a9ccf5", lw=0, label="files")
    ed = np.arange(0, 181, 10)
    mid = (ed[:-1] + ed[1:]) / 2
    f = [np.median(pts[(pts[:, 0] >= lo) & (pts[:, 0] < lo + 10), 1]) if ((pts[:, 0] >= lo) & (pts[:, 0] < lo + 10)).sum() > 8 else np.nan for lo in ed[:-1]]
    k = (cls == c) & hit
    g = [np.median(rcs[k & (asp >= lo) & (asp < lo + 10)]) if (k & (asp >= lo) & (asp < lo + 10)).sum() > 8 else np.nan for lo in ed[:-1]]
    a.plot(mid, f, color=BLUE, marker="o", ms=4, label="files, median")
    a.plot(mid, g, color=INK, ls="--", label="signature model, when detected")
    a.set(xlabel="aspect from the nose, degrees", title=title, xticks=[0, 45, 90, 135, 180])
ax[0].set_ylabel("RCS, dBsm"); ax[0].set_ylim(None, 45); ax[0].legend(fontsize=8, loc="upper center")
fig.tight_layout(); save(fig, "rcs_aspect")

# --- profiles ----------------------------------------------------------------
want = ["car", "tractor_trailer", "tracked_vehicle", "fishing_boat", "frigate", "container_ship", "airliner", "helicopter", "fighter"]
fig, ax = plt.subplots(3, 3, figsize=(11, 7.2))
ratio = collections.defaultdict(list)
for d, e, z, el, i, r in joined:
    h, long = d["hrr"], None
    p = np.array(h["profile_dbsm"])
    above = np.flatnonzero(p > h["noise_dbsm"] + 6.6)
    zz, ee = np.radians(z), np.radians(el)
    true = (abs(np.cos(zz)) * e["length_m"] + abs(np.sin(zz)) * e["width_m"]) * np.cos(ee) + e["height_m"] * np.sin(ee)
    if d["snr_db"] > 30 and len(above):
        ratio[d["mode"]].append((true, (above[-1] - above[0] + 1) * h["bin_m"]))
# The dump has the exact truth at the moment of each look, which one state a
# minute cannot give for a vehicle that brakes.
exact = []
for line in open(DUMP + "/files.jsonl"):
    if line.strip():
        o = json.loads(line)
        if len(o["truth"]) == 1 and not o["note"]:
            q, d = o["truth"][0], o["file"]
            e = {"class": q["class"], "pos": q["pos"], "kind": q["domain"], "length_m": q["length"], "width_m": q["width"], "height_m": q["height"]}
            exact.append((d, e, q["az"], q["el"], 0, np.linalg.norm(np.array(q["pos"]) - np.array(d["platform"]["pos_ecef"]))))
for m in MODE:  # the same check for all vehicles, not only for those that move evenly
    n = []
    for d, e, z, el, i, r in exact:
        if d["mode"] == m and (e["kind"] == "air") == (m == "air"):
            q, c = d["position"], d["position"]["cov_ecef"]
            x = ecef(np.float64(q["lon"]), np.float64(q["lat"]), np.float64(q["alt"])) - np.array(e["pos"])
            n.append(x @ np.linalg.solve(np.array([[c[0], c[1], c[2]], [c[1], c[3], c[4]], [c[2], c[4], c[5]]]), x))
    n = np.array(n)
    note(f"NEES from the dump, {m}: median of {len(n)}", "2.37", f"{np.median(n):.2f}, {np.mean(n < stats.chi2.ppf(.95, 3)):.3f} within 95%, {np.mean(n > stats.chi2.ppf(.999, 3)):.4f} beyond 99.9%")
for a, c in zip(ax.flat, want):
    best = [x for x in exact if x[1]["class"] == c and x[0]["mode"] == x[1]["kind"]]
    a.set_title(e_title := c.replace("_", " "))
    if not best:
        continue
    d, e, z, el, i, r = sorted(best, key=lambda x: -x[0]["snr_db"])[len(best) // 10]
    h = d["hrr"]
    x = (np.arange(len(h["profile_dbsm"])) - h["ref_bin"]) * h["bin_m"] + d["range_m"] - r
    zz, ee = np.radians(z), np.radians(el)
    half = ((abs(np.cos(zz)) * e["length_m"] + abs(np.sin(zz)) * e["width_m"]) * np.cos(ee)) / 2
    top = e["height_m"] * np.sin(ee)
    lo, hi = (-half - top, half) if d["mode"] != "air" else (-half - top / 2, half + top / 2)
    a.axvspan(lo, hi, color="#e9e9e9", lw=0)
    a.plot(x, h["profile_dbsm"], color=MODE[d["mode"]], lw=1)
    a.axhline(h["noise_dbsm"], color=GREY, lw=0.8, ls=":")
    a.set_title(f"{e_title}: aspect {abs(z):.0f}°, elevation {el:.0f}°, SNR {d['snr_db']:.0f} dB")
for a in ax[-1]:
    a.set_xlabel("range from the reference point, m")
for a in ax[:, 0]:
    a.set_ylabel("dBsm in a bin")
fig.suptitle("Range profiles from files. Grey: where the true outline lies. Dotted: mean noise", x=0.05, ha="left", fontsize=11)
fig.tight_layout(); save(fig, "profiles")
for m, v in ratio.items():
    v = np.array(v)
    note(f"extent seen / true extent at SNR over 30 dB, {m}", "up to 1", f"median {np.median(v[:, 1] / v[:, 0]):.2f}, 90% {np.percentile(v[:, 1] / v[:, 0], 90):.2f} (n = {len(v)})")

# --- coverage, from the published orbits only ---------------------------------
sets_ = sorted(x.path for x in s3.get_file_info(fs.FileSelector(f"{ROOT}/in/orbits")))
omm = [o for o in json.loads(read(sets_[0])) if o["OBJECT_NAME"].startswith("MTI")]
mu, J2, RE = 3.986004418e14, 1.08262998905e-3, 6378137.0


def fly(o, sec, epoch):
    """Circular motion with the drift of the node by J2."""
    n = float(o["MEAN_MOTION"]) * 2 * np.pi / 86400
    a = (mu / n ** 2) ** (1 / 3)
    inc = np.radians(float(o["INCLINATION"]))
    k = 1.5 * J2 * (RE / a) ** 2 * n
    u = np.radians(float(o["ARG_OF_PERICENTER"]) + float(o["MEAN_ANOMALY"])) + (n + k * (2 - 2.5 * np.sin(inc) ** 2)) * sec
    node = np.radians(float(o["RA_OF_ASC_NODE"])) - k * np.cos(inc) * sec
    d = (epoch - dt.datetime(2000, 1, 1, 12, tzinfo=dt.timezone.utc)).total_seconds() / 86400
    node = node - np.radians(280.46061837 + 360.98564736629 * d) - 7.2921159e-5 * sec
    x, y, z = np.cos(u), np.sin(u) * np.cos(inc), np.sin(u) * np.sin(inc)
    return a * np.stack([x * np.cos(node) - y * np.sin(node), x * np.sin(node) + y * np.cos(node), z], -1)


sec = np.arange(0, 86400, 30.0)
lon, lat = np.meshgrid(np.arange(W + .25, E, .5), np.arange(S + .25, N, .5))
G, U = ecef(lon.ravel(), lat.ravel(), 0.0), enu(lon.ravel(), lat.ravel())[:, 2]
seen_by = np.zeros((len(sec), len(G)), np.int8)
for o in omm:
    ep = dt.datetime.fromisoformat(o["EPOCH"]).replace(tzinfo=dt.timezone.utc)
    p, q = fly(o, sec, ep), fly(o, sec + 1, ep)
    near = np.linalg.norm(p - G.mean(0), axis=1) < 4.3e6
    v = (q - p)[near]
    v /= np.linalg.norm(v, axis=1)[:, None]
    los = G[None] - p[near][:, None]
    dist = np.linalg.norm(los, axis=2)
    graz = np.degrees(np.arcsin(-(los * U[None]).sum(2) / dist))
    u, sg, rise = (los * v[:, None]).sum(2) / dist, np.sin(np.radians(graz)), (v[:, None] * U[None]).sum(2)
    across = 1 - rise ** 2 - ((u + sg * rise) / np.cos(np.radians(graz))) ** 2  # squared share of the velocity across the look
    seen_by[near] += (graz > 6) & (graz < 70) & (across > np.cos(np.radians(67)) ** 2)
on = seen_by > 0
fig, ax = plt.subplots(1, 3, figsize=(11.5, 3.5), gridspec_kw={"width_ratios": [1.25, 1.3, 1]})
im = ax[0].pcolormesh(lon, lat, 100 * on.mean(0).reshape(lon.shape), cmap=SEQ, vmin=60, vmax=100)
ax[0].set_aspect(1 / np.cos(np.radians(35.5))); ax[0].grid(False)
ax[0].set(xlabel="longitude, °E", ylabel="latitude, °N", title="Share of a day in view, %"); fig.colorbar(im, ax=ax[0], shrink=0.8)
ax[1].fill_between(sec / 3600, seen_by.mean(1), step="mid", color=BLUE, lw=0)
ax[1].set(xlim=(0, 24), xlabel="hours since the first orbits", ylabel="satellites", title="Satellites that see a place, mean of region")
gaps = []
for j in range(on.shape[1]):
    z = np.flatnonzero(np.diff(np.concatenate([[1], on[:, j].astype(int), [1]])))
    gaps += list((z[1::2] - z[::2]) * 0.5)
gaps = np.array(gaps)
ax[2].hist(gaps, bins=np.arange(0, max(gaps) + 1, 1), color=BLUE, rwidth=0.9, weights=np.full(len(gaps), 1 / on.shape[1]))
ax[2].set(xlabel="length of a gap, minutes", ylabel="gaps a day at one place", title=f"Gaps: mean {gaps.mean():.1f}, longest {gaps.max():.0f} min")
fig.tight_layout(); save(fig, "coverage")
note("share of time a place is in view (own orbit model)", "most, with gaps", f"mean {on.mean():.3f}, worst place {on.mean(0).min():.3f}, {seen_by.mean():.2f} satellites")
note("gaps", "", f"mean {gaps.mean():.1f} min, longest {gaps.max():.1f} min, {len(gaps) / on.shape[1]:.0f} a day")

# --- one minute of dwells -----------------------------------------------------
dw = list(csv.DictReader(open(DUMP + "/dwells.csv")))
fig, ax = plt.subplots(1, 3, figsize=(11.5, 3.4), sharey=True)
cells = list(csv.DictReader(open(DUMP + "/cells.csv")))
cl = np.array([[float(c["lon"]), float(c["lat"]), float(c["land"])] for c in cells])
t0 = 1800
for a, m in zip(ax, MODE):
    a.scatter(cl[cl[:, 2] >= .5, 0], cl[cl[:, 2] >= .5, 1], s=5, marker="s", color="#e6e6e6", lw=0)
    k = [d for d in dw if d["mode"] == m and t0 <= float(d["t"]) < t0 + 60]
    for d in k:
        c = np.array(d["corners"].split(), float).reshape(-1, 2)
        a.fill(c[:, 0], c[:, 1], fc=MODE[m] + "33", ec=MODE[m], lw=0.7)
    a.set(xlim=(W, E), ylim=(S, N), title=f"{m}: {len(k)} dwells by {len(set(d['sat'] for d in k))} satellites", xlabel="longitude, °E")
    a.set_aspect(1 / np.cos(np.radians(35.5))); a.grid(False)
ax[0].set_ylabel("latitude, °N")
fig.tight_layout(); save(fig, "dwells")
per = collections.defaultdict(list)
for d in dw:
    per[(d["mode"], d["lon"], d["lat"])].append(float(d["t"]))
for m in MODE:
    g = np.concatenate([np.diff(v) for k, v in per.items() if k[0] == m]) / 60
    note(f"time between dwells aimed at one cell, {m}", "", f"median {np.median(g):.1f}, 90% {np.percentile(g, 90):.1f} min")
busy = collections.Counter(int(float(d["t"])) for d in dw)
note("dwells a second", "", f"mean {len(dw) / (max(float(d['t']) for d in dw)):.1f}, most {max(busy.values())}")

with open(os.path.join(DUMP, "results.md"), "w") as f:
    f.write("| Check | Expected | Got |\n|---|---|---|\n" + "".join(f"| {a.strip()} | {b} | {c} |\n" for a, b, c in results))
