#!/usr/bin/env python3
"""Checks of the signals feed, from the files of a run and its truth.

  . ./.env.dev
  go run ./cmd/sim hifi -run runs/sigint-check -duration 24h -speed 0 -fresh
  SIGINT_DUMP=/tmp/emitters.json SIGINT_HOURS=24 go test ./internal/hifi/sigint -run TestDump
  python3 docs/hifi/checks/sigint.py runs/sigint-check /tmp/emitters.json

It shares no code with the simulator. Plots go to docs/hifi/plots/sigint.
"""
import collections, concurrent.futures, json, math, os, pathlib, sys

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
import pandas as pd
import pyarrow.fs as pafs
import pyarrow.parquet as pq
from matplotlib.patches import Ellipse
from scipy import stats

RUN, DUMP = sys.argv[1], sys.argv[2]
OUT = pathlib.Path(__file__).resolve().parent.parent / "plots" / "sigint"
BLUE, ORANGE, AQUA, INK, SOFT, GRID = "#257de0", "#f47230", "#00b894", "#191919", "#666666", "#e4e4e4"
plt.rcParams.update({"figure.dpi": 150, "savefig.dpi": 150, "font.size": 9, "axes.edgecolor": "#bbbbbb", "axes.labelcolor": INK,
    "xtick.color": SOFT, "ytick.color": SOFT, "axes.grid": True, "grid.color": GRID, "grid.linewidth": 0.6, "axes.axisbelow": True,
    "axes.spines.top": False, "axes.spines.right": False, "legend.frameon": False, "axes.titlesize": 10, "axes.titlelocation": "left"})
A, E2, C = 6378137.0, 0.00669437999014, 299792458.0


# --- reading -----------------------------------------------------------------
fs = pafs.S3FileSystem(endpoint_override=os.environ["S3_ENDPOINT"], scheme="http", region="us-east-1",
    access_key=os.environ["AWS_ACCESS_KEY_ID"], secret_key=os.environ["AWS_SECRET_ACCESS_KEY"])
root = f"{os.environ['S3_BUCKET']}/{RUN}"


def files(path):
    return sorted(f.path for f in fs.get_file_info(pafs.FileSelector(f"{root}/{path}", recursive=True)) if f.is_file)


def read(p):
    with fs.open_input_file(p) as f:
        return json.loads(f.read())


def tables(path):
    return pd.concat([pq.read_table(p, filesystem=fs).to_pandas() for p in files(path)], ignore_index=True)


with concurrent.futures.ThreadPoolExecutor(32) as pool:
    signals = list(pool.map(read, files("in/signals")))
links = tables("truth/links").query("feed == 'signals'").set_index("id")
states = tables("truth/states")
people = {e["id"]: e for e in read(f"{root}/truth/entities.json")}
emitters = json.load(open(DUMP))
t0 = states.t.min()
paths = {k: g.sort_values("t") for k, g in states.groupby("object", observed=True)}


def truth(entity, when):
    """The true state between two that are a minute apart."""
    g = paths[entity]
    x = (pd.Timestamp(when) - t0).total_seconds() if isinstance(t0, pd.Timestamp) else pd.Timestamp(when).timestamp() - t0 / 1e3
    base = (g.t - t0).dt.total_seconds().to_numpy() if isinstance(t0, pd.Timestamp) else (g.t.to_numpy() - t0) / 1e3
    i = min(int(np.searchsorted(base, x, side="right")) - 1, len(g) - 1)
    return x / 3600, tuple(float(np.interp(x, base, g[c].to_numpy())) for c in ("lon", "lat", "alt")), g.type.iloc[i], g.phase.iloc[i]


# --- geometry, written again here ---------------------------------------------
def ecef(lon, lat, alt=0.0):
    lo, la = np.radians(lon), np.radians(lat)
    n = A / np.sqrt(1 - E2 * np.sin(la) ** 2)
    return np.array([(n + alt) * np.cos(la) * np.cos(lo), (n + alt) * np.cos(la) * np.sin(lo), (n * (1 - E2) + alt) * np.sin(la)])


def axes(lon, lat):
    lo, la = np.radians(lon), np.radians(lat)
    return np.array([[-np.sin(lo), np.cos(lo), 0], [-np.sin(la) * np.cos(lo), -np.sin(la) * np.sin(lo), np.cos(la)],
                     [np.cos(la) * np.cos(lo), np.cos(la) * np.sin(lo), np.sin(la)]])


