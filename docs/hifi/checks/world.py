"""Plots and independent checks of the simulated world.

    mkdir /tmp/w && DUMP=/tmp/w go test -run Dump ./internal/hifi/world && python3 docs/hifi/checks/world.py /tmp/w

It works on the dumped positions alone (a day, each minute for everybody and each
second for a few) and differentiates them itself. The coast in the maps comes from
the embedded water mask, the roads and lanes from places.json.gz."""
import collections, gzip, json, os, sys
import numpy as np
from PIL import Image
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.collections import LineCollection, PolyCollection

src = sys.argv[1]
root = os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../..")
data, out = root + "/internal/hifi/world/data/", root + "/docs/hifi/plots/world/"
BLUE, ORANGE, AQUA, INK, SOFT, GRID = "#257de0", "#f47230", "#00b894", "#191919", "#666666", "#e4e4e4"
plt.rcParams.update({"font.size": 9, "axes.edgecolor": "#bbbbbb", "axes.labelcolor": SOFT, "text.color": INK, "xtick.color": SOFT, "ytick.color": SOFT, "axes.titlesize": 10,
                     "axes.titlelocation": "left", "axes.spines.top": False, "axes.spines.right": False, "axes.grid": False, "savefig.dpi": 150, "lines.linewidth": 1.5})
COLS = "sec num dom phase site lon lat alt ve vn vu hdg pitch roll".split()
rows = lambda f, n=14: np.fromfile(f"{src}/{f}", np.float32).reshape(-1, n)
info = json.load(open(src + "/entities.json"))
E, PH = info["entities"], info["phases"]
sites = json.load(open(src + "/sites.json"))
M = rows("minutes.bin")
N = len(E)
M = M.reshape(-1, N, 14)
places = json.loads(gzip.open(data + "places.json.gz").read())
wet = np.frombuffer(gzip.open(data + "water.bin.gz").read(), np.uint8).reshape(14400, 2400)
wet = np.bitwise_xor.accumulate(wet, axis=0)
wet = np.unpackbits(wet, axis=1, bitorder="little")
AWAY = PH.index("away")
cls = np.array([e["Class"] for e in E])
kinds = {"maritime": "sea", "air": "air", "ground": "ground"}


def kind_codes():
    """Which number stands for which domain: learnt from cars, tankers and cruising aircraft."""
    d = M[0, :, 2]
    return {int(d[cls == "car"][0]): ("ground", ORANGE), int(d[(cls == "tanker") & (M[0, :, 3] != AWAY)][0]): ("sea", BLUE),
            int(M[:, :, 2][M[:, :, 3] == PH.index("cruise")][0]): ("air", AQUA)}


DOMAIN = kind_codes()


def save(f, name, dpi=150):
    f.savefig(out + name, dpi=dpi, facecolor="white")
    plt.close(f)
    # 96 colours are plenty here and keep the files small.
    Image.open(out + name).convert("RGB").quantize(96, kmeans=3, dither=Image.Dither.NONE).save(out + name, optimize=True, dpi=(dpi, dpi))
    print(name, os.path.getsize(out + name) >> 10, "kB")


