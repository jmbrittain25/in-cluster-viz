"""Compares the tracks of a run with its truth, from the files alone.

  EVAL_DIR=/tmp/x EVAL_RUN=runs/demo go test ./internal/feedtracker -run Dump -count 1
  python3 docs/hifi/checks/tracker.py /tmp/x [folder for plots]

The first line copies the run from S3. This script shares no code with the
tracker. It takes the entity that gave most of a track's measurements as what
the track follows.
"""
import collections
import glob
import json
import sys

import numpy as np
import pandas as pd

NEAR = 2  # seconds from a true state within which errors are judged
DOMAINS = ["ground", "maritime", "air"]


def enu(lon, lat):
    lo, la = np.radians(lon), np.radians(lat)
    so, co, sl, cl = np.sin(lo), np.cos(lo), np.sin(la), np.cos(la)
    z = np.zeros_like(so)
    return np.stack([np.stack([-so, co, z], -1), np.stack([-sl * co, -sl * so, cl], -1), np.stack([cl * co, cl * so, sl], -1)], -2)


def ecef(lon, lat, alt):
    a, e2 = 6378137.0, 0.00669437999014
    lo, la = np.radians(lon), np.radians(lat)
    n = a / np.sqrt(1 - e2 * np.sin(la) ** 2)
    return np.stack([(n + alt) * np.cos(la) * np.cos(lo), (n + alt) * np.cos(la) * np.sin(lo), (n * (1 - e2) + alt) * np.sin(la)], -1)


def full(c):
    m = np.zeros((len(c), 6, 6))
    i, j = np.triu_indices(6)
    m[:, i, j] = c
    m[:, j, i] = c
    return m


