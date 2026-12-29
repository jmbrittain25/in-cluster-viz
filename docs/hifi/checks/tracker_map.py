"""Judges a tracker as the map shows it: moment by moment, by what had been
issued by then. A check of internal/score that shares no code with it.

  python3 docs/hifi/checks/tracker_map.py /tmp/x 48 60     from hour 48 to 60

The folder is that of tracker.py. With "old" as fourth argument it counts as the
scores did before: points issued only later count, tracks that were dropped after
coasting stay, and a track that is lost by its own ellipse can be false.
"""
import collections
import datetime
import glob
import json
import re
import sys

import numpy as np
import pandas as pd

from tracker import DOMAINS, enu, full

STALE, GATE, FAIR, KNOWN, FRESH = 3600, 5000, 1800, 6 * 3600, 20
CHI = 5.991  # chi-square, 95 %, two degrees of freedom


def seconds(s):
    return s.dt.tz_localize(None).astype("datetime64[ms]").astype("int64") / 1000


def load(folder, a, b, old):
    """Truth and points around hours a to b. Points: by track, in order of issue."""
    files = sorted(glob.glob(f"{folder}/truth/states/*.parquet"))
    start = np.floor(seconds(pd.read_parquet(files[0], columns=["t"]).t).min() / 3600) * 3600
    a, b = start + a * 3600, start + b * 3600
    until = lambda f: datetime.datetime.strptime(f.split("/")[-1][:15], "%Y%m%dT%H%M%S").replace(tzinfo=datetime.timezone.utc).timestamp()
    states = pd.concat([pd.read_parquet(f) for f in files if a - 4000 <= until(f) <= b + 4000])
    states["minute"] = np.round(seconds(states.t) / 60).astype(int)
    links = pd.concat([pd.read_parquet(f) for f in sorted(glob.glob(f"{folder}/truth/links/*.parquet"))])
    links = links[(links.entity != "") & links.feed.isin(["mti", "classification", "self_reports"])]
    seen = pd.DataFrame({"entity": links.entity, "collected": seconds(links.collected), "available": seconds(links.available)})
    points = collections.defaultdict(list)
    stamp = re.compile(rb'"issued":(\d+)')
    for line in open(f"{folder}/points.jsonl", "rb"):
        issued = int(stamp.search(line).group(1)) / 1000
        if a - KNOWN < issued < b + (KNOWN if old else 0):
            p = json.loads(line)
            points[p["track"]].append((issued, p["t"] / 1000, p))
    return a, b, dict(list(states.groupby("minute"))), seen, points


def newest(points, at, old):
    """The point that stands for a track at a moment, or None."""
    known = [x for x in points if (old or x[0] <= at) and at - STALE < x[1] <= at]
    if not known:
        return None
    p = max(known, key=lambda x: (x[1], x[0]))
    last = p if old else max((x for x in points if x[0] <= at), key=lambda x: x[0])
    return None if last[2]["status"] == "dropped" else p[2]


def project(p, at):
    """Place and covariance at a moment, between the tracker's own projections."""
    from_, to = p, p
    for q in p.get("projected") or []:
        to = q
        if q["t"] / 1000 >= at:
            break
        from_ = q
    span = (to["t"] - from_["t"]) / 1000
    r = enu(np.array(p["lon"]), np.array(p["lat"]))
    v, dt = r @ np.array(p["vel"]), at - from_["t"] / 1000
    if span > 0:
        f = dt / span
        lon, lat = (from_[c] + (to[c] - from_[c]) * f for c in ("lon", "lat"))
    else:
        f, lat = 0, from_["lat"] + v[1] * dt / 111132
        lon = from_["lon"] + v[0] * dt / (111320 * np.cos(np.radians(lat)))
    c = full(np.array([from_["cov"], to["cov"], p["cov"]]))
    place = c[0, :3, :3] + (c[1, :3, :3] - c[0, :3, :3]) * f
    return lon, lat, (r @ place @ r.T)[:2, :2] + 1e-3 * np.eye(2), v[:2], (r @ c[2, 3:, 3:] @ r.T)[:2, :2] + 1e-6 * np.eye(2)


def judge(folder, a, b, old=False):
    home = {e["id"]: e["kind"] for e in json.load(open(f"{folder}/truth/entities.json"))}
    a, b, states, seen, points = load(folder, a, b, old)
    n, rows, before, checks = {d: collections.Counter() for d in DOMAINS}, [], {}, 0
    for at in np.arange(a + 1200, b, 600):
        g = states.get(int(at // 60))
        if g is None:
            continue
        checks += 1
        got = seen[seen.available <= at].groupby("entity").collected.max()
        g = g[g.object.map(got) >= at - KNOWN]
        ago = at - g.object.map(got).values
        names, kind, kind2 = g.object.values, g.type.values, g.object.map(home).values
        tracks, pairs = [], []
        for t, ps in points.items():
            p = newest(ps, at, old)
            if p is None:
                continue
            lon, lat, c, v, cv = project(p, at)
            off = np.stack([(g.lon.values - lon) * 111320 * np.cos(np.radians(lat)), (g.lat.values - lat) * 111132], -1)
            d = np.hypot(off[:, 0], off[:, 1])
            pairs += [(d[j], len(tracks), j) for j in np.nonzero((d < GATE) & ((kind == p["type"]) | (kind2 == p["type"])))[0]]
            tracks.append((t, p, c, v, cv, off))
        of_track, of_object = {}, {}
        for d, i, j in sorted(pairs):  # nearest pairs first, one to one
            if i in of_track or j in of_object:
                continue
            of_track[i], of_object[j] = j, i
            t, p, c, v, cv, off = tracks[i]
            dv = np.array([g.ve.values[j], g.vn.values[j]]) - v
            fresh = at - p["t"] / 1000 <= FRESH
            rows.append((kind[j], d, off[j] @ np.linalg.solve(c, off[j]) < CHI, dv @ np.linalg.solve(cv, dv) < CHI if fresh else None))
            n[kind[j]]["tracks"] += 1
            n[kind[j]]["matched"] += 1
            n[kind[j]]["switches"] += before.get(names[j], t) != t
            before[names[j]] = t
        for j in range(len(names)):
            if j in of_object or ago[j] <= FAIR:
                n[kind[j]]["objects"] += 1
                n[kind[j]]["missed"] += j not in of_object
        for i, (_, p, c, *_) in enumerate(tracks):
            if i not in of_track and (old or CHI * np.linalg.eigvalsh(c)[-1] <= GATE**2):
                n[p["type"]]["tracks"] += 1
                n[p["type"]]["false"] += 1
    m, out = pd.DataFrame(rows, columns=["d", "err", "inside", "vel"]), {}
    for d in DOMAINS + ["all"]:
        q, c = (m, sum(n.values(), collections.Counter())) if d == "all" else (m[m.d == d], n[d])
        out[d] = {"objects at a time": c["objects"] / checks, "tracks at a time": c["tracks"] / checks,
                  "objects without a track, %": 100 * c["missed"] / max(c["objects"], 1), "tracks without an object, %": 100 * c["false"] / max(c["tracks"], 1),
                  "position error median, m": q.err.median(), "inside the 95 % ellipse, %": 100 * q.inside.mean(),
                  "velocity inside, reports up to 20 s old, %": 100 * q.vel.dropna().astype(bool).mean(), "switches at each check, %": 100 * c["switches"] / max(c["matched"], 1)}
    return pd.DataFrame(out)


if __name__ == "__main__":
    print(judge(sys.argv[1], float(sys.argv[2]), float(sys.argv[3]), "old" in sys.argv[4:]).round(1).to_string())
