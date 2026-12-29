"""Draws the plots of REPORT.md from docs/fusion/results/*.json.

    pip install matplotlib && python3 docs/fusion/plots.py
"""
import json, pathlib
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt

HERE = pathlib.Path(__file__).parent
INK, SOFT, GRID = "#191919", "#666666", "#e4e4e4"
BLUE, ORANGE, AQUA, GRAY = "#257de0", "#f47230", "#00b894", "#9a9a9a"
plt.rcParams.update({"font.family": "DejaVu Sans", "font.size": 10, "text.color": INK, "axes.labelcolor": SOFT, "xtick.color": SOFT,
                     "ytick.color": SOFT, "axes.edgecolor": GRID, "axes.grid": True, "grid.color": GRID, "grid.linewidth": 0.8,
                     "axes.axisbelow": True, "axes.spines.top": False, "axes.spines.right": False, "axes.spines.left": False,
                     "lines.linewidth": 2, "figure.facecolor": "white", "savefig.dpi": 200})
SEEDS = ["104", "105"]


def load(name):
    return json.load(open(HERE / "results" / f"{name}.json"))


def mean(name, f):
    return sum(f(load(f"{name}-{s}")) for s in SEEDS) / len(SEEDS)


def title(ax, head, sub):
    ax.set_title(head, loc="left", fontsize=12, fontweight="bold", color=INK, pad=24)
    ax.text(0, 1.03, sub, transform=ax.transAxes, fontsize=9, color=SOFT)


def save(fig, name):
    fig.savefig(HERE / "plots" / f"{name}.png", bbox_inches="tight", pad_inches=0.15)
    plt.close(fig)


def steps():
    rows = [("Tracker alone", "all", "Tracker", GRAY), ("Joined on kinematics", "kin", "Fused", BLUE), ("+ size, RCS, HRR, terrain", "feat", "Fused", BLUE),
            ("+ self reports", "rep", "Fused", BLUE), ("+ images", "img", "Fused", BLUE), ("+ signals", "all", "Fused", BLUE),
            ("+ scores for the tracker", "hook", "Fused", BLUE)]
    fig, ax = plt.subplots(figsize=(7.6, 3.6))
    for i, (label, run, who, color) in enumerate(rows):
        v = mean(run, lambda r: r[who]["F1"])
        ax.barh(i, v, height=0.52, color=color)
        for s in SEEDS:
            ax.plot(load(f"{run}-{s}")[who]["F1"], i, "o", ms=5, mfc="white", mec=INK, mew=1)
        ax.text(max(load(f"{run}-{s}")[who]["F1"] for s in SEEDS) + 0.015, i, f"{v:.2f}", va="center", color=INK)
    ax.set_yticks(range(len(rows)), [r[0] for r in rows], color=INK)
    ax.invert_yaxis()
    ax.set_xlim(0, 1)
    ax.grid(axis="y", visible=False)
    ax.tick_params(length=0)
    title(ax, "What each step adds to keeping identities", "Identity F1 over 8 hours. Bars: mean of two simulated days that nothing was learned from. Dots: each day.")
    save(fig, "steps")


def groups():
    names = ["ground, reports", "ground, silent", "cross-domain, silent", "air, reports", "air, silent", "maritime, reports", "maritime, silent"]
    fig, ax = plt.subplots(figsize=(7.6, 3.6))
    for i, g in enumerate(names):
        a, b = mean("all", lambda r: r["TrackerGroups"][g]["F1"]), mean("all", lambda r: r["FusedGroups"][g]["F1"])
        ax.plot([a, b], [i, i], color=GRID, lw=5, solid_capstyle="round", zorder=1)
        ax.plot(a, i, "o", ms=9, color=GRAY, mec="white", mew=1.5, label="Tracker alone" if i == 0 else None)
        ax.plot(b, i, "o", ms=9, color=BLUE, mec="white", mew=1.5, label="With fusion" if i == 0 else None)
    ax.set_yticks(range(len(names)), [n.replace(", reports", ", reports itself").capitalize() for n in names], color=INK)
    ax.invert_yaxis()
    ax.set_xlim(0, 1)
    ax.set_xlabel("Identity F1, mean of two days")
    ax.grid(axis="y", visible=False)
    ax.tick_params(length=0)
    ax.legend(frameon=False, loc="lower left", bbox_to_anchor=(0, -0.32), ncols=2)
    title(ax, "Who gains", "Entities that report themselves gain most. Silent ones on the ground and in the air stay hard.")
    save(fig, "groups")