def full(c):
    return np.array([[c[0], c[1], c[2]], [c[1], c[3], c[4]], [c[2], c[4], c[5]]])


def below(p):
    """Longitude and geodetic latitude under a satellite."""
    r = math.hypot(p[0], p[1])
    la = math.atan2(p[2], r * (1 - E2))
    for _ in range(5):
        n = A / math.sqrt(1 - E2 * math.sin(la) ** 2)
        la = math.atan2(p[2] + E2 * n * math.sin(la), r)
    return math.degrees(math.atan2(p[1], p[0])), math.degrees(la)


def azimuth(a, b):
    p1, p2, dl = math.radians(a[1]), math.radians(b[1]), math.radians(b[0] - a[0])
    return math.degrees(math.atan2(math.sin(dl) * math.cos(p2), math.cos(p1) * math.sin(p2) - math.sin(p1) * math.cos(p2) * math.cos(dl))) % 360


# --- one row for each file ------------------------------------------------------
rows = []
for f in signals:
    l = links.loc[f["id"]]
    note = l.note
    r = dict(id=f["id"], level=f["level"], sensor=f["sensor"], note=note, entity=l.entity or None, f=f,
             delay=(pd.Timestamp(f["available"]) - pd.Timestamp(f["collected"])).total_seconds() / 60, **{k: f["parameters"][k] for k in ("frequency_mhz", "pri_us", "snr_db", "pulses", "scan_period_s")})
    r["top"] = f["emitter_types"][0]["name"] if f["emitter_types"] else ""
    r["prob"] = f["emitter_types"][0]["probability"] if f["emitter_types"] else 0
    if r["entity"]:
        r["kind"] = note.split()[0]
        r["hours"], (lon, lat, alt), domain, r["phase"] = truth(r["entity"], f["collected"])
        r.update(lon=lon, lat=lat, alt=alt, flying=domain == "air", cls=people[r["entity"]]["class"], persona=people[r["entity"]]["persona"])
        e = ecef(lon, lat, alt)
        s = np.array(f["platform"]["pos_ecef"])
        u = axes(lon, lat) @ (s - e)
        r["elevation"] = math.degrees(math.asin(u[2] / np.linalg.norm(u)))
        if f["level"] == "geolocation":
            p = f["position"]
            m = axes(p["lon"], p["lat"])
            d, c = m @ (e - ecef(p["lon"], p["lat"], p["alt"])), m @ full(p["cov_ecef"]) @ m.T
            r["nees2"], r["nees3"] = d[:2] @ np.linalg.solve(c[:2, :2], d[:2]), d @ np.linalg.solve(c, d)
            r["error"], r["major"] = np.hypot(*d[:2]), math.sqrt(np.linalg.eigvalsh(c[:2, :2])[1])
            # Distance of the emitter from the satellite's track over the ground.
            v = np.array(f["platform"]["vel_ecef"])
            w = np.cross(s, v)
            r["offtrack"] = A * math.asin(abs(e @ w) / np.linalg.norm(e) / np.linalg.norm(w)) / 1e3
        if f["level"] == "bearing":
            r["bearing_error"] = (f["bearing"]["azimuth_deg"] - azimuth(below(s), (lon, lat)) + 180) % 360 - 180
            r["bearing_sigma"] = f["bearing"]["sigma_deg"]
    rows.append(r)
d = pd.DataFrame(rows)
real = d[d.entity.notna()].copy()
real["flying"] = real.flying.astype(bool)
hours = (states.t.max() - t0).total_seconds() / 3600 if isinstance(t0, pd.Timestamp) else (states.t.max() - t0) / 3.6e6
fixes, bears = real[real.level == "geolocation"], real[real.level == "bearing"]


def save(fig, name):
    OUT.mkdir(parents=True, exist_ok=True)
    fig.savefig(OUT / name, bbox_inches="tight", facecolor="white")
    plt.close(fig)


def pct(x):
    return f"{100 * x:.1f}%"