def coast(a, step=6):
    a.imshow(wet[::step, ::step], origin="lower", extent=(21.5, 37.5, 29.5, 41.5), cmap=matplotlib.colors.ListedColormap(["#f3f0ea", "#ffffff"]), interpolation="nearest", zorder=0)
    a.contour(np.linspace(21.5, 37.5, 19200 // step), np.linspace(29.5, 41.5, 14400 // step), wet[::step, ::step], [.5], colors="#9a9a9a", linewidths=.35, zorder=1)
    a.set(xlim=(22, 37), ylim=(30, 41), aspect=1 / np.cos(np.radians(35.5)))


def tracks():
    f, ax = plt.subplots(2, 2, figsize=(12.5, 11.2), constrained_layout=True)
    for a, (code, (name, colour)) in zip(ax.flat, sorted(DOMAIN.items(), key=lambda v: ["sea", "air", "ground"].index(v[1][0]))):
        coast(a)
        if name == "ground":
            P = np.array(places["nodes"]).reshape(-1, 2)
            e = np.array(places["edges"]).reshape(-1, 3)
            a.add_collection(LineCollection(P[e[:, :2]], colors="#c9c4ba", linewidths=.4, zorder=2))
        segs = []
        for i in range(N):
            t = M[:, i]
            ok = (t[:, 2] == code) & (t[:, 3] != AWAY)
            k = ok[1:] & ok[:-1] & (np.hypot(*(t[1:, 8:10]).T) > .05)
            segs.append(np.stack([t[:-1][k][:, 5:7], t[1:][k][:, 5:7]], 1))
        s = np.concatenate(segs)
        a.add_collection(LineCollection(s, colors=colour, linewidths=.35 if name != "air" else .25, alpha=.55, zorder=3))
        n = len({i for i in range(N) if (M[:, i, 2] == code).any()})
        a.set_title(f"{name.capitalize()}: 24 h of movement, {n} entities")
        a.set(xlabel="longitude, degrees", ylabel="latitude, degrees")
    a = ax.flat[3]
    coast(a, 2)
    segs = []
    for i in range(N):
        t = M[:, i]
        ok = (t[:, 3] != AWAY) & (np.hypot(t[:, 8], t[:, 9]) > .05) & (np.isin(cls[i], ["container_ship", "bulk_carrier", "tanker"]))
        k = ok[1:] & ok[:-1]
        segs.append(np.stack([t[:-1][k][:, 5:7], t[1:][k][:, 5:7]], 1))
    a.add_collection(LineCollection(np.concatenate(segs), colors=BLUE, linewidths=.6, alpha=.7, zorder=3))
    for p in sites:
        if p["Kind"] == "port":
            a.plot(p["Lon"], p["Lat"], "o", ms=5, mfc="white", mec=INK, zorder=5)
            a.annotate(p["Name"], (p["Lon"], p["Lat"]), (6, 3), textcoords="offset points", fontsize=8, clip_on=True)
    a.set(xlim=(31.4, 33), ylim=(29.95, 31.9), xlabel="longitude, degrees", ylabel="latitude, degrees")
    a.set_title("Merchant ships between Damietta, Port Said and the Suez Canal")
    save(f, "tracks.png", 125)


SHAPE = {"water": "#dbe9f8", "land": "#f0ece3", "quay": "#c4c0b8", "breakwater": "#8f897e", "yard": "#ddd8cc", "road": "#a8a49c", "crane": "#f2a600", "containers": "#c9705f", "tank": "#ffffff", "building": "#b3a598",
         "trees": "#a5c193", "runway": "#5a5a5a", "taxiway": "#a5a5a5", "apron": "#cbcbcb", "hangar": "#8f9db0", "field": "#dfe8c9", "wall": "#555555"}


def draw(a, p, t, box):
    """One site with its slots (outlines) and who is there at minute t (filled)."""
    for s in p["Shapes"]:
        a.add_patch(plt.Polygon(s["Poly"], fc=SHAPE[s["Kind"]], ec="#777777" if s["Kind"] not in ("water", "land", "field") else "none", lw=.25))
    for q in p["Slots"]:
        h = q["Heading"]
        d, r = np.array([np.sin(h), np.cos(h)]), np.array([np.cos(h), -np.sin(h)])
        w = {"berth": .16, "parking": .24}.get(q["Kind"], .5) * q["MaxLength"]
        c = np.array([q["E"], q["N"]])
        L = q["MaxLength"]
        a.add_patch(plt.Polygon([c + d * L / 2 + r * w / 2, c + d * L / 2 - r * w / 2, c - d * L / 2 - r * w / 2, c - d * L / 2 + r * w / 2], fc="none", ec="#8a8a8a", lw=.35))
    kx = 111320 * np.cos(np.radians(p["Lat"])) * (1 + .00335 * np.sin(np.radians(p["Lat"])) ** 2)
    ky = 111132.95 - 559.85 * np.cos(2 * np.radians(p["Lat"]))
    n = 0
    for i in range(N):
        s = M[t, i]
        if s[3] == AWAY:
            continue
        # Single precision degrees are good to about 0.2 m here.
        x, y = (float(s[5]) - p["Lon"]) * kx, (float(s[6]) - p["Lat"]) * ky
        if not (box[0] < x < box[1] and box[2] < y < box[3]) or s[7] > p["Alt"] + 60:
            continue
        h, L, w = np.radians(s[11]), E[i]["Length"], E[i]["Width"]
        d, r, c = np.array([np.sin(h), np.cos(h)]), np.array([np.cos(h), -np.sin(h)]), np.array([x, y])
        if E[i]["Kind"] == "air":
            o = [(.5, .05), (.2, .06), (0, .5), (-.12, .5), (-.05, .06), (-.38, .05), (-.48, .2), (-.5, .2), (-.5, 0)]
            o = o + [(u, -v) for u, v in o[::-1]]
        elif E[i]["Kind"] == "maritime":
            o = [(.5, 0), (.36, .5), (-.5, .5), (-.5, -.5), (.36, -.5)]
        else:
            o = [(.5, .5), (-.5, .5), (-.5, -.5), (.5, -.5)]
        a.add_patch(plt.Polygon([c + d * u * L + r * v * w for u, v in o], fc=DOMAIN[int(s[2])][1], ec=INK, lw=.3, zorder=5))
        n += 1
    a.set(xlim=box[:2], ylim=box[2:], aspect=1, xlabel="metres east", ylabel="metres north")
    a.set_title(p["Name"] + (" " + p["Kind"] if p["Kind"] != "ground" else "") + f", entities here: {n}")


def layouts():
    by = {(p["Kind"], p["Name"]): p for p in sites}
    t = 9 * 60
    g = max((p for p in sites if p["Kind"] == "ground"), key=lambda p: sum(M[t, :, 4] == p["Num"]))
    f, ax = plt.subplots(2, 3, figsize=(15, 10), constrained_layout=True)
    h = by["port", "Haifa"]
    todo = [(h, (-2300, 2300, -2300, 2300)), (by["port", "Port Said East"], (-2300, 2300, -2300, 2300)), (h, (-300, 800, -1400, -300)),
            (by["airfield", "Larnaca"], (-1500, 1500, -1500, 1500)), (by["airfield", "Athens"], (-2600, 2600, -2600, 2600)), (g, (-g["Radius"], g["Radius"], -g["Radius"], g["Radius"]))]
    for a, (p, b) in zip(ax.flat, todo):
        draw(a, p, t, b)
    ax.flat[2].set_title("Haifa port, detail: " + ax.flat[2].get_title("left").split(", ")[1])
    f.legend(handles=[plt.Rectangle((0, 0), 1, 1, fc=c) for _, c in DOMAIN.values()] + [plt.Rectangle((0, 0), 1, 1, fc="none", ec="#8a8a8a")],
             labels=[f"entity, domain {n} now" for n, _ in DOMAIN.values()] + ["slot"], loc="outside lower center", ncol=4, frameon=False)
    save(f, "sites.png")


S = rows("seconds.bin")


def single(i):
    s = S[S[:, 1] == i].astype(float)
    return s


def spans(a, s, only=None):
    """Shades the phases and names the long ones."""
    t = s[:, 0] / 3600
    cut = np.r_[0, np.nonzero(np.diff(s[:, 3]))[0] + 1, len(s)]
    return [(t[a0], t[b0 - 1], PH[int(s[a0, 3])], int(s[a0, 2])) for a0, b0 in zip(cut[:-1], cut[1:])]


def window(s, want):
    """Hours around the first full spell between two parked phases that holds `want`."""
    sp = spans(None, s)
    k = next(i for i, x in enumerate(sp) if x[2] == want and x[0] > .3)
    a = b = k
    while a > 0 and sp[a - 1][2] != "parked":
        a -= 1
    while b + 1 < len(sp) and sp[b + 1][2] != "parked":
        b += 1
    return max(0, sp[a][0] - .05), min(24, sp[b][1] + .05), sp[a:b + 1]


def history(ax, s, want, title, bank=True):
    t0, t1, sp = window(s, want)
    k = (s[:, 0] / 3600 >= t0) & (s[:, 0] / 3600 <= t1)
    s = s[k]
    t = (s[:, 0] - s[0, 0]) / 60
    off = s[0, 0] / 60
    v = np.hypot(s[:, 8], s[:, 9])
    for a, y, lab in ((ax[0], v, "speed, m/s"), (ax[1], s[:, 7], "height, m"), (ax[2], s[:, 13] if bank else s[:, 12], "bank, degrees" if bank else "pitch, degrees")):
        for code, (n, c) in DOMAIN.items():
            a.plot(t, np.where(s[:, 2] == code, y, np.nan), color=c, lw=1.2)
        a.set_ylabel(lab)
        a.set_xlim(t[0], t[-1])
        a.grid(axis="y", color=GRID, lw=.6)
        for x in sp:
            a.axvline(x[0] * 60 - off, color="#cccccc", lw=.5, zorder=0)
    ax[0].set_title(title)
    last = -99
    for x in sp:
        m = (x[0] + x[1]) * 30 - off
        if (x[1] - x[0]) * 60 > (t[-1]) * .055 and m - last > t[-1] * .05:
            ax[0].text(m, 1.0, x[2].replace("_", " "), transform=ax[0].get_xaxis_transform(), ha="center", va="top", fontsize=7, color=SOFT, rotation=90 if (x[1] - x[0]) * 60 < t[-1] * .12 else 0)
            last = m
    ax[2].set_xlabel("minutes")


def histories():
    f, ax = plt.subplots(6, 2, figsize=(13, 14), constrained_layout=True)
    pick = lambda c, ph: next(i for i in info["followed"][c] if any(x[2] == ph and x[0] > .3 for x in spans(None, single(i))))
    for (r, c), (cl, ph, ti, bank) in zip([(0, 0), (0, 1), (3, 0), (3, 1)], [("seaplane", "ramp", "Seaplane: ramp, water, air", True), ("amphibious_vehicle", "swimming", "Amphibious vehicle: road, water, road", False),
                                                                    ("airliner", "climb", "Airliner between two airfields", True), ("fighter", "training", "Fighter on a training flight", True)]):
        history(ax[r:r + 3, c], single(pick(cl, ph)), ph, ti, bank)
    f.legend(handles=[plt.Line2D([], [], color=c, lw=2) for _, c in DOMAIN.values()], labels=["domain " + n for n, _ in DOMAIN.values()], loc="outside lower center", ncol=3, frameon=False)
    save(f, "histories.png")


def activity():
    f, ax = plt.subplots(2, 3, figsize=(13, 6), constrained_layout=True, sharex=True)
    h = M[:, 0, 0] / 3600 + 2
    groups = [("Cars and pickups driving", ["car", "pickup"]), ("Lorries driving", ["tractor_trailer", "box_truck"]), ("Airline aircraft in the air", ["airliner", "widebody", "turboprop"]),
              ("Fishing boats at sea", ["fishing_boat"]), ("Merchant ships under way", ["container_ship", "bulk_carrier", "tanker"]), ("Light aircraft and helicopters flying", ["light_aircraft", "helicopter"])]
    air = [k for k, v in DOMAIN.items() if v[0] == "air"][0]
    for a, (n, cs) in zip(ax.flat, groups):
        k = np.isin(cls, cs)
        m = M[:, k]
        if E[int(np.nonzero(k)[0][0])]["Kind"] == "air":
            y, c = (m[:, :, 2] == air) & (m[:, :, 3] != AWAY), AQUA
        elif E[int(np.nonzero(k)[0][0])]["Kind"] == "maritime":
            y, c = np.isin(m[:, :, 3], [PH.index(p) for p in ("underway", "fishing")]), BLUE
        else:
            y, c = np.hypot(m[:, :, 8], m[:, :, 9]) > .5, ORANGE
        y = y.mean(1) * 100
        a.fill_between(h, y, color=c, alpha=.12, lw=0)
        a.plot(h, y, color=c)
        a.set(title=f"{n}, % of {k.sum()}", ylim=(0, None), xlim=(2, 26), xticks=range(2, 27, 4), xticklabels=[f"{x % 24}:00" for x in range(2, 27, 4)])
        a.grid(axis="y", color=GRID, lw=.6)
    for a in ax[1]:
        a.set_xlabel("local time (UTC+2)")
    save(f, "activity.png")


def sky():
    s = rows("sky.bin", 8)
    f, ax = plt.subplots(2, 3, figsize=(14, 7.6), constrained_layout=True)
    T = np.unique(s[:, 0])
    print("cloud: mean %.2f, share below 0.1: %.2f; mean wind %.1f m/s" % (s[:, 3].mean(), (s[:, 3] < .1).mean(), np.hypot(s[:, 5], s[:, 6]).mean()))
    nx = len(np.unique(s[:, 1]))
    for a, t in zip(ax[0], T[1:4]):
        k = s[s[:, 0] == t].reshape(-1, nx, 8)
        im = a.imshow(k[..., 3], origin="lower", extent=(22, 37, 30, 41), cmap=matplotlib.colors.LinearSegmentedColormap.from_list("c", ["#ffffff", "#9fb4cc", "#3d5673"]), vmin=0, vmax=1, aspect=1.22)
        a.contourf(k[0, :, 1], k[:, 0, 2], k[..., 4], [1, 100], colors=[ORANGE], alpha=.55)
        a.contour(np.linspace(21.5, 37.5, 1600), np.linspace(29.5, 41.5, 1200), wet[::12, ::12], [.5], colors=INK, linewidths=.4)
        q = np.s_[::12, ::12]
        a.quiver(k[..., 1][q], k[..., 2][q], k[..., 5][q], k[..., 6][q], color=INK, scale=220, width=.0025)
        a.set(title=f"Cloud, wind and rain (orange, over 1 mm/h) at {int(t):02d}:00 UTC", xlim=(22, 37), ylim=(30, 41))
    f.colorbar(im, ax=ax[0], label="cloud cover, share of sky", shrink=.8)
    a = ax[1, 0]
    a.hist(s[:, 3], np.linspace(0, 1, 21), weights=np.full(len(s), 100 / len(s)), color=BLUE, rwidth=.9)
    a.set(title="Cloud cover over the region and the day", xlabel="share of sky", ylabel="% of places and times")
    a = ax[1, 1]
    w = s[:, 7] > 0
    v = np.hypot(s[w, 5], s[w, 6])
    k = np.random.default_rng(1).choice(len(v), 4000, replace=False)
    a.plot(v[k], s[w, 7][k], ".", ms=3, color=BLUE, alpha=.4)
    a.set(title="Sea state follows the wind", xlabel="wind over the sea, m/s", ylabel="Douglas sea state")
    b = [0, .3, 1.5, 3.3, 5.5, 8, 10.8, 13.9, 17.2, 20.7]  # Beaufort limits and the usual sea state with each
    for i, d in enumerate([0, 1, 1, 2, 3, 4, 5, 6, 7]):
        a.plot([b[i], b[i + 1]], [d + .5] * 2, color=INK, lw=1)
    a.text(.3, 7.3, "black: usual state for each Beaufort force", fontsize=8, color=SOFT)
    a = ax[1, 2]
    a.hist(v, np.arange(0, 20), weights=np.full(len(v), 100 / len(v)), color=BLUE, rwidth=.9)
    a.set(title="Wind over the sea", xlabel="m/s", ylabel="% of places and times")
    save(f, "weather.png")


def limits():
    """Rates from differences of position alone, second by second, for the followed ones."""
    f, ax = plt.subplots(1, 3, figsize=(13, 7), constrained_layout=True, sharey=True)
    names = [c for c in info["followed"]]
    got = {}
    for c in names:
        v, al, si = [], [], []
        for i in info["followed"][c]:
            s = single(i)
            ok = s[:, 3] != AWAY
            la = np.radians(s[:, 6])
            # Positions are single precision (0.1 to 0.3 m): use 10 s baselines.
            q = 10
            p, co = s[::q, 5:7], np.cos(la[::q])
            k = ok[::q][1:] & ok[::q][:-1] & (np.diff(s[::q, 0]) < 15)
            sp = np.hypot(np.diff(p[:, 0]) * 111320 * (co[1:] + co[:-1]) / 2, np.diff(p[:, 1]) * 111132) / np.diff(s[::q, 0])
            v.append(sp[k & (sp < 1000)])
            u = np.hypot(s[:, 8], s[:, 9])
            k = ok[1:] & ok[:-1] & (s[1:, 0] - s[:-1, 0] < 1.5)
            al.append(np.abs(np.diff(u))[k])
            cr = np.unwrap(np.arctan2(s[:, 8], s[:, 9]))
            k2 = k & (u[1:] > .5) & (u[:-1] > .5)
            si.append((np.abs(np.diff(cr)) * u[1:])[k2])
        got[c] = [np.concatenate(z) if len(z) else np.zeros(1) for z in (v, al, si)]
    names = names[::-1]
    for a, j, t in zip(ax, range(3), ("speed from positions, m/s", "acceleration along the path, m/s²", "sideways acceleration, m/s²")):
        for y, c in enumerate(names):
            z = got[c][j]
            if j == 0:
                e = next(e for e in E if e["Class"] == c)
                z = z[z > .3]
                a.plot(e["Max"], y, "|", color=INK, ms=11, mew=1.5)
            if len(z) == 0:
                continue
            col = {"air": AQUA, "maritime": BLUE, "ground": ORANGE}[next(e["Kind"] for e in E if e["Class"] == c)]
            a.plot([np.percentile(z, 5), z.max()], [y, y], color=col, lw=1.2)
            a.plot(np.percentile(z, 50), y, "o", color=col, ms=5)
            a.plot(z.max(), y, "o", mfc="white", mec=col, ms=5)
            if j == 0:
                a.annotate(f"{z.max():.0f}", (max(z.max(), e["Max"]), y), (6, -3), textcoords="offset points", fontsize=7, color=SOFT)
            elif j == 2:
                a.annotate(f"{z.max():.1f}", (z.max(), y), (6, -3), textcoords="offset points", fontsize=7, color=SOFT)
        a.set(xlabel=t)
        a.set_xscale("symlog", linthresh={0: 10, 1: .1, 2: .1}[j])
        a.set_xlim(0)
        a.grid(axis="x", color=GRID, lw=.6)
    ax[0].set_yticks(range(len(names)), [c.replace("_", " ") for c in names])
    ax[0].set_title("Filled: median; open: largest; bar: class maximum in still air")
    save(f, "limits.png")
    fast = {c: got[c][0].max() for c in names}
    print({c: round(float(v), 1) for c, v in fast.items()})


def surface():
    """Everybody each minute against the water mask of 90 m, read here on its own."""
    m = M.reshape(-1, 14)
    m = m[(m[:, 3] != AWAY) & (m[:, 5] > 21.6) & (m[:, 5] < 37.4) & (m[:, 6] > 29.6) & (m[:, 6] < 41.4)]
    w = wet[((m[:, 6] - 29.5) * 1200).astype(int), ((m[:, 5] - 21.5) * 1200).astype(int)] == 1
    for code, (n, _) in DOMAIN.items():
        k = m[:, 2] == code
        if n != "air":
            moving = np.hypot(m[:, 8], m[:, 9]) > .3
            far = m[:, 4] < 0
            print(f"{n}: {k.sum()} minutes; on the wrong surface by the 90 m mask: {(w[k] != (n == 'sea')).mean():.5f}, away from sites {(w[k & far] != (n == 'sea')).mean():.5f}")


if __name__ == "__main__":
    os.makedirs(out, exist_ok=True)
    surface(); tracks(); layouts(); histories(); activity(); sky(); limits()
