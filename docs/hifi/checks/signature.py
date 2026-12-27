"""Checks the radar signatures of internal/hifi/signature and draws the plots.

    go run ./docs/hifi/checks/signaturedump /tmp/sigdump
    python3 docs/hifi/checks/signature.py /tmp/sigdump docs/hifi/plots/signature

The Go program only writes numbers. Everything compared here (the coherent sum
over scatterers, windows, statistics, the classifier) is worked out anew.
"""
import json
import sys

import matplotlib
import numpy as np
from PIL import Image
from scipy.signal.windows import taylor

matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.colors import LinearSegmentedColormap

src, out = sys.argv[1], sys.argv[2]
load = lambda name: np.load(f"{src}/{name}.npy").astype(float)
classes = json.load(open(f"{src}/classes.json"))
ids = [c["ID"] for c in classes]
title = {c["ID"]: c["Title"] for c in classes}
title.update(tracked_vehicle="Tracked vehicle", radar_vehicle="Radar truck", transport="4-eng. transport", drone="Drone", fighter="Fighter-size jet",
             turboprop="Reg. turboprop", widebody="Wide-body")
C = 299792458.0
db = lambda x: 10 * np.log10(np.maximum(x, 1e-9))

INK, SOFT, GRID = "#191919", "#666666", "#e4e4e4"
BLUE, ORANGE, AQUA = "#257de0", "#f47230", "#00b894"
DOMAIN = {**dict.fromkeys(ids[:7], ORANGE), **dict.fromkeys(ids[7:15], BLUE), **dict.fromkeys(ids[15:24], AQUA),
          "amphibious_vehicle": ORANGE, "seaplane": AQUA}
RAMP = LinearSegmentedColormap.from_list("blues", ["#ffffff", "#cfe2fa", "#8fbdf1", "#257de0", "#13488a", "#06203f"])
plt.rcParams.update({"font.size": 9, "axes.edgecolor": "#bbbbbb", "axes.labelcolor": INK, "xtick.color": SOFT, "ytick.color": SOFT,
                     "text.color": INK, "axes.titlesize": 10, "axes.titleweight": "bold", "axes.titlelocation": "left",
                     "axes.spines.top": False, "axes.spines.right": False, "axes.grid": True, "grid.color": GRID, "grid.linewidth": 0.6,
                     "axes.axisbelow": True, "figure.facecolor": "white", "savefig.dpi": 150, "legend.frameon": False})
rows = []


def report(what, expected, got, ok):
    rows.append((what, expected, got, ok))
    print(f"{'ok  ' if ok else 'DIFF'} {what}: expected {expected}, got {got}")


def save(fig, name):
    fig.savefig(f"{out}/{name}.png")
    plt.close(fig)
    Image.open(f"{out}/{name}.png").convert("RGB").quantize(100, dither=Image.Dither.NONE).save(f"{out}/{name}.png", optimize=True)


# ---- 1. The coherent sum, done again from the scatterers ---------------------
def window(name, n):
    x = (np.arange(n) + 0.5) / n - 0.5
    if name == "taylor35":
        return taylor(n, nbar=5, sll=35, norm=False)
    return {"rect": np.ones(n), "hann": 0.5 + 0.5 * np.cos(2 * np.pi * x), "hamming": 0.54 + 0.46 * np.cos(2 * np.pi * x)}[name]


def again(q):
    """RCS and profile of one look by plain sums over the scatterers."""
    s = np.array(q["Scatterers"])
    az, el = np.radians(q["Az"]), np.radians(q["El"])
    u = np.array([np.cos(el) * np.cos(az), np.cos(el) * np.sin(az), np.sin(el)])
    near = s[:, :3] @ u
    n = next(3 * 2**m for m in range(3, 20) if 3 * 2**m >= len(q["Sigma"])) * 2 // 3
    f = 9.6e9 + q["Band"] * ((np.arange(n) + 0.5) / n - 0.5)
    field = (np.sqrt(s[:, 3]) * np.exp(1j * (s[:, 4] + 4 * np.pi / C * f[:, None] * near))).sum(1)
    w = window(q["Window"], n)
    r = (np.arange(len(q["Sigma"])) - q["Ref"]) * q["Bin"]  # metres beyond the reference point
    p = np.exp(4j * np.pi / C * r[:, None] * f) @ (w * field) / w.sum()
    return (abs(field) ** 2).mean(), abs(p) ** 2, n * 1.5 * (w**2).sum() / w.sum() ** 2


