# The feeds: files and folders

The simulator delivers each measurement as one file under an S3 prefix, at the
simulated moment it would reach a tracker. A tracker watches that prefix and
writes one file per track point under another. The map reads both.

```
runs/<name>/
  in/                                   what a tracker may read
    mti/20270104/0312/20270104T031207.250_mti-0000123.json
    signals/<day>/<minute>/<available>_<id>.json
    imagery/<day>/<minute>/<available>_<id>.tif
    classification/<day>/<minute>/<available>_<id>.json
    self_reports/<day>/<minute>/<available>_<id>.json
    tasks/<day>/<minute>/<published>_<id>.json     plans, not measurements
    orbits/<time>.json, sensors/sensors.json       satellites, for the map
  out/
    tracks/<day>/<minute>/<issued>_<id>.json       one track point each
  truth/                                what really happened; a tracker never reads it
    scenario.yaml  entities.json  sites.json
    states/<until>.parquet              true states, once a minute
    links/<until>.parquet               which entity each file came from
  clock.json                            simulated time, about once a second
  control.json                          speed and pause, written by a person
```

Folders are named after the minute in which a file became **available**, not the
minute in which it was measured. The simulator promises that once a file appears
in some minute's folder, every file of earlier minutes is there, in all feeds.
So a reader only lists the newest folders (`internal/feed.Watcher` does this).

Every file has `id`, `feed`, `collected`, `available` and `sensor`. Times are UTC.
Positions are WGS84 degrees and metres. Vectors and covariances use Earth-fixed
axes (ECEF), metres and seconds; covariances are `xx, xy, xz, yy, yz, zz`. Angles
are degrees, bearings clockwise from true north.

| Feed | One file is | Delay |
|---|---|---|
| `mti` | one radar detection of something that moves, with range, range rate, RCS and an HRR profile | seconds |
| `signals` | one interception of an emitter: heard only, with a bearing, or with a position | minutes to hours |
| `imagery` | one raw optical or SAR image, a 16-bit GeoTIFF with its description as JSON in tag 270 | hours to days |
| `classification` | one object that the automatic classifier found in an image | minutes after the image |
| `self_reports` | one position that an entity sent itself (AIS, ADS-B, fleet trackers) | minutes to hours |

The exact fields are the Go types in `internal/feed/feed.go`, whose comments say
what each means.
