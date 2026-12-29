#!/usr/bin/env python3
"""Checks the self reports and the image classifications of a run against the truth.

    . ./.env.dev
    go run ./cmd/sim hifi -run runs/reports-check -duration 12h -speed 0 -fresh
    mkdir -p /tmp/reports
    REPORTS_DUMP=/tmp/reports go test -run Dump ./internal/hifi/selfreport ./internal/hifi/classify
    python3 docs/hifi/checks/reports.py runs/reports-check /tmp/reports

It reads the files as a tracker would and joins them with truth/links and
truth/states; what a run cannot show (missed objects, unheard ships) comes from
the dump of the second command, and so do three days of classification files,
which would else need hours of drawing images. Needs numpy, matplotlib and pyarrow.
"""
import json, os, sys
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from pathlib import Path

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
import pyarrow as pa
import pyarrow.fs as pafs
import pyarrow.parquet as pq

RUN, DUMP = sys.argv[1].strip("/"), Path(sys.argv[2])
OUT = Path(__file__).resolve().parent.parent / "plots" / "reports"
BLUE, ORANGE, AQUA, INK, MUTED, GRID = "#257de0", "#f47230", "#00b894", "#191919", "#666666", "#e4e4e4"
plt.rcParams.update({"figure.facecolor": "white", "savefig.dpi": 150, "font.size": 9.5, "axes.edgecolor": "#bbbbbb", "axes.labelcolor": MUTED,
                     "xtick.color": MUTED, "ytick.color": MUTED, "axes.titlesize": 10.5, "axes.titlelocation": "left", "axes.titlecolor": INK,
                     "axes.spines.top": False, "axes.spines.right": False, "axes.grid": True, "grid.color": GRID, "axes.axisbelow": True, "legend.frameon": False})

endpoint = os.environ["S3_ENDPOINT"].removeprefix("http://").removeprefix("https://")
fs = pafs.S3FileSystem(access_key=os.environ["AWS_ACCESS_KEY_ID"], secret_key=os.environ["AWS_SECRET_ACCESS_KEY"], endpoint_override=endpoint, scheme="http", region="us-east-1")
ROOT = os.environ["S3_BUCKET"] + "/" + RUN + "/"
A, E2 = 6378137.0, 6.69437999014e-3


def read(path):
    with fs.open_input_stream(path) as f:
        return f.read()


def feed(name):
    keys = [i.path for i in fs.get_file_info(pafs.FileSelector(ROOT + "in/" + name, recursive=True, allow_not_found=True)) if i.is_file]
    with ThreadPoolExecutor(32) as p:
        return list(p.map(lambda k: json.loads(read(k)), keys))


def table(name, columns):
    paths = sorted(i.path for i in fs.get_file_info(pafs.FileSelector(ROOT + "truth/" + name)) if i.is_file)
    return pa.concat_tables(pq.read_table(pa.BufferReader(read(p)), columns=columns) for p in paths)