# --- numbers ----------------------------------------------------------------------
print(f"{len(d)} files delivered in {hours:.0f} h")
made = links[~links.index.duplicated()]
print(f"collected: {len(made)}, {len(made) / hours / 3600:.2f} a second")
print("levels:", {k: pct(v) for k, v in d.level.value_counts(normalize=True).items()})
print("spurious:", pct(d.entity.isna().mean()), " wrong PRI:", pct(real.note.str.contains("pri_").mean()))
print("lowest elevation:", round(real.elevation.min(), 2))
for name, g in (("surface", fixes[~fixes.flying]), ("flying", fixes[fixes.flying]), ("kind guessed right", fixes[fixes.top == fixes.kind])):
    print(f"{name}: {len(g)} positions, {pct((g.nees2 < stats.chi2.ppf(.95, 2)).mean())} within 95% ellipse, {pct((g.nees2 < stats.chi2.ppf(.5, 2)).mean())} within 50%,"
          f" NEES {g.nees2.mean():.2f} (2), 3D median {g.nees3.median():.2f} (2.37), {pct((g.nees3 < stats.chi2.ppf(.95, 3)).mean())} within 95% ellipsoid; median error {g.error.median():.0f} m, median major axis {g.major.median():.0f} m")
z = bears.bearing_error / bears.bearing_sigma
print(f"bearings: {len(z)}, median sigma {bears.bearing_sigma.median():.2f} deg, rms of error/sigma {math.sqrt((z ** 2).mean()):.3f}, mean {z.mean():.3f}")
print("delay, minutes:", {k: [round(float(x)) for x in np.percentile(g.delay, [0, 5, 50, 95, 100])] for k, g in d.groupby("level")})
clean = real[~real.note.str.contains("pri_")]
print("first guess right:", pct((clean.top == clean.kind).mean()), " with wrong PRI:", pct((real.top == real.kind)[real.note.str.contains("pri_")].mean()))
quiet = [r for r in emitters if r["Emitter"]["Silent"]]
print("files from silent emitters:", int(real.set_index(["entity", "kind"]).index.isin([(r["Entity"], r["Emitter"]["Kind"]) for r in quiet]).sum()), "of", len(quiet), "silent emitters")
on = {(r["Entity"], r["Emitter"]["Kind"]): r["On"] for r in emitters if not r["Emitter"]["ID"].endswith("-2")}
wrong = sum(not any(a - 0.001 <= h <= b + 0.001 for a, b in on.get((e, k), [])) for e, k, h in zip(real.entity, real.kind, real.hours) if (e, k) in on)
print("files collected while the emitter was off:", wrong)
heard, exist = real.groupby("kind").entity.nunique(), collections.Counter(r["Emitter"]["Kind"] for r in emitters)
print("emitters heard at least once:", {k: f"{heard.get(k, 0)}/{n}" for k, n in sorted(exist.items())})

# --- 1. one pass of each kind ---------------------------------------------------------
fig, ax = plt.subplots(1, 2, figsize=(11.5, 5.6))


def busiest(g):
    g = g.assign(slot=(g.hours * 6).astype(int))
    key = g.groupby(["sensor", "slot"], observed=True).size().idxmax()
    return g[(g.sensor == key[0]) & (g.slot == key[1])]


def track(g):
    return np.array([below(f["platform"]["pos_ecef"]) for f in g.sort_values("hours").f if f["sensor"] == g.sensor.iloc[0]])


one = busiest(bears)
for f in one.f[:45]:
    line = np.array(f["bearing"]["line"])
    ax[0].plot(line[:, 0], line[:, 1], color=BLUE, lw=0.6, alpha=0.6)
nadir = track(one)
ax[0].plot(nadir[:, 0], nadir[:, 1], color=INK, lw=1.5)
ax[0].plot(one.lon[:45], one.lat[:45], "o", ms=4.5, color=ORANGE, mec="white", mew=0.7)
ax[0].set_title(f"{one.sensor.iloc[0]}: lines of bearing (blue), true emitters (orange),\nground track (black), ten minutes")
cl = busiest(fixes)
ax[1].plot(cl.lon, cl.lat, "o", ms=4.5, color=ORANGE, mec="white", mew=0.7)


def ellipses(a, g, k):
    for f in g.f:
        p = f["position"]
        m = axes(p["lon"], p["lat"])
        w, v = np.linalg.eigh((m @ full(p["cov_ecef"]) @ m.T)[:2, :2])
        # Drawn on degrees: scale east by the cosine of the latitude.
        th = np.linspace(0, 2 * np.pi, 60)
        q = (v @ (np.sqrt(w)[:, None] * np.array([np.cos(th), np.sin(th)]))) * math.sqrt(k)
        a.plot(p["lon"] + q[0] / 111320 / math.cos(math.radians(p["lat"])), p["lat"] + q[1] / 111000, color=BLUE, lw=0.9)