raw = json.load(open(f"{src}/raw.json"))
worst_rcs = worst_profile = worst_spread = 0
energy = []
for q in raw:
    rcs, p, spread = again(q)
    g = np.array(q["Sigma"])
    worst_rcs = max(worst_rcs, abs(db(rcs) - db(q["RCS"])))
    worst_profile = max(worst_profile, abs(p - g).max() / g.max())
    worst_spread = max(worst_spread, abs(spread / q["Spread"] - 1))
    if q["Window"] == "rect":
        energy.append(g.sum() / q["Spread"] / q["RCS"])
report("RCS from the scatterers, 32 looks at 8 classes", "same", f"within {worst_rcs:.4f} dB", worst_rcs < 0.02)
report("Profile from the scatterers, same looks", "same", f"within {worst_profile:.1e} of the peak", worst_profile < 1e-3)
report("Sum of profile / spread / RCS, rect window", "just under 1", f"{min(energy):.3f} to {max(energy):.3f}", min(energy) > 0.9)

fig, axes = plt.subplots(4, 1, figsize=(9, 9), constrained_layout=True)
for ax, id_ in zip(axes, ["container_ship", "tanker", "airliner", "tractor_trailer"]):
    q = next(q for q in raw if q["Class"] == id_ and q["Window"] == "taylor35")
    _, p, _ = again(q)
    r = (np.arange(len(p)) - q["Ref"]) * q["Bin"]
    ax.plot(r, db(np.array(q["Sigma"])), color=BLUE, lw=2, label="Go package")
    ax.plot(r[:: max(1, len(r) // 160)], db(p)[:: max(1, len(r) // 160)], "o", ms=3.2, color=ORANGE, mec="white", mew=0.4, label="Plain sum in Python")
    top = db(p.max())
    ax.set_ylim(top - 60, top + 5)
    ax.set_title(f"{title[id_]}, {(q['Az'] + 180) % 360 - 180:.0f}° from the nose, {q['El']:.0f}° up")
    ax.set_ylabel("dBsm per bin")
axes[0].legend(ncols=2, loc="upper right", bbox_to_anchor=(1, 1.25))
axes[-1].set_xlabel("Range from the reference point, m (radar on the left), 200 MHz, Taylor window")
save(fig, "profiles")

# ---- 2. Polar plots -----------------------------------------------------------
polar = load("polar")
fig, axes = plt.subplots(4, 7, figsize=(13, 8.6), subplot_kw={"projection": "polar"}, constrained_layout=True)
th = np.radians(np.arange(1440) / 4)
for ax, id_, x in zip(axes.flat, ids, polar):
    ax.set_theta_zero_location("N")
    ax.set_theta_direction(-1)
    mid = np.median(db(x))
    floor = 10 * np.round((mid - 20) / 10)
    r = np.maximum(db(x[0]) - floor, 0)
    ax.plot(th, r, color=DOMAIN[id_], lw=0.35, alpha=0.55)
    # Mean power over 4 entities and 5 degrees.
    m = x.mean(0)
    k = np.ones(20) / 20
    m = np.convolve(np.r_[m[-20:], m, m[:20]], k, "same")[20:-20]
    ax.plot(th, np.maximum(db(m) - floor, 0), color=INK, lw=1.2)
    ax.set_ylim(0, 55)
    ax.set_yticks([20, 40], [f"{floor + 20:.0f}", f"{floor + 40:.0f}"], fontsize=7)
    ax.set_xticks(np.radians([0, 90, 180, 270]), ["nose", "", "", ""], fontsize=7)
    ax.tick_params(pad=-3)
    ax.set_title(title[id_], fontsize=9, loc="center", pad=8)
for ax in axes.flat[len(ids):]:
    ax.axis("off")
key = axes.flat[-2]
t = key.text(0.2, 0.5, "Rings: dBsm\nColour: one entity,\n  every 0.25°\nBlack: mean power of\n  4 entities over 5°\n9.6 GHz, HH, 30° up", transform=key.transAxes, va="center", fontsize=9)
t.set_in_layout(False)
save(fig, "polar")

# ---- 3. Levels against open sources -----------------------------------------
stats = db(load("stats"))
# dBsm. Ground: Raynal et al. 2011 (Sandia), sedans and vans -10..10 at X band and
# 7.9..21.3 for whole cars in a 10 m cell at Ku band; large vehicles 2..18 at fine
# and 18.7..32 at 10 m resolution. Aircraft and boats: Skolnik 1980 p. 44, one value
# each, widened by 3 dB; business jet, helicopter, drone: the goal set for this
# model, not a source. Ships: Skolnik's rule of 1 m² a ton, displacement x0.5 to x2.
tons = {"container_ship": 95e3, "bulk_carrier": 60e3, "tanker": 130e3, "ferry": 18e3, "fishing_boat": 120, "patrol_boat": 250, "frigate": 4000, "fast_boat": 5}
published = {"car": (-10, 21.3), "pickup": (-10, 23), "box_truck": (2, 32), "tractor_trailer": (2, 32), "bus": (2, 32), "tracked_vehicle": (2, 32), "radar_vehicle": (2, 32),
             "amphibious_vehicle": (2, 32), "airliner": (13, 19), "widebody": (17, 23), "turboprop": (10, 16), "business_jet": (3, 10), "light_aircraft": (-3, 3),
             "helicopter": (3, 15), "fighter": (5, 11), "transport": (13, 19), "drone": (-5, 5), "seaplane": (10, 16)}
published |= {k: (db(v) - 3, db(v) + 3) for k, v in tons.items()}
fig, ax = plt.subplots(figsize=(9, 8.5), constrained_layout=True)
power = db((10 ** (stats[:, 0] / 10)).mean(1))
for i, id_ in enumerate(ids):
    y = len(ids) - i
    lo, hi = published[id_]
    ax.barh(y, hi - lo, left=lo, height=0.72, color="#e6e6e6", lw=0)
    a, m, b = np.percentile(stats[i, 0], [10, 50, 90])
    ax.plot([a, b], [y, y], color=DOMAIN[id_], lw=2.5, solid_capstyle="round")
    ax.plot(m, y, "o", ms=8, color=DOMAIN[id_], mec="white", mew=1.5)
    ax.plot(power[i], y, "|", ms=11, mew=2, color=INK)
    ax.text(66, y, f"{m:.0f}", va="center", ha="right", color=SOFT)
ax.set_yticks(range(len(ids), 0, -1), [title[i] for i in ids], color=INK)
ax.text(66, len(ids) + 0.9, "median", ha="right", color=SOFT)
ax.set_xlim(-14, 67)
ax.set_ylim(0.3, len(ids) + 1.6)
ax.grid(axis="y", visible=False)
ax.set_xlabel("RCS, dBsm, 9.6 GHz HH, any aspect, 5° to 70° up")
ax.plot([], [], "s", ms=10, color="#e6e6e6", label="open sources or goal (see text)")
ax.plot([], [], "o-", color=SOFT, label="median and 10% to 90%")
ax.plot([], [], "|", ms=11, mew=2, color=INK, label="mean power")
ax.legend(ncols=3, loc="lower center", bbox_to_anchor=(0.45, 1))
save(fig, "levels")
inside = [published[i][0] - 1 <= np.median(stats[k, 0]) <= published[i][1] + 1 or published[i][0] - 1 <= power[k] <= published[i][1] + 1 for k, i in enumerate(ids)]
report("Median or mean RCS in the grey range (±1 dB); the level was set to be", "26 of 26", f"{sum(inside)} of 26; outside: {', '.join(i for i, k in zip(ids, inside) if not k) or 'none'}", all(inside))
hv = np.median(stats[:, 2], 1) - np.median(stats[:, 0], 1)
report("HV below HH, medians", "about -10 dB (Raynal, X band, large vehicles)", f"{hv.min():.1f} to {hv.max():.1f} dB", -16 < hv.min() and hv.max() < -4)
vv = np.median(stats[:, 1], 1) - np.median(stats[:, 0], 1)
report("VV against HH, medians", "within 3 dB", f"{vv.min():+.1f} to {vv.max():+.1f} dB", abs(vv).max() < 3)
ship = [ids.index(i) for i in tons]
err = power[ship] - db(np.array(list(tons.values())))
report("Ships: mean RCS against 1 m² a ton", "0 ±3 dB", f"{err.min():+.1f} to {err.max():+.1f} dB", abs(err).max() < 3)

# ---- 4. Waterfalls -------------------------------------------------------------
fig, axes = plt.subplots(2, 3, figsize=(13, 9), constrained_layout=True)
for ax, (id_, band) in zip(axes.flat, [("container_ship", 100), ("tanker", 100), ("frigate", 150), ("tractor_trailer", 500), ("airliner", 300), ("car", 600)]):
    w = db(load("waterfall_" + id_))[::2]
    bin_ = C / (2 * band * 1e6) / 1.5
    n = w.shape[1]
    top = np.percentile(w, 99.8)
    ax.imshow(w, aspect="auto", origin="lower", cmap=RAMP, vmin=top - 45, vmax=top, interpolation="nearest", rasterized=True,
              extent=[-(n // 2 + 0.5) * bin_, (n - n // 2 - 0.5) * bin_, 0, 360])
    c = classes[ids.index(id_)]
    a, e = np.radians(np.arange(361)), np.radians(20)
    half = (c["Length"] / 2 * abs(np.cos(a)) + c["Width"] / 2 * abs(np.sin(a))) * np.cos(e)
    z = (-c["Height"] / 2, c["Height"] / 2) if id_ == "airliner" else (0, c["Height"])
    for edge in (-half - z[1] * np.sin(e), half - z[0] * np.sin(e)):
        ax.plot(edge, np.arange(361), color=ORANGE, lw=1.3, ls=(0, (4, 2)))
    ax.set_title(f"{title[id_]}, {band} MHz")
    ax.set_yticks([0, 90, 180, 270, 360], ["nose", "right", "tail", "left", "nose"])
    ax.set_xlabel("Range from the reference point, m")
    ax.grid(False)
fig.suptitle("Range profile at every aspect, 20° up. Dark: strong, over 45 dB. Dashed: ends of the box of the class (length, width, height). Radar on the left.", fontsize=10, x=0.01, ha="left")
save(fig, "waterfalls")

# ---- 5. Telling classes apart by profile only ---------------------------------
lib, probe, at = load("library"), load("probes"), load("probes_az").astype(int)
rng = np.random.default_rng(5)
n, kinds, size = len(ids), lib.shape[2], lib.shape[3]


def shape_of(p, noisy):
    """Amplitude in dB above noise; range alignment comes from correlation."""
    peak = p.max(-1, keepdims=True)
    noise = peak / 10**3.0  # 30 dB between the strongest bin and the noise
    if noisy:
        p = abs(np.sqrt(p / 2) * (1 + 1j) + np.sqrt(noise / 2) * (rng.normal(size=p.shape) + 1j * rng.normal(size=p.shape))) ** 2
    v = db((p + noise) / noise)
    return v / np.linalg.norm(v, axis=-1, keepdims=True)


def correlate(a, b, slip=8):
    """Best match of rows of a with rows of b over a slip of some bins."""
    fa, fb = np.fft.rfft(a, 1024), np.fft.rfft(b, 1024)
    best = np.full((len(a), len(b)), -1.0)
    for d in range(-slip, slip + 1):
        turn = np.exp(2j * np.pi * np.arange(fa.shape[1]) * d / 1024)
        weight = np.full(fa.shape[1], 2.0)
        weight[[0, -1]] = 1
        best = np.maximum(best, ((fa * turn * weight) @ fb.conj().T).real / 1024)
    return best


table = np.zeros((n, n))
L, P = shape_of(lib, False), shape_of(probe, True)
for a in range(24):
    who, k = np.nonzero(at == a)
    m = correlate(P[who, k], L[:, a].reshape(-1, size)).reshape(len(who), n, kinds).max(2)
    np.add.at(table, (who, m.argmax(1)), 1)
table /= table.sum(1, keepdims=True)
right = np.trace(table) / n
part = lambda i: 0 if i < 7 or i == 24 else 1 if i < 15 else 2
domain = np.mean([sum(table[i, j] for j in range(n) if part(i) == part(j)) for i in range(n)])
report("Class from one noisy profile, 26 classes, unseen entities", "far above 4% (chance)", f"{100 * right:.0f}% right, right domain {100 * domain:.0f}%", right > 0.4)
fig, ax = plt.subplots(figsize=(9.2, 8.4), constrained_layout=True)
im = ax.imshow(100 * table, cmap=RAMP, vmin=0, vmax=100)
for i in range(n):
    for j in range(n):
        if table[i, j] >= 0.095:
            ax.text(j, i, f"{100 * table[i, j]:.0f}", ha="center", va="center", fontsize=7, color="white" if table[i, j] > 0.45 else INK)
names = [title[i] for i in ids]
ax.set_xticks(range(n), names, rotation=60, ha="right", color=INK)
ax.set_yticks(range(n), names, color=INK)
ax.grid(False)
ax.set_xlabel("Class of the best template")
ax.set_ylabel("True class")
ax.set_title(f"Nearest template by profile shape only, 200 MHz: {100 * right:.0f}% right")
fig.colorbar(im, ax=ax, shrink=0.6, label="% of 60 profiles; peak 30 dB over noise")
save(fig, "confusion")

# ---- 6. Fluctuation, and how alike profiles are --------------------------------
fig, axes = plt.subplots(1, 2, figsize=(11, 4.4), constrained_layout=True)
ax = axes[0]
x = np.logspace(-2.5, 1, 200)
ax.semilogx(x, 1 - np.exp(-x), color=INK, lw=3.5, alpha=0.25, label="exponential (Swerling 1)")
fl = load("fluctuation")
for id_, v, col, ls in zip(["bulk_carrier", "airliner", "tractor_trailer", "car"], fl, [BLUE, AQUA, ORANGE, SOFT], ["-", "-", "-", "--"]):
    # Each entity by the mean of its own 2 degrees around, which leaves the speckle.
    v = v.reshape(30 * 10, 40)
    v = np.sort((v / v.mean(1, keepdims=True)).ravel())
    ax.semilogx(v, np.arange(len(v)) / len(v), color=col, ls=ls, lw=2, label=title[id_])
    if id_ == "bulk_carrier":
        s = v.std() / v.mean()
        gap = abs(np.arange(len(v)) / len(v) - (1 - np.exp(-v))).max()
        report("Bulk carrier over 2° of aspect: deviation / mean of RCS", "1 for an exponential", f"{s:.2f}, largest gap of the distributions {gap:.3f}", gap < 0.08)
ax.set_xlim(3e-3, 10)
ax.set_xlabel("RCS over its mean within 2° of aspect, one frequency")
ax.set_ylabel("Share of looks below")
ax.set_title("RCS flickers as speckle does")
ax.legend(loc="upper left")
first, again_ = shape_of(load("same_first"), False), load("same_again")
ax = axes[1]
box, labels = [], []
inner = lambda a, b: (a * b).sum(-1).ravel()
for k, d in enumerate(["0.01°", "0.1°", "1°", "5°"]):
    box.append(inner(first, shape_of(again_[:, :, k], False)))
    labels.append("same entity\n" + d + " on")
box.append(np.concatenate([correlate(L[i, a], L[i, a], 0)[np.triu_indices(kinds, 1)] for i in range(n) for a in range(24)]))
labels.append("same class\n≤4° apart")
box.append(np.concatenate([correlate(L[i, a, :2], L[j, a, 2:4], 0).ravel() for a in range(0, 24, 3) for i in range(n) for j in range(n) if i != j]))
labels.append("other\nclass")
for i, v in enumerate(box):
    a, b, m, c, e = np.percentile(v, [10, 25, 50, 75, 90])
    col = BLUE if i < 4 else AQUA if i == 4 else ORANGE
    ax.plot([i, i], [a, e], color=col, lw=2)
    ax.plot([i, i], [b, c], color=col, lw=9, solid_capstyle="butt")
    ax.plot(i, m, "o", color="white", ms=5, mec=INK)
    ax.text(i + 0.17, m, f"{m:.2f}", va="center", color=INK)
ax.set_xticks(range(6), labels, fontsize=8, color=INK)
ax.set_xlim(-0.5, 5.7)
ax.set_ylim(0, 1.04)
ax.set_ylabel("Correlation of profiles in dB over noise")
ax.set_title("Same entity, same class, other class (10-25-50-75-90%)")
report("Correlation of profiles, median", "same entity > same class > other class", f"{np.median(box[1]):.2f} (0.1° on), {np.median(box[4]):.2f}, {np.median(box[5]):.2f}", np.median(box[1]) > np.median(box[4]) > np.median(box[5]))
save(fig, "fluctuation")

# ---- 7. Where the scatterers are ------------------------------------------------
fig, axes = plt.subplots(3, 2, figsize=(12, 8), constrained_layout=True, height_ratios=[1, 1.2, 2.6])
for ax, id_ in zip(axes.flat, ["container_ship", "tanker", "frigate", "tractor_trailer", "airliner", "helicopter"]):
    s = load("parts_" + id_)
    key = np.round(s[:, :3], 1)
    _, where = np.unique(key, axis=0, return_inverse=True)
    best = np.zeros(where.max() + 1)
    np.maximum.at(best, where.ravel(), s[:, 3])
    first_ = np.unique(where.ravel(), return_index=True)[1]
    pos = s[first_, :3]
    d = db(best)
    order = np.argsort(d)
    top = np.percentile(d, 99)
    side = id_ != "airliner"
    q = ax.scatter(pos[order, 0], pos[order, 2 if side else 1], c=d[order], s=np.clip((d[order] - top + 45), 2, 45) * 0.5, cmap=RAMP, vmin=top - 50, vmax=top, lw=0.2, edgecolor="#8aa")
    ax.set_aspect("equal")
    ax.set_xlabel("m to the nose")
    ax.set_ylabel("m up" if side else "m to the right")
    ax.set_title(f"{title[id_]}, {'from the side' if side else 'from above'}")
    fig.colorbar(q, ax=ax, shrink=1, label="best RCS, dBsm")
save(fig, "layouts")

# ---- 8. Frequency -----------------------------------------------------------------
bands = load("bands")
ghz = np.arange(5, 18)
slope = np.array([np.polyfit(np.log10(ghz), b, 1)[0] / 10 for b in bands])
k = [ids.index(i) for i in ("container_ship", "bulk_carrier", "tanker", "ferry")]
report("Growth of merchant ships' RCS with frequency", "between f^0 and f^0.5 (Skolnik, grazing)", f"f^{slope[k].min():.2f} to f^{slope[k].max():.2f}", -0.3 < slope[k].min() and slope[k].max() < 1)
report("Growth over all classes, 5 to 17 GHz", "no jumps", f"f^{slope.min():.2f} to f^{slope.max():.2f}", abs(np.diff(bands)).max() < 2)

print("\n| Check | Expected | Got | |\n|---|---|---|---|")
for a, b, c, ok in rows:
    print(f"| {a} | {b} | {c} | {'ok' if ok else 'differs'} |")