def hindsight():
    lags = [0, 10, 30, 60, 120, 240]
    fig, axes = plt.subplots(1, 2, figsize=(8.4, 3.5), sharey=True)
    for ax, g, name in zip(axes, ["reports", "silent"], ["Entities that report themselves", "Entities that never do"]):
        for j, color, who in [(0, GRAY, "Tracker"), (1, BLUE, "Fusion")]:
            y = [100 * mean("all", lambda r: r["Lag"][g][i][j]["Near"]) for i in range(len(lags))]
            ax.plot(range(len(lags)), y, color=color, marker="o", ms=6, mec="white", mew=1.2)
            ax.text(len(lags) - 0.85, y[-1], who, va="center", color=INK)
        ax.set_xticks(range(len(lags)), ["now", "10 m", "30 m", "1 h", "2 h", "4 h"])
        ax.set_xlim(-0.2, len(lags) + 0.4)
        ax.set_ylim(0, 100)
        ax.grid(axis="x", visible=False)
        ax.tick_params(length=0)
        ax.set_xlabel("How long ago")
        title(ax, name, "Share of the time that the place is known, %")
    save(fig, "hindsight")


def library():
    rows = [("Right library", "all"), ("Wrong on purpose", "wrong"), ("Wrong, then taught by\nentities that report", "taught")]
    fig, axes = plt.subplots(1, 2, figsize=(8.4, 2.7), sharey=True)
    for ax, f, head, top in [(axes[0], lambda r: 100 * r["Class"]["Top"], "Class is right, % of detections", 100), (axes[1], lambda r: r["Fused"]["F1"], "Identity F1", 1)]:
        for i, (label, run) in enumerate(rows):
            v = mean(run, f)
            ax.barh(i, v, height=0.5, color=BLUE)
            ax.text(v + top * 0.02, i, f"{v:.0f}" if top == 100 else f"{v:.2f}", va="center")
        ax.set_yticks(range(len(rows)), [r[0] for r in rows], color=INK)
        ax.set_xlim(0, top * 1.08)
        ax.grid(axis="y", visible=False)
        ax.tick_params(length=0)
        ax.set_title(head, loc="left", fontsize=11, fontweight="bold")
    axes[0].invert_yaxis()
    save(fig, "library")


def chances():
    fig, ax = plt.subplots(figsize=(4.4, 4))
    s = {}
    for d in SEEDS:
        for b in load(f"all-{d}")["Calibration"]:
            k = min(9, int(b["Stated"] * 10))
            n, x, y = s.get(k, (0, 0, 0))
            s[k] = (n + b["N"], x + b["N"] * b["Stated"], y + b["N"] * b["Actual"])
    ax.plot([0, 100], [0, 100], color=SOFT, lw=1.5, ls=(0, (6, 4)))
    ax.text(60, 52, "as stated", color=SOFT, rotation=45, ha="center", va="center", fontsize=9)
    ks = sorted(s)
    ax.plot([100 * s[k][1] / s[k][0] for k in ks], [100 * s[k][2] / s[k][0] for k in ks], color=BLUE, marker="o", ms=7, mec="white", mew=1.2)
    ax.set_xlabel("Stated probability of a match, %")
    ax.set_ylabel("Right, %")
    ax.tick_params(length=0)
    title(ax, "Can the probabilities be trusted?", f"{sum(v[0] for v in s.values()):,} matches between pieces")
    save(fig, "chances")


def gate():
    c = json.load(open(HERE / "results" / "gate.json"))["Curve"]
    fig, ax = plt.subplots(figsize=(5.4, 3.6))
    x, y = [100 * p[2] for p in c if p[2] < 0.03], [100 * p[1] for p in c if p[2] < 0.03]
    ax.plot(x, y, color=BLUE)
    half = min(c, key=lambda p: abs(p[0] - 0.5))
    ax.plot(100 * half[2], 100 * half[1], "o", ms=9, color=BLUE, mec="white", mew=1.5)
    ax.annotate(f"flag above 50 %:\ncatches {100*half[1]:.0f} %, wrong for {100*half[2]:.1f} %", (100 * half[2], 100 * half[1]), (0.6, 82), color=INK,
                arrowprops=dict(arrowstyle="-", color=SOFT, lw=1))
    ax.set_xlim(0, 3)
    ax.set_ylim(70, 100.5)
    ax.set_xlabel("True detections that are flagged, %")
    ax.set_ylabel("False alarms that are flagged, %")
    ax.tick_params(length=0)
    title(ax, "Flags before the tracker", "One simulated 6 h run that nothing was learned from")
    save(fig, "gate")