ellipses(ax[1], cl, stats.chi2.ppf(.95, 2))
nadir = track(cl)
ax[1].plot(nadir[:, 0], nadir[:, 1], color=INK, lw=1.5)
ax[1].set_title(f"{cl.sensor.iloc[0]} and its cluster: 95% ellipses (blue), true emitters (orange).\nBig ones fly at unknown height; those of ships are smaller than the dots")
ship = cl[~cl.flying & (cl.cls != "airliner")]
box = ax[1].inset_axes([0.02, 0.02, 0.34, 0.34])
s = ship.iloc[(ship.major - ship.major.median()).abs().argmin()]
ellipses(box, cl[cl.id == s.id], stats.chi2.ppf(.95, 2))
box.plot(s.lon, s.lat, "o", ms=5, color=ORANGE, mec="white", mew=0.7)
box.set_aspect(1 / math.cos(math.radians(s.lat)))
box.set(xticks=[], yticks=[])
box.margins(0.25)
for side in box.spines.values():
    side.set_visible(True)
box.set_title(f"one ship: major axis {s.major:.0f} m (1 sigma)", fontsize=7.5, backgroundcolor="white")
for a in ax:
    a.set(xlim=(18, 41), ylim=(27, 44), xlabel="longitude, degrees", ylabel="latitude, degrees")
    a.set_aspect(1 / math.cos(math.radians(35.5)))
    a.add_patch(plt.Rectangle((22, 30), 15, 11, fill=False, ec=SOFT, lw=0.8, ls=":"))
save(fig, "pass_map.png")

# --- 2. are the stated errors honest ----------------------------------------------------
fig, ax = plt.subplots(1, 2, figsize=(10, 3.9))
x = np.linspace(0, 12, 200)
ax[0].plot(x, stats.chi2.cdf(x, 2), color=INK, lw=3, alpha=0.25, label="theory: chi-squared, 2 degrees of freedom")
for g, c, n in ((fixes[~fixes.flying], BLUE, "emitters on the surface"), (fixes[fixes.flying], ORANGE, "emitters in flight")):
    v = np.sort(g.nees2)
    ax[0].plot(v, np.arange(1, len(v) + 1) / len(v), color=c, lw=1.6, label=f"{n} ({len(v)})")
ax[0].axvline(stats.chi2.ppf(.95, 2), color=SOFT, lw=0.8, ls=":")
ax[0].text(6.1, 0.05, "95% ellipse", color=SOFT)
ax[0].set(xlim=(0, 12), ylim=(0, 1), xlabel="squared error / stated covariance (NEES)", ylabel="share of positions below", title="Positions")
ax[0].legend(loc="center right")
b = np.linspace(-4, 4, 41)
ax[1].hist(z, b, density=True, color=BLUE, alpha=0.75, rwidth=0.9, label=f"bearings ({len(z)})")
ax[1].plot(x := np.linspace(-4, 4, 200), stats.norm.pdf(x), color=INK, lw=1.6, label="normal, sigma 1")
ax[1].set(xlabel="bearing error / stated sigma", ylabel="density", title="Lines of bearing")
ax[1].legend()
save(fig, "honest_errors.png")