class Run:
    def __init__(self, folder):
        self.folder = folder
        read = lambda d: pd.concat([pd.read_parquet(f) for f in sorted(glob.glob(f"{folder}/truth/{d}/*.parquet"))], ignore_index=True)
        self.links, self.states = read("links"), read("states")
        for c in ("collected", "available"):
            self.links[c] = self.links[c].dt.tz_localize(None).astype("datetime64[ms]").astype("int64") / 1000
        self.states["t"] = self.states["t"].dt.tz_localize(None).astype("datetime64[ms]").astype("int64") / 1000
        self.entities = {e["id"]: e for e in json.load(open(f"{folder}/truth/entities.json"))}
        self.entities_kind = {e["class"]: e["kind"] for e in self.entities.values()}
        rows, self.sources = [], []
        proj = []
        for line in open(f"{folder}/points.jsonl"):
            p = json.loads(line)
            cl = p.get("classes") or []
            rows.append((p["track"], p["issued"] / 1000, p["t"] / 1000, p["type"], p["lon"], p["lat"], p["alt"], *p["vel"], p["status"], p.get("name", ""),
                         (p.get("addresses") or [""])[0], p.get("hits", 0), cl[0]["name"] if cl else "", cl[0]["probability"] if cl else 0, p["cov"]))
            self.sources.append(p.get("sources") or [])
            proj.append([(q["t"] / 1000, q["lon"], q["lat"], q["alt"], q["cov"]) for q in p.get("projected") or []])
        self.points = pd.DataFrame(rows, columns="track issued t kind lon lat alt vx vy vz status name address hits cls p cov".split())
        self.projected = proj
        self.attribute()
        self.truth_at()

    def attribute(self):
        """Which entity does each track follow?"""
        of = collections.defaultdict(list)
        for i, e, f in zip(self.links.id, self.links.entity, self.links.feed):
            of[i].append(e)
        self.of, votes, uses = of, collections.defaultdict(collections.Counter), []
        order = np.argsort(self.points.issued.values, kind="stable")
        for k in order:
            tr = self.points.track.values[k]
            for s in self.sources[k]:
                for e in of.get(s, [""]):
                    votes[tr][e] += 1
                    uses.append((tr, s, e))
        self.votes = votes
        self.main = {t: v.most_common(1)[0][0] for t, v in votes.items()}
        self.purity = {t: v.most_common(1)[0][1] / sum(v.values()) for t, v in votes.items()}
        self.uses = pd.DataFrame(uses, columns=["track", "id", "entity"])
        self.points["entity"] = [self.main.get(t, "") for t in self.points.track]

    def lookup(self, entity, t):
        """True state by straight interpolation between the minutes."""
        if not hasattr(self, "grid"):
            s = self.states.sort_values(["object", "t"], kind="stable")
            self.times = np.sort(s.t.unique())
            self.names = {n: i for i, n in enumerate(s.object.unique())}
            n = len(self.names)
            at = s.object.map(self.names).values, np.searchsorted(self.times, s.t.values)
            self.grid = {}
            for c in ("lon", "lat", "alt", "ve", "vn", "vu", "type", "phase"):
                v = np.asarray(s[c])
                # An entity may have no state for some minutes.
                self.grid[c] = np.full((n, len(self.times)), "", object) if v.dtype.kind in "OU" else np.full((n, len(self.times)), np.nan)
                self.grid[c][at] = v
        ok = np.array([e in self.names for e in entity])
        row = np.array([self.names.get(e, 0) for e in entity])
        i = np.clip(np.searchsorted(self.times, t) - 1, 0, len(self.times) - 2)
        dt = self.times[i + 1] - self.times[i]
        w = (t - self.times[i]) / dt
        ok &= (w >= -0.01) & (w <= 1.01)
        g = lambda c, k: self.grid[c][row, i + k].astype(float)
        out = {}
        for c, v, scale in (("lon", "ve", None), ("lat", "vn", None), ("alt", "vu", None)):
            out[c] = g(c, 0) * (1 - w) + g(c, 1) * w
        # Positions between minutes: a cubic through both places and speeds.
        cos = np.cos(np.radians(out["lat"]))
        for c, v, m in (("lon", "ve", 111320 * cos), ("lat", "vn", 111132.0), ("alt", "vu", 1.0)):
            a, b, p, q = g(c, 0), g(c, 1), g(v, 0) * dt / m, g(v, 1) * dt / m
            h = (2 * w**3 - 3 * w**2 + 1) * a + (w**3 - 2 * w**2 + w) * p + (3 * w**2 - 2 * w**3) * b + (w**3 - w**2) * q
            out[c] = h
        for v in ("ve", "vn", "vu"):
            out[v] = g(v, 0) * (1 - w) + g(v, 1) * w
        out["type"] = self.grid["type"][row, i]
        ok &= np.isfinite(out["lon"]) & np.isfinite(out["ve"])
        return ok, out

    def errors(self, entity, t, lon, lat, alt, cov, vel=None):
        ok, s = self.lookup(entity, t)
        d = ecef(lon, lat, alt) - ecef(s["lon"], s["lat"], s["alt"])
        r = enu(lon, lat)
        e = np.einsum("nij,nj->ni", r, d)
        c = full(np.array(list(cov)))
        cl = r @ c[:, :3, :3] @ np.swapaxes(r, 1, 2)
        n2 = np.einsum("ni,nij,nj->n", e[:, :2], np.linalg.inv(cl[:, :2, :2]), e[:, :2])
        return ok, s, e, n2, np.sqrt((cl[:, 0, 0] + cl[:, 1, 1]))

    def truth_at(self):
        p = self.points
        ok, s, e, n2, sig = self.errors(p.entity.values, p.t.values, p.lon.values, p.lat.values, p.alt.values, p["cov"])
        p["ok"], p["domain"], p["err"], p["nees"], p["sigma"], p["erru"] = ok, np.where(ok, s["type"], ""), np.hypot(e[:, 0], e[:, 1]), n2, sig, e[:, 2]
        vl = np.einsum("nij,nj->ni", enu(p.lon.values, p.lat.values), p[["vx", "vy", "vz"]].values)
        # The truth holds one state a minute. Between two, a car takes corners that
        # no curve through them shows, which would count against the tracker.
        off = (p.t.values - self.times[0]) % 60
        p["near"] = np.minimum(off, 60 - off) <= NEAR
        p["ve"], p["vn"] = vl[:, 0], vl[:, 1]
        r, c = enu(p.lon.values, p.lat.values), full(np.array(list(p["cov"])))[:, 3:, 3:]
        cv = (r @ c @ np.swapaxes(r, 1, 2))[:, :2, :2] + 1e-6 * np.eye(2)
        dv = np.stack([vl[:, 0] - s["ve"], vl[:, 1] - s["vn"]], -1)
        p["vnees"] = np.einsum("ni,nij,nj->n", dv, np.linalg.inv(cv), dv)
        p["verr"] = np.hypot(vl[:, 0] - s["ve"], vl[:, 1] - s["vn"])
        p["true_class"] = [self.entities[x]["class"] if x in self.entities else "" for x in p.entity]

    def summary(self):
        p, out = self.points, {}
        moving = p[p.track.str[0].isin(["T", "R"])]
        mti = self.links[(self.links.feed == "mti") & (self.links.entity != "")]
        count = mti.groupby("entity").size()
        # The domain in which radar saw an entity most.
        i = np.clip(np.searchsorted(self.times, mti.collected.values), 0, len(self.times) - 1)
        dom = pd.Series(self.grid["type"][[self.names[e] for e in mti.entity], i], index=mti.index)
        home = mti.assign(dom=dom).groupby("entity").dom.agg(lambda x: x.mode()[0])
        live = moving[moving.status == "confirmed"]
        spans = moving.groupby("track").agg(a=("t", "min"), b=("t", "max"), entity=("entity", "first"))
        seen = mti.groupby("entity").collected.agg(["min", "max"])
        used = self.uses.merge(mti[["id", "collected"]], on="id").sort_values("collected")
        owner = {e["address"]: i for i, e in self.entities.items() if e.get("address")}
        last_name = moving[moving.address != ""].groupby("track").address.last()
        named_as = last_name.map(lambda a: owner.get(a.split("/")[-1], ""))
        for d in DOMAINS:
            es = count.index[(count >= 5) & (home.reindex(count.index) == d)]
            tracked = set(live.entity) & set(es)
            cover, switches = [], 0
            for e, g in used[used.entity.isin(es)].groupby("entity"):
                ids = g.track.values
                switches += int((ids[1:] != ids[:-1]).sum())
            sp = {e: g for e, g in spans.groupby("entity")}
            for e in es:
                a, b = seen.loc[e]
                got, end = 0.0, a
                for x, y in sorted(zip(sp[e].a, sp[e].b)) if e in sp else []:
                    x, y = max(x, end), min(y, b)
                    if y > x:
                        got, end = got + y - x, y
                cover.append(got / max(b - a, 1))
            q = live[live.ok & live.near & (live.domain == d)]
            last = moving[moving.domain == d].groupby("track").last()
            kinds = moving[moving.kind == d].groupby("track").first()
            false = [t for t in kinds.index if self.main.get(t, "") == "" or self.purity.get(t, 0) < 0.5]
            life = spans.loc[[t for t in kinds.index if t in spans.index]]
            named = last[last.true_class != ""]
            out[d] = {
                "entities with 5 or more detections": len(es),
                "of these with a track, %": 100 * len(tracked) / max(len(es), 1),
                "time covered between first and last detection, %": 100 * np.mean(cover) if cover else np.nan,
                "position error median, m": q.err.median(),
                "position error 95 %, m": q.err.quantile(0.95),
                "velocity error median, m/s": q.verr.median(),
                "NEES (2 is right), mean": q.nees.mean(),
                "NEES below 95 % limit, %": 100 * (q.nees < 5.99).mean(),
                "velocity below 95 % limit, %": 100 * (q.vnees < 5.99).mean(),
                "tracks": len(kinds),
                "false or mixed tracks, %": 100 * len(false) / max(len(kinds), 1),
                "track purity, mean %": 100 * np.mean([self.purity.get(t, 0) for t in kinds.index]) if len(kinds) else np.nan,
                "ID changes per entity and hour": switches / max(sum((seen.loc[e]["max"] - seen.loc[e]["min"]) / 3600 for e in es), 1e-9),
                "track length median, min": (life.b - life.a).median() / 60,
                "domain right, %": 100 * (q.kind == q.domain).mean(),
                "class right at the end, %": 100 * (named.cls == named.true_class).mean(),
                "tracks with a name or address, %": 100 * (last.address != "").mean(),
                "of these with the right address, %": 100 * np.mean([self.entities[e]["address"] == a.split("/")[-1] for e, a in zip(last.entity, last.address) if a and e]) if (last.address != "").any() else np.nan,
            }
            # Radar measurements that went to a track named after something else.
            r = used[used.track.isin(named_as.index)]
            r = r[r.entity.map(home) == d]
            out[d]["detections given to a track of another name, %"] = 100 * (named_as.reindex(r.track).values != r.entity.values).mean()
        return pd.DataFrame(out)


if __name__ == "__main__":
    r = Run(sys.argv[1])
    print(r.summary().round(2).to_string())
    if len(sys.argv) > 2:
        import tracker_plots
        tracker_plots.draw(r, sys.argv[2])
