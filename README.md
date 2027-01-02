# In-cluster visualization

A map of measurements, tracks, satellites and tasking that is drawn in the
cluster and sent to the browser as pictures, so that a view of millions of
points costs a weak client no more than looking at a web map. It shows live data
from Kafka and recordings from S3 in the same way.

This is a working prototype. Everything around it is simulated, by programs that live in
two other repositories and meet this one only in files on S3 and messages on Kafka:

| Repository | Does |
|---|---|
| [multi-int-sim](https://github.com/jmbrittain25/multi-int-sim) | makes the truth and the data feeds |
| [multi-int-tracker](https://github.com/jmbrittain25/multi-int-tracker) | turns the feeds into tracks |
| **in-cluster-viz** | shows feeds, tracks and truth on a map, and scores tracks |

## Start it

You need Docker with Compose, and 8 GB of memory for it. A copy held to 4 GB in all
still ran the live simulation, a 54 million measurement recording and 15 people at once.

```sh
docker compose up -d --build
```

This also builds the simulator and the tracker, from the main branches of their repositories.
To run your own copies, check them out beside this one and set
`SIM_SOURCE=../multi-int-sim TRACKER_SOURCE=../multi-int-tracker`, in the shell or in a file
named `.env`. For their newest version from GitHub, run `docker compose build` again.

Open http://localhost:8080. Live simulated data appears within a minute: 10,000
ground, maritime and air objects, 200 satellites and about 5,000 measurements a
second. Tracks follow within seconds, as soon as an object has been seen often enough.

Live data and its archive take about 3 GB of disk an hour, and Kafka up to 3 GB
more. Live data older than three days is dropped, a whole day at a time. Loading a
recording stops while 3 GB are still free, so that live data goes on. The archive
only grows, so stop the demo when you are done with it.

To make a recording to look at offline, with its hidden truth:

```sh
docker compose run --rm scenario -duration 6h -prefix scenarios/six-hours
docker compose run --rm track -prefix scenarios/six-hours       # adds the tracks
```

Then choose the dataset menu at the top left, "Load a recording", and pick it.
`docker compose down` stops everything and keeps the data; add `-v` to remove
the data too.

## The high-fidelity simulator

A second, richer simulation runs on files alone: 2,000 entities, radar detections with
range profiles, signals, satellite images, an image classifier and self reports, one file
for each in S3. A basic tracker answers with one file per track point, and a click on a
measurement shows what it is.

```sh
docker compose down                                   # both use the same ports
docker compose -f compose.hifi.yaml up -d --build
```

`RUN`, `SPEED`, `DURATION` and `SEED` choose the name, pace, length and world of a run.
With `--profile fusion` the fusion runs too. Its tracks and entities show beside the tracker's (see [Entities](docs/viewer/README.md#entities)), and `TRACKS=fusion` shows its tracks in place of the tracker's.

- [The page for these runs](docs/viewer/README.md), with pictures and measurements.
- [The simulator's report](https://github.com/jmbrittain25/multi-int-sim/blob/main/docs/hifi/REPORT.md): what is modelled, how it was
  checked and where it is weak.
- [FEEDS.md](https://github.com/jmbrittain25/multi-int-sim/blob/main/docs/hifi/FEEDS.md): the files, for a tracker of your own.
- [The tracker](https://github.com/jmbrittain25/multi-int-tracker/blob/main/docs/tracker/README.md) and
  [the fusion](https://github.com/jmbrittain25/multi-int-tracker/blob/main/docs/fusion/README.md).

## A five-minute tour

1. **Live.** Open http://localhost:8080 and zoom in anywhere. Counts at the top say
   how much is in view.
2. **The past.** Set *Look back* to an hour or more, then drag the bar at the bottom.
3. **The future.** Set *Look ahead* to 30 minutes: dashed lines are projected tracks,
   dashed areas are tasks to come. *Task timeline* lists them.
4. **Uncertainty.** Zoom in on a few tracks and switch on *Uncertainty*.
5. **A recording with truth.** Run `docker compose run --rm scenario`, which simulates one
   hour, and `docker compose run --rm track`. Both take a minute or so. Open the menu at the top left, press *Load* beside
   `scenarios/demo`, then *Open* it.
6. **Was the prediction right?** In that recording, set *Look ahead* to 30 minutes and
   switch on *Show what really happened*.
7. **Is the tracker any good?** Open *Tracker scores*, scroll to *Where it went wrong*
   and pick a line: the map goes to that track at that moment, with the truth in pink.

## Look around

- **Time**: drag the bar at the bottom, press play, or use the arrow keys. *Look
  back* sets how much past to show. *Look ahead* shows projected tracks and
  expected tasking.
- **Past and future**: the past fades with age. The future is dashed or hollow.
  Looking ahead from a past moment shows what was predicted then. *Show what
  really happened* adds a pale line for what followed, with dots at the times of
  the hollow predicted ones.
- **Click** anything for its details. Click a track or a satellite to see its
  whole path.
- **Uncertainty ellipses** show the horizontal part of each covariance. Those of
  measurements appear when 10,000 or fewer are in view.
- Click the clock, or press T, to type an exact time. Press / to search for a
  name, address or track.
- **Trust** appears for runs of the simulator that a consistency check has looked
  at: how far each feed and source is believed, and what looks false
  ([more](docs/viewer/README.md#data-quality-and-trust)).
- **Truth** and **Tracker scores** appear for recordings that hold truth: position
  error, missed and false tracks, identity switches, projection error by lead
  time, velocity error, and how often the truth lies inside the stated 95%
  regions of position and velocity. **Where it went wrong** lists the worst tracks
  and objects; pick one to see that moment.
- The address bar holds the whole view, so a link shows someone else the same.

## How it works

```
 satellites, sensors ──► Kafka ──► viz ingest ──► ClickHouse ──► viz serve ──► browser
 your tracker ─────────►   │                         ▲            (draws)
 tasking service ──────────┼──► viz ingest           │
                           └──► viz archive ──► S3 ──┘ viz load
```

| Program | Work |
|---|---|
| `viz serve` | The page, map tiles, overlays, lookups. Keeps no state; run as many as needed. |
| `viz ingest` | Kafka and the tasking service into ClickHouse. Commits only what is stored. |
| `viz receive` | Live data over HTTP, put on the same Kafka topics. For sources that do not speak Kafka. |
| `viz archive` | The same live data into S3, a folder a day, in the layout recordings use. |
| `viz load` | A recording from S3 into ClickHouse. The page does this too. |
| `viz score` | Compares tracks with truth. Runs by itself after a load. |
| `viz watch` | Follows the high-fidelity simulator's runs in S3. `VIZ_WATCH=1` makes `viz serve` do it. |

Measurements are stored in ten-minute, then map-square order, with running
totals by minute, hour and six hours. A picture of a million points reads totals for the
middle of the time span and single measurements only at its ends, so the result is
exact, not a sample.

## How fast it is

Measured on one 4-core, 16 GB machine that also ran the browser, S3 and
ClickHouse, with 3 days of data at 5,000 measurements a second: 1.28 billion
measurements and 22 million track reports, 48 GB in ClickHouse. Half of those
measurements were made by simulating every look, and half by copying each one with
a small shift in place and time. The moments looked at were picked at random, so
little was in memory.

| | |
|---|---|
| Opening the page, 10 to 60 minutes of look-back | 0.7 to 0.8 s, at worst 1.2 s |
| Opening the page, 1 to 3 days of look-back | 1 to 1.4 s, at worst 3.2 s |
| 1,380 tasks, 100 footprints, 9,000 tracks and 15 million measurements in one view | 0.5 s |
| Dragging the time slider | 9 pictures a second within an hour; about 6 across days ¹; 4 to 5 through 6 hours of live data as it comes in |
| Full detail after letting go | 0.2 to 0.3 s within an hour; 0.4 to 0.6 s with 1 to 3 days of look-back ¹; up to 1 s in live data |
| Details after a click | under 50 ms |
| The page itself at 1920 × 1080, with the processor slowed to a sixth | 30 to 59 frames a second, 4 MB of script memory |
| Network while playing | up to 21 Mbit/s; on a 3 Mbit/s link it plays at the same speed with fewer pictures |
| 24 people exploring without pause | a new view in 1 s, 95% within 2.2 s |
| Live data on the map | 2 to 4 s after it was measured |
| 100,000 tracks at once, ten times the simulation | 1.3 s for the whole world, 0.4 s for a region |
| Tracks that each report every 10 seconds | 0.45 s for the whole world |
| Loading a recording | 17.5 million measurements in 20 s; 5,000 small files in 30 s |
| 100,000 measurements a second for a minute, with 6 people exploring | all stored, at most 3 s behind; a new view in 0.3 to 0.6 s, 95% within 1.7 s |

¹ Measured later, on 1.57 billion measurements over 3 days made by repeating six hours
of live data, without tracks.

With the one-hour recording, 100 people who each change their view every 10 seconds
get a new one in 0.1 s (95% within 0.7 s) on that machine, and 200 in 1 to 2 s
(95% within 6 s). With 400, views take 10 s or more, but none fail and the picture
service stays inside 2 GB. For more people, run more copies of `viz serve`: they
share nothing but the database.

Repeat the 100,000 a second with `docker compose run --rm load-test`.

### Sizing

Processor use on that machine, in cores. It is a guide, not a promise: cores differ.

| Work | Cores | Where |
|---|---|---|
| 5,000 measurements a second, nobody watching | 0.35 | two thirds of it ClickHouse |
| 100,000 a second | 2.3 | ClickHouse 0.8, ingest 0.5, archive 0.5, the rest the stand-in tracker and Kafka |
| Each person who changes the view every 10 seconds | 0.015 | two thirds of it `viz serve` |
| A page that follows live data | about 0.3 | half and half |
| Each person who plays or drags through time | 0.6 to 1 | nearly all of it `viz serve` |

So 100 people looking around need about 1.5 cores. Playing is what costs, and it
gives way when cores run short: on the four cores here, 12 people who all play at
once keep their speed and get 2 to 3 pictures a second each instead of 10. No GPU is used.

Memory: 2 GB for each `viz serve`, which fits its caches to its limit. ClickHouse,
with the files it keeps in memory, was seen to use up to 7.4 GB. Disk: about 60 bytes a
measurement in ClickHouse with its totals and tracks, so close to 80 GB for 3 days at
5,000 a second. The archive in S3 comes on top.

## Connect your own systems

Set these in `compose.yaml`, or in `deploy/k8s/viz/config.env` and its secret:

| Setting | Meaning |
|---|---|
| `KAFKA_BROKERS` | Comma-separated brokers. Topics: `measurements`, `tracks`, `orbits`. |
| `TASKING_URL` | Service that answers `GET /tasks?updated_since=<RFC 3339>`. |
| `CLICKHOUSE_ADDR`, `CLICKHOUSE_USER`, `CLICKHOUSE_PASSWORD`, `CLICKHOUSE_DB` | The store. |
| `S3_ENDPOINT`, `S3_BUCKET`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | Recordings and the archive. ClickHouse reads from this address too. |
| `S3_TLS`, `S3_REGION` | `true` for https; the region if it matters (default `us-east-1`). |
| `VIZ_HALF_FOV_DEG` | Half-angle of the sensors, for satellites that no sensor list names. |
| `VIZ_TRACK_STALE_SECONDS` | How long a track stays on the map, and counts in the scores, after its last report (default 300). |
| `VIZ_RETENTION_DAYS` | Days of live data to keep (default 3). `viz ingest` removes older days every hour. |

Messages are JSON. Times are Unix milliseconds, positions WGS84 degrees and
metres, and velocities and covariances use Earth-fixed (ECEF) axes in metres and
seconds.

```jsonc
// measurements: covariance is xx, xy, xz, yy, yz, zz
{"t":1767322800123,"lon":12.34,"lat":45.67,"alt":120,"cov":[900,0,0,900,0,900],"type":"maritime","value":14.2,"sensor":"SIM-001"}
// tracks: the 6x6 covariance as its upper triangle by rows, in the order x y z vx vy vz
{"track":"A17","issued":1767322800000,"t":1767322800000,"type":"air","lon":1.2,"lat":3.4,"alt":9000,"vel":[1,2,3],"cov":[ /* 21 numbers */ ],
 "projected":[{"t":1767323100000,"lon":1.3,"lat":3.5,"alt":9000,"vel":[1,2,3],"cov":[ /* 21 */ ]}]}
```

Between two reports a track moves along its projected states, and its uncertainty
grows from the 6x6 covariance to that of the next projected state. The map and the
tracker scores do the same.

`type` is `ground`, `maritime` or `air`. The orbits topic takes OMM as JSON, or
TLE text. A task is one version of a plan; send it again with a later `updated`
when it changes, or with `"status":"cancelled"`. A service that always returns
everything works too, as does one that never sends `updated`:

```json
{"id":"T-12","name":"Hamburg area","polygon":[[9,53],[11,53],[11,54]],"start":"2026-01-02T03:00:00Z","end":"2026-01-02T04:00:00Z","satellite":"SIM-001","priority":2,"status":"planned","version":1,"updated":"2026-01-01T03:00:00Z"}
```

Reports more than 30 days old or an hour ahead are rejected, and `viz ingest`
logs an example of what was wrong.

Without Kafka on the sending side, post the same messages over HTTP, as a JSON
array or one per line:

```sh
curl localhost:8070/measurements --data-binary @measurements.jsonl   # or /tracks, /orbits
{"accepted":5000,"rejected":0}
```

It answers once Kafka has the data. A 503 means that some of it was not stored:
send it again.

### Evaluate your tracker on simulated data

Against a recording, as often as you like:

1. Make one: `docker compose run --rm scenario -duration 6h -prefix scenarios/six-hours`.
2. Run your tracker on its `measurements/`, which are Parquet files with one row a
   measurement. Do not let it read `truth/`.
3. Write its output as Parquet under `runs/my-tracker-1/tracks/`, one row a report,
   with the columns `track`, `t`, `type`, `lon`, `lat`, `alt`, `vel` (3 numbers),
   `cov` (21), and `proj_t` (milliseconds), `proj_lon`, `proj_lat` and
   `proj_alt` as lists with one entry a projected state, and `proj_cov` as one list
   with 21 numbers a state. After
   `docker compose run --rm track -prefix scenarios/six-hours`, `scenarios/six-hours/tracks/`
   holds an example.
4. Add `runs/my-tracker-1/mapping.yaml` with the line `base: scenarios/six-hours`. The
   run then takes the measurements, truth and everything else it lacks from there.
5. Load `runs/my-tracker-1` from the page and open **Tracker scores**. *Compare with*
   puts another run over the same time beside it.
6. After a change to your tracker, write the files again and press *Load new files*. It
   notices files that have changed and starts that run over.

Against the live simulation: stop the stand-in with `docker compose stop tracker`, and
let yours read the topic `measurements` and write to `tracks` at `localhost:19092`.
Truth stays out of Kafka, but goes to the archive. To score a day, load
`archive/live/<date>`. For something that ran past midnight UTC, choose the first
and last day in the page, or load `'archive/live/{2026-12-23,2026-12-24}'`. Loading
`archive/live` itself takes every day there is.

The bucket is `viz` at http://localhost:7070, with the access key `vizlocal` and the
secret `vizlocal-secret`. Any S3 client can read and write it.

### Recordings in your own format

A recording is an S3 prefix with folders `measurements`, `tracks`, `truth`,
`orbits`, `sensors` and `tasks`, any of which may be missing. If yours looks
different, put a `mapping.yaml` at the prefix. It says only what differs:

```yaml
measurements:
  folder: detections
  format: CSVWithNames   # or Parquet, JSONEachRow
  time: s                # or datetime, ms, us, ns
  angle: rad             # or deg
  length: km             # or m
  frame: enu             # axes of the covariance; or ecef
  columns: {t: when, lon: x, lat: y, alt: h, cov_xx: see, cov_xy: sen, cov_yy: snn, cov_zz: suu, type: class, sensor: src}
```

Only a time, a place, and the names of tracks and objects are required; rows with
an impossible time or place are left out and counted. A list of columns replaces the default list. The defaults are in
`internal/store/load.go`.

## Kubernetes

`deploy/k8s/demo` runs everything in one namespace with small, single copies of
the stores. `deploy/k8s/viz` is the tool alone, for a cluster that has Kafka,
ClickHouse and S3.

```sh
docker compose build                      # all three images; push or load them to the cluster
kubectl apply -k deploy/k8s/demo
kubectl -n viz port-forward svc/viz 8080:80
```

For every push, GitHub runs this demo in a small real cluster (kind, three worker
nodes that share 4 cores), tries the page there, then kills the reader, ClickHouse,
Kafka and the page's pods and checks that live data comes back with nothing stored
twice. The files also pass Kubernetes' strictest pod security policy. A cluster with
separate machines, its own storage class and an ingress has not been tried yet.

## Develop

Go is the only tool needed; the page has no build step.

```sh
docker compose up -d clickhouse kafka s3   # and world, tasker, tracker for live data
. ./.env.dev
go run ./cmd/viz serve
go test ./...
VIZ_INTEGRATION=1 go test ./internal/store ./internal/runs   # needs ClickHouse and S3
```

`e2e/page.cjs` tries the page in a real browser. How to run it stands at its top, and
GitHub runs it for every push. `e2e/runs.cjs` and `e2e/entities.cjs` do the same for runs of the
simulator and for the entities of the fusion.

`internal/feed`, `wire`, `class`, `geo`, `objstore` and `kafka` are copies: multi-int-sim is the
home of the formats. Change them there, then run `scripts/formats.sh copy` here. The checks on
GitHub compare them, and use the branch of the other repositories with the same name if there is one.

ClickHouse reads recordings itself, so programs outside Docker must know S3 by
the same name: add `127.0.0.1 s3` to `/etc/hosts` and set `S3_ENDPOINT=s3:7070`.

## Not here yet

- 3D, sign-in and access rules. Anyone who can reach the port can see everything
  and load or delete recordings.
- Objects in space. Satellites are drawn, but nothing else in orbit.
- Orbits with a period over 225 minutes, which need the deep-space model.