# --- 3. error by distance from the track, with a separate calculation ----------------------
def expected(cross, along, count, spread, ns, incl, h=600e3):
    """Major axis of a fix by TDOA and FDOA on a flat Earth, with unknown height and velocity."""
    k = np.radians(1) * (A + h)
    # Planes come together towards the poles: at 35.5 N they are sin(i) cos(u) of
    # the angle between their nodes apart, with sin(u) = sin(35.5) / sin(i).
    i = np.radians(incl)
    plane = np.sin(i) * np.sqrt(1 - (np.sin(np.radians(35.5)) / np.sin(i)) ** 2)
    offs = [(0, 0), (spread[0], 0), (spread[0] / 2, spread[1]), (spread[0] / 2, -spread[1])][:count]
    drop = h + (np.hypot(cross, along) ** 2) / 2 / A  # the Earth falls away
    sat = np.array([[a * k, c * k * plane, drop] for a, c in offs])
    e, v = np.array([along + 0.5 * spread[0] * k, cross, 0.0]), np.array([7500.0, 0, 0])

    def z(p):
        r = p[:3] - sat
        n = np.linalg.norm(r, axis=1)
        rate = (r * (p[3:] - v)).sum(1) / n
        return np.concatenate([n[1:] - n[0], rate[1:] - rate[0]])
    p0 = np.concatenate([e, np.zeros(3)])
    J = np.array([(z(p0 + dx) - z(p0 - dx)) / 2 / dx.max() for dx in np.diag([10, 10, 10, 1, 1, 1.0])]).T
    m = count - 1
    corr = np.eye(m) + 1
    R = np.zeros((2 * m, 2 * m))
    R[:m, :m], R[m:, m:] = corr * (ns * 1e-9 * C) ** 2, corr * 0.011 ** 2
    P = np.linalg.inv(J.T @ np.linalg.solve(R, J) + np.diag([0, 0, 1 / 30 ** 2, 1 / 36, 1 / 36, 1 / .09]))
    return math.sqrt(np.linalg.eigvalsh(P[:2, :2])[1])


fig, ax = plt.subplots(1, 2, figsize=(10, 3.9), sharex=True)
# Only S band: there nothing but a ship's radar fits, so what is assumed about
# height and speed is the same for all, as in the calculation.
sea = fixes[(fixes.kind == "marine_navigation_radar_s") & (fixes.top == fixes.kind) & (fixes.prob > 0.97)]
edges = np.arange(0, 1101, 100)
for a, prefix, count, spread, ns, incl, title in ((ax[0], "SIGLOC", 3, (1.4, 1.6), 70, 50, "Triangles of three"), (ax[1], "SIGQUAD", 4, (1.6, 1.2), 50, 60, "Diamonds of four")):
    g = sea[sea.sensor.str.startswith(prefix)]
    a.plot(g.offtrack, g.error, ".", ms=2.5, color="#bcd6f5", zorder=1, label="error of one position")
    by = g.groupby(pd.cut(g.offtrack, edges), observed=True)
    mid = [i.mid for i in by.groups]
    keep = by.size().to_numpy() >= 10
    a.plot(np.array(mid)[keep], by.error.median().to_numpy()[keep], "o-", color=BLUE, lw=1.6, ms=5, label="median error")
    a.plot(np.array(mid)[keep], by.major.median().to_numpy()[keep], "s-", color=ORANGE, lw=1.6, ms=5, label="median stated major axis")
    xs = np.arange(25, 1100, 50)
    a.plot(xs, [np.median([expected(x * 1e3, y * 1e3, count, spread, ns, incl) for y in np.arange(-700, 701, 100) if math.hypot(x, y) < 1150] or [np.nan]) for x in xs], color=INK, lw=1.4, ls="--", label="major axis, separate calculation")
    a.set(yscale="log", ylim=(10, 5000), xlim=(0, 1100), xlabel="distance of the emitter from the ground track, km", title=f"{title}: {len(g)} S-band radars of ships")
ax[0].set_ylabel("metres")
ax[0].legend(loc="lower right", fontsize=8)
save(fig, "error_by_distance.png")

# --- 4. delays -------------------------------------------------------------------------------
fig, ax = plt.subplots(3, 1, figsize=(8, 5.6), sharex=True)
for a, lv, c in zip(ax, ("detection", "bearing", "geolocation"), (BLUE, ORANGE, AQUA)):
    v = d[d.level == lv].delay
    a.hist(np.minimum(v, 479) / 60, np.arange(0, 8.01, 1 / 6), color=c, rwidth=0.92)
    a.axvline(v.median() / 60, color=INK, lw=1.2)
    a.set_title(f"{lv}: median {v.median():.0f} min, 5% within {np.percentile(v, 5):.0f} min, 95% within {np.percentile(v, 95) / 60:.1f} h, longest {v.max() / 60:.1f} h", fontsize=9)
    a.set_ylabel("files")
ax[2].set_xlabel("hours from collection to delivery (the last bar holds all longer ones; black: median)")
fig.tight_layout()
save(fig, "delays.png")