def example():
    e = json.load(open(HERE / "results" / "example.json"))
    fig, axes = plt.subplots(2, 1, figsize=(8, 6.4), sharex=True, sharey=True, gridspec_kw={"hspace": 0.42})
    t0 = e["Truth"][0][0]
    hour = lambda t: (t - t0) / 3600
    tracks = sorted(e["Tracks"].values(), key=lambda t: t[0][0])
    for ax in axes:
        ax.plot([hour(p[0]) for p in e["Truth"]], [p[2] for p in e["Truth"]], color="#d5d5d5", lw=7, solid_capstyle="round", zorder=1)
        ax.tick_params(length=0)
        ax.set_ylabel("Latitude")
    for i, t in enumerate(tracks):
        axes[0].plot([hour(p[0]) for p in t], [p[2] for p in t], color=[BLUE, ORANGE, AQUA][i % 3], marker=".", ms=7, zorder=2)
        axes[0].annotate(str(i + 1), (hour(t[len(t) // 2][0]), t[len(t) // 2][2]), (0, 11), textcoords="offset points", color=INK, fontsize=9, ha="center")
    path = e["Record"]["path"]
    axes[1].plot([hour(p["t"] / 1000) for p in path], [p["lat"] for p in path], color=BLUE, zorder=3)
    axes[0].set_ylim(35.7, 36.72)
    axes[1].set_xlabel("Hours since it was first seen")
    c = e["Record"]["classes"][0]["name"].replace("_", " ")
    title(axes[0], f"To the tracker, this truck was {len(tracks)} things", "Its detections, numbered by track. The true way is gray. It never reported itself.")
    title(axes[1], "To the fusion, it is one", f"A {c}, {e['Record']['length_m']:.0f} m long. The path is smoothed over all passes.")
    save(fig, "example")


MEMORY = [("0.5", "30 min"), ("1", "1 h"), ("2", "2 h"), ("4", "4 h"), ("8", "8 h"), ("12", "12 h"), ("18", "18 h"), ("24", "24 h"), ("36", "36 h")]
WORLDS = [("A", "36 hours, one simulated world", BLUE), ("B", "24 hours, another one", ORANGE)]


def memory():
    """What a longer memory costs and brings, as a curve to pick a point from."""
    fig, (a, b) = plt.subplots(1, 2, figsize=(9.6, 4.2), gridspec_kw={"wspace": 0.28})
    for w, label, color in WORLDS:
        rows = [(name, load(f"mem{w}{h}")) for h, name in MEMORY if (HERE / "results" / f"mem{w}{h}.json").exists()]
        a.plot([100 * (1 - r["Fused"]["Purity"]) for _, r in rows], [r["Fused"]["PerEntity"] for _, r in rows], "-o", color=color, ms=6, mec="white", mew=1.2, label=label)
        b.plot([r["Remembered"] for _, r in rows], [r["Fused"]["F1"] for _, r in rows], "-o", color=color, ms=6, mec="white", mew=1.2)
        for name, r in rows:
            if name in ("30 min", "1 h", "12 h") and not (w == "B" and name == "1 h"):
                a.annotate(name, (100 * (1 - r["Fused"]["Purity"]), r["Fused"]["PerEntity"]), xytext=(0, 8), textcoords="offset points", fontsize=8, color=INK, ha="center")
            if name in ("30 min", "4 h", "12 h", "24 h"):
                b.annotate(name, (r["Remembered"], r["Fused"]["F1"]), xytext=(0, 8), textcoords="offset points", fontsize=8, color=INK, ha="center")
    title(a, "Broken against mixed up", "Down and to the left is better.")
    a.set_xlabel("Detections that are mixed into another entity (%)")
    a.set_ylabel("Identities per entity")
    title(b, "What has to be kept at hand", "Up and to the left is better.")
    b.set_xlabel("Entities within memory")
    b.set_ylabel("Identity F1")
    b.set_xlim(left=0)
    b.set_ylim(0.5, 0.62)
    a.set_ylim(3, 5)
    a.legend(frameon=False, fontsize=8, loc="lower left")
    save(fig, "memory")


def tracker():
    """Ways to run the tracker: alone, and with the fusion behind it."""
    rows = [("Purely kinematic", "all"), ("Class and size in its state", "state"), ("Regions without handoffs", "tile2"), ("Always the right one of close choices", "oracle2")]
    fig, ax = plt.subplots(figsize=(7.6, 2.9))
    for i, (label, run) in enumerate(rows):
        t, f = (mean(run, lambda r: r[k]["F1"]) for k in ("Tracker", "Fused"))
        ax.plot([t, f], [i, i], color=GRID, lw=3, zorder=1)
        ax.plot(t, i, "o", ms=9, color=GRAY, mec="white", mew=1.5, label="Tracker alone" if i == 0 else None)
        ax.plot(f, i, "o", ms=9, color=BLUE, mec="white", mew=1.5, label="With the fusion behind it" if i == 0 else None)
        ax.text(t - 0.012, i, f"{t:.2f}", ha="right", va="center", color=INK)
        ax.text(f + 0.012, i, f"{f:.2f}", ha="left", va="center", color=INK)
    ax.set_yticks(range(len(rows)), [r[0] for r in rows], color=INK)
    ax.set_ylim(len(rows) - 0.4, -0.6)
    ax.set_xlim(0.4, 1)
    ax.grid(axis="y", visible=False)
    ax.tick_params(length=0)
    ax.legend(frameon=False, fontsize=8, loc="upper right")
    title(ax, "What a different tracker would change", "Identity F1 over 8 hours, mean of two simulated days. The last row knows the truth: it is a ceiling.")
    save(fig, "tracker")


if __name__ == "__main__":
    for f in [steps, groups, hindsight, library, chances, gate, example, tracker, memory]:
        f()
