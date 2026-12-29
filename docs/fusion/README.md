# Fusion beside a tracker

`fusion run` works next to a low-latency tracker. It reads the measurement files of
all feeds and the track files that the tracker writes, and writes what it makes of
them to a folder of its own. The tracker does not have to change.

- [REPORT.md](REPORT.md): the design, why it is so, what it achieves, and what it does not.
- This page: how to run it and what comes out.

## Run it

```sh
go run ./cmd/sim hifi -run runs/demo -duration 6h -speed 0                                # the simulator
go run ./cmd/sim feed-tracker -feeds mti -features none -in runs/demo/in -out runs/demo/kinematic        # stands in for your tracker
go run ./cmd/fusion run -in runs/demo/in -tracks runs/demo/kinematic -out runs/demo/fusion
```

With containers, `RUN=demo docker compose -f compose.hifi.yaml --profile fusion up -d` starts
the simulator, both programs and the map. With `TRACKS=fusion` too, the map shows the fused tracks.
The `S3_*` and `AWS_*` variables say where the bucket is, as for every other program here.
`-forget 12h` (or `FUSION_FORGET`) says how long an entity without a sign is remembered; one that
reports itself is always known again by its address.

**With your own tracker**, leave out the second command and give its output prefix as
`-tracks`. The fusion needs one file per track point, as `feed.TrackPoint` describes, and
of that only `track`, `issued`, `status` and `sources`: the IDs of the detections behind
the point. It takes positions from the detections themselves.

The fusion starts from the first file after a restart, comes to the same results, and does
not write again what is stored. **It never removes earlier results.** If the output folder holds
those of other input, other learned numbers or another version of the program, it stops and
says so: give it another `-out`. It never waits more than 20 s of real time for the tracker.

## What it writes

All under `runs/<name>/fusion/`, with keys like those of the feeds
(`<folder>/<day>/<minute>/<time>_<id>.json`), so that `feed.Watcher` finds new files.

| Folder | One file for | Holds |
|---|---|---|
| `tracks/` | each entity that changed in a round (every 5 minutes) | its newest state, class and name, as a `feed.TrackPoint` |
| `entities/` | each version of an entity | all that is known of it: see below |
| `memory/<entity>.json` | each entity | the newest version, found by name |
| `flags/` | each minute | for each detection: the probability that it is a false alarm, and flags |
| `fusion.json` | the run | how far it is |

An entity record (`fusion.Record`) holds:

- `classes`, `length_m`, `length_sigma_m`: what it is and how long, with probabilities.
- `parts`: which stretches of which tracks belong to it, each with the probability that it
  follows the one before. A consumer that wants to be careful cuts where this is low.
- `address`, `name`: from self reports, with the probability of that match.
- `emitters`, `images`, `detections_without_track`: the other files that belong to it.
- `radar_looks`: from which sides radar saw it over all passes, and how bright it was.
- `path`: its history, smoothed with everything that is known by now.
- `version`, `status`, `into`: nothing is overwritten in `entities/`. If two entities turn
  out to be one, the one that ends gets a last version with status `merged`.

**To see what was believed at a moment**, take for each entity the newest version in `entities/`
that was issued by then, and leave out those with status `merged`. Each version holds the whole
path as it was seen at that time, so two versions show how the estimate changed.

## Class and size in the state of a tracker

`sim feed-tracker -features state` keeps an estimate of class and size for each track, uses it to
match detections, and writes `classes`, `length_m` and `length_sigma_m` into the track points.
`own` (the default) compares size and strength in a simpler way, and `none` is purely kinematic.
With containers, `TRACKER_FEATURES` sets the same for the tracker beside the fusion, where `none`
is the default. A folder of tracks belongs to one choice: with another one the tracker stops and
asks for another `-out`. [REPORT.md](REPORT.md) says what it brings.

## Scores for a tracker that can take them

`Engine.Score(track, detection, course, sigma)` gives the log likelihood ratio that a
detection is the thing behind a track, from features alone. It is limited to -5 to +3.
It contains no kinematics, so a tracker can simply add it to its own score. In this
repository `feedtracker.Tracker.Scorer` takes it. It must be called in the same process:
there is no service for it yet.

## Learn, measure

```sh
fusion record -seed 103 -duration 24h -o day.zst     # simulate and keep files and truth
fusion learn -hours 12 -o internal/fusion/learned.json day.zst
fusion eval -i other.zst -hours 8 -o result.json     # tracker and fusion against the truth
fusion eval ... -uses features,reports               # with some kinds of evidence only
fusion eval ... -hook                                # the tracker asks for scores
fusion eval ... -tracker state                       # another way for the tracker to use features
fusion eval ... -tracker-oracle 2                    # the truth picks among close choices: a ceiling
fusion eval ... -tracker-tile 2                      # a tracker for each 2 by 2 degrees, no handoffs
fusion eval ... -forget 4 -brief                     # another memory time, in hours
fusion eval ... -study better.zst                    # teach the RCS and HRR library
fusion gate -i other.zst                             # score the flags
fusion library -o internal/fusion/physics.gob.zst    # build the library from the signature model
```

`learned.json` and `physics.gob.zst` are built into the program. Truth is used by `learn`,
`eval` and `gate` only; `run` never reads it.

## Code

| File in `internal/fusion` | Does |
|---|---|
| `evidence.go` | the common evidence space: 27 classes by 7 sizes |
| `library.go`, `study.go` | what classes look like in RCS and HRR; learning that from labelled looks |
| `cutter.go`, `piece.go` | cut tracks into pieces, smooth them, gather their evidence |
| `graph.go`, `sample.go` | the matches that are possible, and the search for the best |
| `feeds.go`, `signals.go`, `attach.go` | self reports, images, signals, detections without a track |
| `memory.go` | entity records |
| `gate.go`, `hook.go` | flags before the tracker, scores for it |
| `learn.go`, `model.go` | the learned numbers |
| `engine.go`, `live/` | rounds; the service on S3 |
| `lab/` | recordings and measurements against the truth |