# --- 5. parameters --------------------------------------------------------------------------------
fig, ax = plt.subplots(1, 3, figsize=(13, 4.3))
ok = clean[clean.pri_us > 0]
groups = {"on ships and boats": (BLUE, ["marine_navigation_radar_x", "marine_navigation_radar_s", "small_boat_radar", "naval_surveillance_radar", "tracking_radar"]),
          "on aircraft": (ORANGE, ["airborne_weather_radar", "airborne_pulse_doppler_radar", "transponder_1090"]), "on vehicles": (AQUA, ["mobile_air_surveillance_radar"])}
for n, (c, ks) in groups.items():
    g = ok[ok.kind.isin(ks)]
    ax[0].plot(g.frequency_mhz / 1e3, g.pri_us, ".", ms=2.5, color=c, alpha=0.5)
    ax[0].plot([], [], "o", ms=6, color=c, label=n)
ax[0].set(yscale="log", xlabel="frequency, GHz", ylabel="pulse repetition interval, us", title="All radars and transponders")
ax[0].legend(loc="lower left", fontsize=8)
x = ok[(ok.frequency_mhz > 9300) & (ok.frequency_mhz < 9500) & (ok.pri_us > 200) & (ok.pri_us < 3000)]
for n, (c, ks) in groups.items():
    g = x[x.kind.isin(ks)]
    ax[1].plot(g.frequency_mhz, g.pri_us, ".", ms=2.5, color=c, alpha=0.6)
ax[1].set(yscale="log", xlabel="frequency, MHz", title="Zoom: 9.3 to 9.5 GHz")
fine = x[(x.level != "detection") & ~x.note.str.contains("pri_") & (x.kind == "marine_navigation_radar_x") & x.pri_us.between(1300, 1366) & x.frequency_mhz.between(9390, 9430)]
fine = fine[[f["parameters"]["pri_type"] == "constant" for f in fine.f]]
marks = "osD^vP*X"
top = fine.entity.value_counts().index[:18]
for i, e in enumerate(top):
    g = fine[fine.entity == e]
    ax[2].plot(g.frequency_mhz, g.pri_us, marks[i % 8], ms=5, color=(BLUE, ORANGE, AQUA)[i % 3], mec="white", mew=0.5)
ax[2].set(xlabel="frequency, MHz", title=f"Zoom: {len(top)} ships, medium range scale.\nA symbol in one colour is one ship")
fig.tight_layout()
save(fig, "parameters.png")

# --- 6. who is heard --------------------------------------------------------------------------------
fig, ax = plt.subplots(1, 2, figsize=(12, 6), gridspec_kw={"width_ratios": [1, 1.1]})
order = real.groupby("kind").size().reindex(sorted(exist), fill_value=0).sort_values().index
left = np.zeros(len(order))
for lv, c in zip(("detection", "bearing", "geolocation"), (BLUE, ORANGE, AQUA)):
    v = real[real.level == lv].groupby("kind").size().reindex(order, fill_value=0).to_numpy()
    ax[0].barh(order, v, left=left, color=c, height=0.7, ec="white", lw=1, label=lv)
    left += v
for i, k in enumerate(order):
    ax[0].text(left[i] + left.max() * 0.01, i, f"{heard.get(k, 0)} of {exist[k]} heard", va="center", fontsize=7, color=SOFT)
ax[0].set(xlabel="files", title="By kind of emitter, and how many of them were heard", xlim=(0, left.max() * 1.25))
ax[0].grid(axis="y", visible=False)
ax[0].legend(loc="lower right")
who = [p for p in ("civil", "government", "military", "covert") if p in set(e["persona"] for e in people.values())]
classes = [c for c in dict.fromkeys(e["class"] for e in people.values())]
num = collections.Counter((e["class"], e["persona"]) for e in people.values())
cnt = real.groupby(["cls", "persona"]).size()
m = np.array([[cnt.get((c, p), 0) / num[c, p] / hours * 24 if num[c, p] else np.nan for p in who] for c in classes])
im = ax[1].imshow(np.where(m > 0, m, np.nan), aspect="auto", cmap="Blues", norm=matplotlib.colors.LogNorm(0.1, max(1, np.nanmax(m))))
for i in range(len(classes)):
    for j in range(len(who)):
        if not np.isnan(m[i, j]):
            ax[1].text(j, i, f"{m[i, j]:.1f}" if m[i, j] else "0", ha="center", va="center", fontsize=7.5, color="white" if m[i, j] > 8 else INK)