def seconds(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()


def metres(lon0, lat0, lon, lat):
    """East and north from one place to another near it, on the ellipsoid."""
    s = np.sin(np.radians(lat0))
    w = np.sqrt(1 - E2 * s * s)
    return np.radians(lon - lon0) * np.cos(np.radians(lat0)) * A / w, np.radians(lat - lat0) * A * (1 - E2) / w**3


def local_cov(p):
    c = p["cov_ecef"]
    m = np.array([[c[0], c[1], c[2]], [c[1], c[3], c[4]], [c[2], c[4], c[5]]])
    so, co = np.sin(np.radians(p["lon"])), np.cos(np.radians(p["lon"]))
    sa, ca = np.sin(np.radians(p["lat"])), np.cos(np.radians(p["lat"]))
    r = np.array([[-so, co, 0], [-sa * co, -sa * so, ca], [ca * co, ca * so, sa]])
    return r @ m @ r.T


rows = []


def check(what, expected, got):
    rows.append((what, expected, got))
    print(f"| {what} | {expected} | {got} |")


def save(fig, name):
    fig.tight_layout()
    fig.savefig(OUT / name)
    plt.close(fig)


reports = feed("self_reports")
classified = [json.loads(x) for x in open(DUMP / "classified.jsonl")]
entities = {e["id"]: e for e in json.loads(read(ROOT + "truth/entities.json"))}
links = defaultdict(list)
t = table("links", ["id", "feed", "entity", "note"]).to_pydict()
for i, f, e, n in zip(t["id"], t["feed"], t["entity"], t["note"]):
    if f in ("self_reports", "classification"):
        links[i].append((e, n))
st = table("states", ["object", "t", "lon", "lat", "alt", "ve", "vn", "vu", "phase", "heading_deg"])
obj = st["object"].cast(pa.string()).to_numpy(zero_copy_only=False)
phase = st["phase"].cast(pa.string()).to_numpy(zero_copy_only=False)
S = {k: st[k].to_numpy() for k in ("lon", "lat", "alt", "ve", "vn", "vu", "heading_deg")}
T = st["t"].cast(pa.int64()).to_numpy() / 1000
order = np.lexsort((T, obj))
names, first = np.unique(obj[order], return_index=True)
where = {n: order[a:b] for n, a, b in zip(names, first, list(first[1:]) + [len(order)])}


def true_at(e, when):
    """Truth between two minutes by a cubic through both places and velocities.
    Also how far a straight line would have missed, as a sign of turns."""
    idx = where[e]
    j = int(np.searchsorted(T[idx], when, side="right")) - 1
    if j < 0 or j + 1 >= len(idx):
        return None
    a, b = idx[j], idx[j + 1]
    h, u = T[b] - T[a], (when - T[a]) / (T[b] - T[a])
    east, north = metres(S["lon"][a], S["lat"][a], S["lon"][b], S["lat"][b])
    h01, h10, h11 = u * u * (3 - 2 * u), u * (1 - u) ** 2 * h, u * u * (u - 1) * h
    x, y, z = (h01 * d + h10 * S[v][a] + h11 * S[v][b] for d, v in ((east, "ve"), (north, "vn"), (S["alt"][b] - S["alt"][a], "vu")))
    jerk = np.hypot(S["ve"][b] - S["ve"][a], S["vn"][b] - S["vn"][a])
    # The velocity between the minutes must fit the path, or something happened there.
    odd = np.hypot(east / h - (S["ve"][a] + S["ve"][b]) / 2, north / h - (S["vn"][a] + S["vn"][b]) / 2)
    s = np.sin(np.radians(S["lat"][a]))
    w = np.sqrt(1 - E2 * s * s)
    return S["lon"][a] + np.degrees(x * w / A / np.cos(np.radians(S["lat"][a]))), S["lat"][a] + np.degrees(y * w**3 / A / (1 - E2)), S["alt"][a] + z, jerk + 10 * odd, a


# ---------- self reports ----------
span = T.max() - T.min()
print(f"{len(reports)} reports and {len(classified)} classifications in {span/3600:.0f} h\n\n| Check | Expected | Got |\n|---|---|---|")
check("self reports per second", "0.5 to 1", f"{len(reports)/span:.2f}")
d2, up, by_entity, delay = defaultdict(list), defaultdict(list), defaultdict(list), defaultdict(list)
wrong_status = 0
for r in reports:
    e, note = links[r["id"]][0]
    wrong_status += note == "status_wrong"
    r["t"], r["e"] = seconds(r["collected"]), e
    by_entity[e].append(r)
    way = "satellite" if r["sensor"].startswith("RELAY") else "fleet" if r["system"] == "FLEET" else "station"
    delay[way].append(seconds(r["available"]) - r["t"])
    tr = true_at(e, r["t"])
    if tr is None or tr[3] > 1.5:
        continue  # turning or changing speed: the minutes of the truth do not tell the place well enough
    x = np.array(metres(tr[0], tr[1], r["position"]["lon"], r["position"]["lat"]))
    c = local_cov(r["position"])
    d2[r["system"]].append(x @ np.linalg.solve(c[:2, :2], x))
    if r["system"] != "AIS":
        up[r.get("altitude_source", r["status"] if r["system"] == "ADS-B" else "fleet")].append((r["position"]["alt"] - tr[2], np.sqrt(c[2, 2])))
for k, v in sorted(d2.items()):
    check(f"{k}: mean squared horizontal error over stated ({len(v)} reports)", "2.00", f"{np.mean(v):.2f}")
    check(f"{k}: inside the stated 95 % ellipse", "95 %", f"{100*np.mean(np.array(v) < 5.991):.1f} %")
for k, v in sorted(up.items()):
    v = np.array(v)
    check(f"height, {k}: rms error / rms stated", "1", f"{np.sqrt(np.mean(v[:,0]**2)):.1f} m / {np.sqrt(np.mean(v[:,1]**2)):.1f} m")
ais = [r for r in reports if r["system"] == "AIS"]
off = np.array([r["position"]["lat"] * 600000 for r in ais])
check("AIS latitudes on the 1/10,000 minute grid", "all", f"{100*np.mean(np.abs(off-np.round(off)) < 0.07):.1f} %")
sog = np.array([r["speed_mps"] * 3600 / 1852 * 10 for r in ais])
check("AIS speeds in whole tenths of a knot", "all", f"{100*np.mean(np.abs(sog-np.round(sog)) < 0.02):.1f} %")
grid = np.array([(r["position"]["lat"] / (6 if o == 0 else 360 / 59)) * 131072 for r in reports if r["system"] == "ADS-B" and r["status"] == "airborne" for o in (0, 1)]).reshape(-1, 2)
if len(grid):
    check("ADS-B latitudes on the even or odd CPR grid", "all", f"{100*np.mean(np.min(np.abs(grid-np.round(grid)), axis=1) < 0.01):.1f} %")
check("AIS class A status out of date", "a few %", f"{100*wrong_status/max(1,sum('status' in r for r in ais)):.1f} %")

fig, ax = plt.subplots(1, 3, figsize=(12, 3.9))
x = np.linspace(0, 12, 200)
for (k, v), col in zip(sorted(d2.items()), (AQUA, BLUE, ORANGE)):
    v = np.sort(v)
    ax[0].plot(v, np.arange(1, len(v) + 1) / len(v), color=col, lw=2, label=k)
ax[0].plot(x, 1 - np.exp(-x / 2), "--", color=INK, lw=1.2, label="theory (χ², 2 degrees)")
ax[0].set(xlim=(0, 10), ylim=(0, 1), xlabel="squared error / stated variance", ylabel="share of reports below", title="Errors are as large as stated")
ax[0].legend(loc="lower right")
still = [v for v in by_entity.values() if v[0]["system"] == "AIS"]
def spread(v):
    e, n = metres(v[0]["position"]["lon"], v[0]["position"]["lat"], np.array([r["position"]["lon"] for r in v]), np.array([r["position"]["lat"] for r in v]))
    return np.max(np.hypot(e, n))
moored = [v for v in still if len(v) > 15 and spread(v) < 25]
if moored:
    v = max(moored, key=len)
    lon0, lat0 = np.mean([r["position"]["lon"] for r in v]), np.mean([r["position"]["lat"] for r in v])
    lon0, lat0 = round(lon0 * 600000) / 600000, round(lat0 * 600000) / 600000
    e, n = metres(lon0, lat0, np.array([r["position"]["lon"] for r in v]), np.array([r["position"]["lat"] for r in v]))
    fine = metres(lon0, lat0, lon0 + 1 / 600000, lat0 + 1 / 600000)
    lim = 4
    ax[1].set_xticks(np.arange(-30, 31) * fine[0], minor=True); ax[1].set_yticks(np.arange(-30, 31) * fine[1], minor=True)
    ax[1].grid(which="minor", color=GRID, lw=0.4); ax[1].grid(which="major", visible=False)
    ax[1].scatter(e, n, s=30, color=BLUE, edgecolor="white", lw=0.8, zorder=3)
    ax[1].set(xlim=(-lim, lim), ylim=(-lim, lim), aspect="equal", xlabel="east (m)", ylabel="north (m)", title=f"One moored ship, {len(v)} reports, close up:\npositions sit on the grid of 1/10,000 minute")
for k, col, lab in (("geometric", BLUE, "GNSS height"), ("barometric", ORANGE, "pressure altitude only")):
    if k in up:
        v = np.array(up[k])
        ax[2].hist(np.clip(v[:, 0], -400, 400), bins=np.arange(-400, 401, 20), weights=np.full(len(v), 1 / len(v)), histtype="stepfilled", color=col, alpha=0.75, label=lab)
ax[2].set(xlabel="reported minus true height (m)", ylabel="share of reports", title="Aircraft height: pressure alone is biased")
ax[2].legend()
save(fig, "1-report-errors.png")

fig, ax = plt.subplots(1, 2, figsize=(11, 3.9))
bins = np.logspace(0, 3, 46)
for (k, col) in (("station", BLUE), ("satellite", ORANGE), ("fleet", AQUA)):
    v = np.array(delay.get(k, [])) / 60
    if len(v):
        ax[0].hist(v, bins=bins, weights=np.full(len(v), 1 / len(v)), histtype="step", lw=2, color=col, label=f"{k}: median {np.median(v):.0f} min, 95 % < {np.percentile(v,95):.0f} min")
        check(f"delay by {k}: median, 95 %, longest", "minutes to hours", f"{np.median(v):.0f}, {np.percentile(v,95):.0f}, {v.max():.0f} min")
ax[0].set(xscale="log", xlabel="delay from measurement to delivery (minutes)", ylabel="share of reports", title="Delay by way of delivery")
ax[0].set_ylim(0, 1.45 * ax[0].get_ylim()[1])
ax[0].set_xticks([1, 3, 10, 30, 100, 300, 1000], ["1", "3", "10", "30", "100", "300", "1000"])
ax[0].legend(loc="upper right")
for k, col in (("AIS", BLUE), ("ADS-B", ORANGE), ("FLEET", AQUA)):
    v = np.concatenate([np.diff(sorted(r["t"] for r in v)) for v in by_entity.values() if v[0]["system"] == k] or [np.array([])]) / 60
    if len(v):
        ax[1].hist(v, bins=np.logspace(-1, 3.2, 46), weights=np.full(len(v), 1 / len(v)), histtype="step", lw=2, color=col, label=f"{k}: median {np.median(v):.0f} min")
        check(f"time between reports, {k}: median", "several minutes", f"{np.median(v):.1f} min")
ax[1].set(xscale="log", xlabel="time between two reports of one entity (minutes)", ylabel="share of pairs", title="Reports are thinned to one every some minutes")
ax[1].set_ylim(0, 1.3 * ax[1].get_ylim()[1])
ax[1].set_xticks([0.1, 1, 10, 100, 1000], ["0.1", "1", "10", "100", "1000"])
ax[1].legend(loc="upper left")
save(fig, "2-delay-and-interval.png")

group = defaultdict(Counter)
heard = Counter()
for e in entities.values():
    p = e["self_reports"].split()[0]
    group[e["class"]][p] += 1
    heard[p, e["id"] in by_entity] += 1
check("entities that never report but did", "0", str(heard["never", True]))
check("entities that always report and were heard", "most", f"{heard['always', True]} of {heard['always', True]+heard['always', False]}")
classes = list(group)[::-1]
fig, ax = plt.subplots(figsize=(8, 6.4))
left = np.zeros(len(classes))
for p, col in (("always", BLUE), ("sometimes", ORANGE), ("never", "#d0d0d0")):
    v = np.array([group[c][p] / sum(group[c].values()) for c in classes])
    ax.barh(classes, v, left=left, color=col, edgecolor="white", lw=1.5, height=0.72, label=p)
    left += v
for i, c in enumerate(classes):
    ax.text(1.01, i, f"{sum(group[c].values())}", va="center", color=MUTED, fontsize=8.5)
ax.text(1.01, len(classes) - 0.2, "entities", color=MUTED, fontsize=8.5)
ax.set(xlim=(0, 1.08), xlabel="share of entities"); ax.grid(axis="y", visible=False)
ax.set_xticks([0, 0.25, 0.5, 0.75, 1], ["0", "25 %", "50 %", "75 %", "100 %"])
ax.legend(ncols=3, loc="lower left", bbox_to_anchor=(0, 1.0))
ax.set_title("Who reports itself, by class", pad=26)
save(fig, "3-policy.png")

t0 = T.min()
ships = [(e, v) for e, v in by_entity.items() if v[0]["system"] == "AIS" and entities[e]["kind"] == "maritime"]
some = sorted((x for x in ships if entities[x[0]]["self_reports"].startswith("sometimes")), key=lambda x: -len(x[1]))
always = sorted((x for x in ships if entities[x[0]]["self_reports"].startswith("always")), key=lambda x: -len(x[1]))
pick = some[: 60 : 6][:10] + always[2:40:12][:4]
fig, ax = plt.subplots(figsize=(11, 4.8))
for i, (e, v) in enumerate(pick[::-1]):
    col = ORANGE if (e, v) in some else BLUE
    ax.scatter([(r["t"] - t0) / 3600 for r in v], [i] * len(v), marker="|", s=90, color=col, lw=1.1)
ax.set_yticks(range(len(pick)), [f"{entities[e]['class']}, {entities[e]['persona']}" for e, _ in pick[::-1]])
ax.set(xlabel="hours since the start", title="Every mark is one AIS report: ships that report sometimes (orange) fall silent for hours,\nothers (blue) have only the gaps of reception")
ax.grid(axis="y", visible=False)
save(fig, "4-gaps.png")

rec = np.genfromtxt(DUMP / "reception.csv", delimiter=",", names=True, dtype=None, encoding=None)
fig, ax = plt.subplots(1, 2, figsize=(11, 3.9))
n = np.linspace(0, 10500, 100)
q = np.exp(-1.3 * n * (0.5 / 8 + 0.5 / 180) / (2 * 37.5 * 2.5))
ax[0].plot(n, 0.9 * q, color=BLUE, lw=2, label="one message")
for m, col in ((12, AQUA), (48, ORANGE)):
    ax[0].plot(n, 1 - (1 - 0.9 * q) ** m, color=col, lw=2, label=f"at least one of {m} ({m//6} min under way)")
ax[0].set(xlabel="ships with AIS in view of the satellite", ylabel="probability of reception", ylim=(0, 1.38), xlim=(0, 10500), title="Model: messages collide where many ships are in view")
ax[0].legend(loc="upper right")
ax[0].set_yticks(np.arange(0, 1.01, 0.2))
want, got = rec["expected"] / rec["ships"], rec["heard"] / rec["ships"]
ax[1].plot([0, 1], [0, 1], "--", color=INK, lw=1.2)
sc = ax[1].scatter(want, got, c=rec["ships_in_view"], cmap=matplotlib.colors.LinearSegmentedColormap.from_list("b", ["#9dc8f7", "#0e3d7e"]), s=38, edgecolor="white", lw=0.8, zorder=3)
fig.colorbar(sc, label="ships in view, mean over the pass")
ax[1].set(xlabel="expected share of ships heard", ylabel="share heard", xlim=(0.2, 1.02), ylim=(0.2, 1.02), title="Each dot is one satellite pass")
save(fig, "5-reception.png")
z = (rec["heard"] - rec["expected"]) / np.sqrt(np.maximum(rec["ships"] * want * (1 - want), 0.5))
check(f"satellite passes ({len(z)}): ships heard minus expected, in standard deviations", "0 ± 1", f"{z.mean():.2f} ± {z.std():.2f}")

# ---------- classification ----------
if not classified:
    sys.exit("no classifications in this run")
ORDER = [e for e in dict.fromkeys(e["class"] for e in entities.values())]
conf = np.zeros((len(ORDER), len(ORDER)))
first_said, first_right, sure, real = [], [], [], []
length_error, d2c, d2m = [], [], []
notes, per_image = Counter(), Counter()
for x in classified:
    c, note, o = x["file"], x["note"], x["object"]
    e = o["Entity"] if o else ""
    notes[note or "found"] += 1
    sure.append(c["confidence"]); real.append(e != "")
    per_image[c["image"]] += note == "false_alarm"
    if e == "" or note:
        continue
    k = c["classes"][0]
    right = k["name"] == o["Class"]
    conf[ORDER.index(o["Class"]), ORDER.index(k["name"])] += 1
    first_said.append(k["probability"]); first_right.append(right)
    length_error.append((c["length_m"] - o["Length"], c["sensor"], o["Length"]))
    x = np.array(metres(o["Lon"], o["Lat"], c["position"]["lon"], c["position"]["lat"]))
    (d2c if o["Moving"] < 1 else d2m).append(x @ np.linalg.solve(local_cov(c["position"])[:2, :2], x))
first_said, first_right, sure, real = map(np.array, (first_said, first_right, sure, real))
check("classification files: " + ", ".join(sorted(notes)), "few duplicates and splits", ", ".join(str(notes[k]) for k in sorted(notes)))
check("images with files; false alarms in each", "some", f"{len(per_image)}; {np.mean(list(per_image.values())):.2f}")
check("first guess: mean probability / share right", "equal", f"{first_said.mean():.3f} / {first_right.mean():.3f}")
check("confidence: mean / share of real objects", "equal", f"{sure.mean():.3f} / {real.mean():.3f}")
at80 = (sure > 0.7) & (sure < 0.9)
check(f"files with confidence 0.7 to 0.9 ({at80.sum()})", f"{sure[at80].mean():.2f} real", f"{real[at80].mean():.2f} real")
check(f"position of things at rest: mean squared error over stated ({len(d2c)})", "2.00", f"{np.mean(d2c):.2f}")

if d2m:
    check(f"position of moving things ({len(d2m)}): outside the stated 95 % ellipse", "many: SAR displaces them", f"{100*np.mean(np.array(d2m) > 5.991):.0f} %")

dump = np.genfromtxt(DUMP / "objects.csv", delimiter=",", names=True, dtype=None, encoding=None)
clear = (dump["visible"] > 0.95)
res = np.maximum(dump["gsd"], dump["resolution"])
size = np.sqrt(dump["length"] * dump["width"]) / res
found = np.char.lower(dump["found"].astype(str)) == "true"
fig, ax = plt.subplots(1, 2, figsize=(11, 3.9), sharey=True)
edges = np.array([0.5, 0.8, 1.2, 1.8, 2.5, 3.5, 5, 8, 14, 30, 80, 200, 600])
for a, kind, col in ((ax[0], "optical", BLUE), (ax[1], "sar", ORANGE)):
    s = np.linspace(-0.5, 2.8, 300); p = 10**s; r = p / 2 / (0.75 if kind == "optical" else 1.1)
    e = 2.7 + 0.7 * np.minimum(r, 10)
    a.plot(p, 1 - 1 / (1 + r**e), "--", color=INK, lw=1.2, label="Johnson curve: size alone")
    of_kind = clear & (dump["kind"] == kind)
    xs, ys, lo, hi, ms = [], [], [], [], []
    for a0, b0 in zip(edges[:-1], edges[1:]):
        m = of_kind & (size >= a0) & (size < b0)
        if m.sum() < 15:
            continue
        k, nn = found[m].sum(), m.sum()
        ph = (k + 2) / (nn + 4); w = 2 * np.sqrt(ph * (1 - ph) / (nn + 4))
        xs.append(np.exp(np.log(size[m]).mean())); ys.append(k / nn); lo.append(max(0, k / nn - max(0, ph - w))); hi.append(max(0, min(1, ph + w) - k / nn)); ms.append(dump["expected"][m].mean())
    a.errorbar(xs, ys, yerr=[lo, hi], fmt="o", ms=7, color=col, mec="white", lw=1.5, label="found (95 % interval)", zorder=3)
    a.plot(xs, ms, "_", ms=16, mew=2, color=INK, label="model with contrast and crowding")
    a.set(xscale="log", xlim=(0.5, 600), ylim=(0, 1.03), xlabel="√(length × width) in resolved pixels", title=("Optical" if kind == "optical" else "SAR") + f": {of_kind.sum()} unhidden objects")
    a.legend(loc="lower right")
    if of_kind.any():
        check(f"{kind}: unhidden objects found / model", "equal", f"{found[of_kind].mean():.3f} / {dump['expected'][of_kind].mean():.3f}")
ax[0].set_ylabel("share found")
save(fig, "6-detection.png")

fig, ax = plt.subplots(figsize=(9.6, 8.2))
share = conf / np.maximum(conf.sum(1, keepdims=True), 1)
im = ax.imshow(share, cmap=matplotlib.colors.LinearSegmentedColormap.from_list("b", ["#ffffff", "#cce3fd", "#6aabf1", "#257de0", "#0e3d7e"]), vmin=0, vmax=1)
for i, j in zip(*np.nonzero(share >= 0.02)):
    ax.text(j, i, f"{100*share[i,j]:.0f}", ha="center", va="center", fontsize=7.5, color="white" if share[i, j] > 0.45 else INK)
ax.set_xticks(range(len(ORDER)), ORDER, rotation=60, ha="right"); ax.set_yticks(range(len(ORDER)), [f"{o} ({int(n)})" for o, n in zip(ORDER, conf.sum(1))])
ax.grid(False); ax.set(xlabel="first guess", ylabel="true class (files)", title="Mix-ups in percent of each true class: between classes alike in size and shape")
fig.colorbar(im, shrink=0.7, label="share of the true class")
save(fig, "7-confusion.png")

fig, ax = plt.subplots(1, 3, figsize=(12.6, 4.1))
def reliability(a, said, was, title, what):
    a.plot([0, 1], [0, 1], "--", color=INK, lw=1.2, label="honest")
    e = np.linspace(0, 1, 11); xs, ys, es, ns = [], [], [], []
    for a0, b0 in zip(e[:-1], e[1:]):
        m = (said >= a0) & (said < b0 + (b0 == 1))
        if m.sum() >= 15:
            xs.append(said[m].mean()); ys.append(was[m].mean()); ns.append(m.sum()); es.append(2 * np.sqrt(max(ys[-1] * (1 - ys[-1]), 0.01) / m.sum()))
    a.errorbar(xs, ys, yerr=es, fmt="o-", color=BLUE, ms=7, mec="white", lw=1.5, label="files (95 % interval)")
    a.set(xlim=(0, 1.02), ylim=(0, 1.04), xlabel="stated " + what, ylabel="share that was right", title=title, aspect="equal")
    a.legend(loc="upper left")
    return sum(n * abs(x - y) for x, y, n in zip(xs, ys, ns)) / max(1, sum(ns))
check("class probability: expected calibration error", "< 0.05", f"{reliability(ax[0], first_said, first_right, 'Class of the first guess', 'probability'):.3f}")
check("confidence: expected calibration error", "< 0.05", f"{reliability(ax[1], sure, real, 'Whether there is an object', 'confidence'):.3f}")
for sensor, col in (("ATR-OPTICAL", BLUE), ("ATR-SAR", ORANGE)):
    v = np.array([x[0] for x in length_error if x[1] == sensor and x[2] < 100])
    if len(v):
        ax[2].hist(np.clip(v, -4, 6), bins=np.arange(-4, 6.1, 0.25), weights=np.full(len(v), 1 / len(v)), histtype="step", lw=2, color=col, label=f"{sensor[4:].lower()}: median {np.median(v):+.2f} m")
        check(f"length error of things under 100 m, {sensor[4:].lower()}: median, half-width of 68 %", "SAR longer", f"{np.median(v):+.2f} m, {(np.percentile(v,84)-np.percentile(v,16))/2:.2f} m")
ax[2].set(xlabel="measured minus true length (m)", ylabel="share of files", title="Bright echoes make things longer in SAR"); ax[2].legend(loc="upper right", fontsize=8.5)
save(fig, "8-reliability.png")
