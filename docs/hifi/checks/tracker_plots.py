"""Plots of the tracker for a Run of tracker.py."""
import gzip
import os

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
import pandas as pd
from matplotlib.collections import LineCollection

INK, SOFT, GRID, BASE = "#191919", "#666666", "#e7e7e7", "#c2c2c2"
COLOR = {"maritime": "#257de0", "ground": "#f47230", "air": "#00b894"}
SERIES = ["#257de0", "#f47230", "#00b894", "#f2a600", "#ee7fac"]
DOMAINS = ["ground", "maritime", "air"]
plt.rcParams.update({"font.size": 9, "axes.edgecolor": BASE, "axes.labelcolor": SOFT, "xtick.color": SOFT, "ytick.color": SOFT, "text.color": INK,
                     "axes.spines.top": False, "axes.spines.right": False, "axes.titlelocation": "left", "axes.titlesize": 10, "axes.titleweight": "bold",
                     "legend.frameon": False, "savefig.dpi": 150, "savefig.bbox": "tight", "axes.axisbelow": True})


def grid(ax, axis="both"):
    ax.grid(True, axis=axis, color=GRID, lw=0.6)
    ax.tick_params(length=0)


def coast(ax, box):
    """Water from the simulator's own mask, for orientation."""
    path = os.path.join(os.path.dirname(__file__), "../../../internal/hifi/world/data/water.bin.gz")
    if not os.path.exists(path):
        return
    w, h, per = 16 * 1200, 12 * 1200, 1200
    b = np.frombuffer(gzip.open(path).read(), np.uint8).reshape(h, w // 8)
    b = np.bitwise_xor.accumulate(b, axis=0)
    x0, x1 = int(max((box[0] - 21.5) * per // 8 * 8, 0)), int(min((box[1] - 21.5) * per, w))
    y0, y1 = int(max((box[2] - 29.5) * per, 0)), int(min((box[3] - 29.5) * per, h))
    step = max(1, (x1 - x0) // 1600)
    m = np.unpackbits(b[y0:y1:step, x0 // 8:(x1 + 7) // 8], axis=1, bitorder="little")[:, ::step]
    ext = (21.5 + x0 / per, 21.5 + (x0 + m.shape[1] * step) / per, 29.5 + y0 / per, 29.5 + y1 / per)
    ax.imshow(np.where(m[..., None] == 1, np.array([[[243, 247, 251]]]), np.array([[[232, 230, 225]]])).astype(np.uint8), extent=ext, origin="lower", interpolation="nearest", zorder=0, aspect="auto")


def hour(run, t):
    return (np.asarray(t) - run.times[0]) / 3600


def plot_map(run, out):
    p = run.points
    span = run.times[-1] - run.times[0]
    end = run.times[0] + 0.75 * span
    start = end - 3 * 3600
    q = p[(p.t > start) & (p.t < end) & (p.status == "confirmed") & (p.track.str[0] != "S")]
    # The busiest square of a degree and a half for things on the surface.
    s = q[q.domain != "air"]
    cells = s.groupby([(s.lon // 0.5) * 0.5, (s.lat // 0.5) * 0.5]).track.nunique()
    x, y = cells.idxmax()
    fig, axes = plt.subplots(1, 2, figsize=(13, 5.6), gridspec_kw={"width_ratios": [1.25, 1]})
    truth = run.states[(run.states.t > start) & (run.states.t < end)]
    for ax, box in zip(axes, [(22, 37, 30, 41), (x - 0.25, x + 0.75, y - 0.15, y + 0.65)]):
        coast(ax, box)
        zoom = ax is axes[1]
        for col, src, lw, z in (("object", truth, 1.4 if zoom else 0.5, 1), ("track", q, 1.0 if zoom else 0.6, 2)):
            inside = src[(src.lon > box[0] - 0.3) & (src.lon < box[1] + 0.3) & (src.lat > box[2] - 0.3) & (src.lat < box[3] + 0.3)]
            for d in ([None] if col == "object" else DOMAINS):
                g = inside if d is None else inside[inside.kind == d]
                lines = [v[["lon", "lat"]].values for _, v in g.sort_values("t").groupby(col, sort=False) if len(v) > 1]
                ax.add_collection(LineCollection(lines, colors="#9b9b9b" if d is None else COLOR[d], linewidths=lw * (2 if d is None and zoom else 1), zorder=z, alpha=0.8))
                if zoom and d:
                    ax.plot(g.lon, g.lat, "o", ms=2.6, color=COLOR[d], zorder=3)
        ax.set(xlim=box[:2], ylim=box[2:], xlabel="Longitude, °E", ylabel="Latitude, °N", aspect=1 / np.cos(np.radians((box[2] + box[3]) / 2)))
        ax.tick_params(length=0)
    axes[0].set_title("Tracks of three hours over the true paths (grey)")
    axes[1].set_title("The busiest place, enlarged; dots are track points")
    axes[0].legend([plt.Line2D([], [], color=COLOR[d], lw=2) for d in DOMAINS] + [plt.Line2D([], [], color="#9b9b9b", lw=2)], DOMAINS + ["truth"], loc="upper right", frameon=True, facecolor="white", edgecolor="none", framealpha=0.85)
    fig.savefig(f"{out}/map.png")
    from PIL import Image  # fewer colours make the file small
    Image.open(f"{out}/map.png").convert("RGB").quantize(128).save(f"{out}/map.png", optimize=True)
    plt.close(fig)


def plot_errors(run, out):
    q = run.points[run.points.ok & run.points.near & (run.points.status == "confirmed") & (run.points.track.str[0] != "S")]
    fig, axes = plt.subplots(1, 3, figsize=(13, 3.8))
    for d in DOMAINS:
        e = np.sort(q[q.domain == d].err.values)
        if len(e) == 0:
            continue
        axes[0].plot(np.maximum(e, 1), np.linspace(0, 100, len(e)), color=COLOR[d], lw=2, label=f"{d}: median {np.median(e):.0f} m, 95 % {np.quantile(e, .95):.0f} m")
        n = q[q.domain == d].nees.clip(0, 12)
        axes[1].hist(n, bins=np.arange(0, 12.5, 0.5), density=True, histtype="step", color=COLOR[d], lw=1.8, label=f"{d}: {100 * (n < 5.99).mean():.0f} % below 5.99")
    x = np.linspace(0, 12, 200)
    axes[1].plot(x, np.exp(-x / 2) / 2, "--", color=INK, lw=1.2, label="theory: 95 % below 5.99")
    axes[0].set(xscale="log", xlabel="Horizontal error of a track point, m", ylabel="Share of points, %", title="Position error", ylim=(0, 100))
    axes[1].set(xlabel="Squared error over covariance (last bin: 12 and more)", ylabel="Density", title="Is the stated uncertainty right?")
    # How the error of projections grows against what is claimed.
    rows = []
    keep = q.index.values
    for i in keep[:: max(1, len(keep) // 20000)]:
        for a in run.projected[i]:
            rows.append((run.points.entity[i], run.points.domain[i], run.points.t[i], *a))
    pr = pd.DataFrame(rows, columns="entity domain t0 t lon lat alt cov".split())
    ok, s, e, n2, sig = run.errors(pr.entity.values, pr.t.values, pr.lon.values, pr.lat.values, pr.alt.values, pr["cov"])
    pr["err"], pr["sig"], pr["m"], pr["ok"] = np.hypot(e[:, 0], e[:, 1]), sig, ((pr.t - pr.t0) / 60).round(), ok
    for d in DOMAINS:
        g = pr[pr.ok & (pr.domain == d) & pr.m.isin([2, 5, 10, 15] if d == "air" else [5, 10, 20, 30])].groupby("m")
        rms = g.err.apply(lambda v: np.sqrt(np.mean(np.minimum(v, np.quantile(v, .99)) ** 2)))
        rms = rms[g.size() > 50]
        axes[2].plot(rms.index, rms / 1000, "o-", color=COLOR[d], lw=2, ms=5)
        c = g.sig.apply(lambda v: np.sqrt(np.mean(v**2)))[rms.index]
        axes[2].plot(c.index, c / 1000, "--", color=COLOR[d], lw=1.2)
    axes[2].legend([plt.Line2D([], [], color=SOFT, marker="o", ms=5, lw=2), plt.Line2D([], [], color=SOFT, ls="--")], ["true error, rms", "stated sigma"], loc="lower right")
    axes[2].set(xlabel="Minutes ahead", ylabel="Horizontal, km", title="Projected positions", yscale="log")
    for a in axes:
        grid(a)
    axes[0].legend(loc="upper center", bbox_to_anchor=(0.5, -0.2), fontsize=8)
    axes[1].legend(loc="upper right", fontsize=8)
    fig.tight_layout()
    fig.savefig(f"{out}/errors.png")
    plt.close(fig)


def choose_story(run):
    """A long track on which a name came late and the class became clear."""
    p = run.points[(run.points.track.str[0] == "T") & run.points.ok]
    best, top = None, -1
    for t, g in p.groupby("track"):
        named = g[g.address != ""]
        if len(g) < 25 or named.empty or run.purity[t] < 0.95:
            continue
        wait = named.issued.iloc[0] - g.issued.iloc[0]
        if wait < 1800:
            continue
        score = len(g) + 20 * g.cls.nunique() + 30 * (g.speed_true.std() if "speed_true" in g else 0)
        if score > top:
            best, top = t, score
    return best


def plot_story(run, out):
    t = choose_story(run)
    if t is None:
        print("no track for a story")
        return
    g = run.points[(run.points.track == t) & run.points.ok]
    ent = run.entities[g.entity.iloc[0]]
    named = g[g.address != ""].iloc[0]
    fig, axes = plt.subplots(3, 1, figsize=(11, 8), sharex=True)
    x = hour(run, g.t)
    s = run.states[(run.states.object == ent["id"]) & (run.states.t >= g.t.min()) & (run.states.t <= g.t.max())]
    axes[0].plot(hour(run, s.t), np.hypot(s.ve, s.vn), color="#9b9b9b", lw=2.5, label="truth")
    axes[0].plot(x, np.hypot(g.ve, g.vn), "o", color=COLOR["maritime"], ms=4, label="track")
    axes[0].set(ylabel="Speed, m/s", title=f"Track {t}, in truth {ent['class'].replace('_', ' ')} {ent['name']}")
    axes[1].fill_between(x, 0, 2 * g.sigma, color="#cce3fd", lw=0, label="two stated sigma")
    axes[1].plot(x, g.err, "o", color=COLOR["maritime"], ms=4, label="true error")
    axes[1].set(ylabel="Position error, m", ylim=(0, None))
    # Class probabilities of every point, from the file.
    import json
    rows = []
    for line in open(f"{run.folder}/points.jsonl"):
        if f'"track":"{t}"' in line[:200]:
            q = json.loads(line)
            for c in q.get("classes") or []:
                rows.append((q["issued"] / 1000, c["name"], c["probability"]))
    c = pd.DataFrame(rows, columns=["t", "cls", "p"]).pivot_table(index="t", columns="cls", values="p", aggfunc="last").fillna(0)
    order = c.mean().sort_values(ascending=False).index[:5]
    for k, name in enumerate(order):
        axes[2].step(hour(run, c.index), c[name], where="post", color=SERIES[k], lw=2, label=name.replace("_", " "))
    axes[2].set(ylabel="Probability of the class", ylim=(0, 1.02), xlabel="Hours since the start of the run (top two: time of the state; bottom: time of issue)")
    for a in axes:
        a.axvline(hour(run, named.issued), color=INK, lw=1, ls=":")
        grid(a)
        a.legend(loc="upper left", bbox_to_anchor=(1.005, 1), fontsize=8)
    axes[0].annotate(f"name arrives:\n{named['name'] or named['address']}", (hour(run, named.issued), axes[0].get_ylim()[0]), xytext=(5, 6), textcoords="offset points", va="bottom", fontsize=8)
    fig.tight_layout()
    fig.savefig(f"{out}/story.png")
    plt.close(fig)


def plot_completeness(run, out):
    p = run.points[run.points.track.str[0] != "S"]
    mti = run.links[(run.links.feed == "mti") & (run.links.entity != "")]
    times = np.arange(run.times[0] + 1800, run.times[-1], 900)
    alive = {}
    for (t, e), g in p.groupby(["track", "entity"]):
        alive.setdefault(e, []).append((g.issued.min(), g.issued.max() if (g.status == "dropped").any() else np.inf))
    detections = {e: np.sort(g.available.values) for e, g in mti.groupby("entity")}
    kind = {i: k for k, i in run.names.items()}
    speed = np.hypot(run.grid["ve"].astype(float), run.grid["vn"].astype(float))
    rows = []
    for t in times:
        k = np.searchsorted(run.times, t)
        for i in np.where(speed[:, k] > 1.5)[0]:
            e = kind[i]
            d = detections.get(e, np.empty(0))
            n = np.searchsorted(d, t) - np.searchsorted(d, t - 3600)
            rows.append((t, run.grid["type"][i, k], run.entities[e]["class"], n >= 3, any(a <= t < b for a, b in alive.get(e, []))))
    m = pd.DataFrame(rows, columns=["t", "domain", "cls", "seen", "has"])
    fig, axes = plt.subplots(1, 3, figsize=(13.5, 4.6), gridspec_kw={"width_ratios": [1, 1, 1.1]})
    for a, sel, title in ((axes[0], m, "Everything that moves"), (axes[1], m[m.seen], "Of these, seen by radar three times in the last hour")):
        for d in DOMAINS:
            g = sel[sel.domain == d].groupby("t").has.agg(["mean", "size"])
            g = g[g["size"] >= 5]
            a.plot(hour(run, g.index), 100 * g["mean"], color=COLOR[d], lw=2, label=f"{d}: mean {100 * sel[sel.domain == d].has.mean():.0f} %")
        a.set(ylim=(0, 102), xlabel="Hours since the start of the run", ylabel="Has a live track, %", title=title)
        a.legend(loc="lower right", fontsize=8)
        grid(a)
    last = p[p.true_class != ""].groupby("track").last()
    c = pd.DataFrame({"n": last.groupby("true_class").size(), "right": 100 * (last.cls == last.true_class).groupby(last.true_class).mean()})
    c = c[c.n >= 5].sort_values("right")
    a = axes[2]
    a.barh([f"{i.replace('_', ' ')} ({n})" for i, n in zip(c.index, c.n)], c.right, height=0.7, color=[COLOR[{"g": "ground", "m": "maritime", "a": "air"}[run.entities_kind[i][0]]] for i in c.index])
    a.set(xlim=(0, 100), xlabel="Tracks whose likeliest class at the end is right, %", title="Class, by true class (tracks)")
    a.tick_params(axis="y", labelsize=7)
    grid(a, "x")
    fig.tight_layout()
    fig.savefig(f"{out}/completeness.png")
    plt.close(fig)


def draw(run, out):
    os.makedirs(out, exist_ok=True)
    for f in (plot_map, plot_errors, plot_story, plot_completeness):
        f(run, out)