ax[1].set_xticks(range(len(who)), who)
ax[1].set_yticks(range(len(classes)), classes)
ax[1].grid(False)
ax[1].set_title("Files a day for one entity, by class and owner (blank: no such entity)")
fig.tight_layout()
save(fig, "who_is_heard.png")

# --- 7. radar trucks ----------------------------------------------------------------------------------
radar = [r for r in emitters if r["Emitter"]["Kind"] == "mobile_air_surveillance_radar"]
hit = real[real.kind == "mobile_air_surveillance_radar"]
radar.sort(key=lambda r: -len(hit[hit.entity == r["Entity"]]))
show = radar[:10]
fig, ax = plt.subplots(figsize=(11, 4.6))
for i, r in enumerate(show):
    ax.broken_barh([(a, b - a) for a, b in r["Moving"] or []], (i - 0.36, 0.72), color="#d9d9d9", lw=0)
    ax.broken_barh([(a, b - a) for a, b in r["On"] or []], (i - 0.18, 0.36), color="#a9cbf3", lw=0)
    for lv, mk, c in (("detection", "o", BLUE), ("bearing", "^", ORANGE), ("geolocation", "D", AQUA)):
        g = hit[(hit.entity == r["Entity"]) & (hit.level == lv)]
        ax.plot(g.hours, np.full(len(g), i), mk, ms=6, color=c, mec="white", mew=0.8, zorder=3, label=lv if i == 0 else None)
ax.barh(0, 0, color="#d9d9d9", label="driving")
ax.barh(0, 0, color="#a9cbf3", label="radar on")
ax.set_yticks(range(len(show)), [f"{r['Entity']}  {r['Emitter']['Frequency']:.0f} MHz" for r in show])
ax.set(xlim=(0, hours), xlabel="hours since the start", title="Trucks with air-surveillance radars: when they radiate (truth) and when a satellite heard them")
ax.grid(axis="y", visible=False)
ax.legend(ncol=5, loc="upper center", bbox_to_anchor=(0.5, -0.13))
save(fig, "radar_trucks.png")

# --- 8. guesses of the kind -------------------------------------------------------------------------------
fig, ax = plt.subplots(1, 2, figsize=(12.5, 5.6), gridspec_kw={"width_ratios": [1.5, 1]})
names = [k for k in sorted(exist) if (clean.kind == k).sum() >= 5]
cols = sorted(set(names) | set(clean.top[clean.kind.isin(names)]) - {""})
m = np.array([[((clean.kind == a) & (clean.top == b)).sum() / (clean.kind == a).sum() for b in cols] for a in names])
ax[0].imshow(m, cmap="Blues", vmin=0, vmax=1, aspect="auto")
for i in range(len(names)):
    for j in range(len(cols)):
        if m[i, j] >= 0.005:
            ax[0].text(j, i, f"{100 * m[i, j]:.0f}", ha="center", va="center", fontsize=7.5, color="white" if m[i, j] > 0.6 else INK)
ax[0].set_xticks(range(len(cols)), cols, rotation=40, ha="right", fontsize=7.5)
ax[0].set_yticks(range(len(names)), names, fontsize=7.5)
ax[0].grid(False)
ax[0].set(xlabel="likeliest kind in the file", ylabel="true kind", title="Percent of the files of each kind")
pairs = [(g["probability"], g["name"] == k) for f, k in zip(clean.f, clean.kind) for g in f["emitter_types"]]
p, y = np.array([a for a, _ in pairs]), np.array([b for _, b in pairs])
bins = np.digitize(p, np.linspace(0, 1, 11)[1:-1])
ax[1].plot([0, 1], [0, 1], color=INK, lw=3, alpha=0.2)
k = [i for i in range(10) if (bins == i).sum() > 30]
ax[1].plot([p[bins == i].mean() for i in k], [y[bins == i].mean() for i in k], "o-", color=BLUE, ms=7, lw=1.6)
for i in k:
    ax[1].annotate(f"{(bins == i).sum()}", (p[bins == i].mean(), y[bins == i].mean()), textcoords="offset points", xytext=(8, -10), fontsize=7, color=SOFT)
ax[1].set(xlabel="stated probability", ylabel="share that was right", title="Stated probabilities against what was right\n(grey: perfect; numbers: guesses)", xlim=(0, 1.05), ylim=(0, 1.05))
fig.tight_layout()
save(fig, "guesses.png")
