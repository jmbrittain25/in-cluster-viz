# The basic tracker

`sim feed-tracker` (`internal/feedtracker`) watches the input prefix and writes one file per track point.
It is meant to be simple and sound, not the best tracker possible.

## How it works

| Step | What is done |
|---|---|
| Reading | `feed.Watcher` twice a second, 32 downloads at a time, processed in order of (available, id). A minute is used once a later one has appeared, or after 3 s of real time. Raw images are not read; their classifications are. `-feeds mti` limits it to some feeds. |
| Motion | Interacting multiple model filter with a calm and an agile model (Blom and Bar-Shalom 1988). Velocity is an Ornstein-Uhlenbeck process, so speed stays possible over long gaps. Position (3D covariance) and range rate update it. |
| Domain | Air from the search mode; land or sea from the coastline (90 m grid, public geography), as a sea dwell also sees the coast road. Things on the surface are tracked along it. |
| Extended targets | A quarter of the measured HRR extent is added to the error along the line of sight, because the echo is not at the middle of a ship. |
| Association | Global nearest neighbour per dwell on likelihood against the density of unknown objects, with a term for RCS and HRR length. Gate: chi-square 99.9 %. |
| Life | Confirmed after 3 hits with enough likelihood; continues a lost track if place and velocity fit. Dropped after 30 min (ground), 3 h (sea) or 20 min (air) without news, later if it reports itself, or when too uncertain. |
| Late files | Each track remembers up to 6 h or 128 measurements. A late one is put in at its own time and everything after it is filtered again, so the result is that of files in order (tested). Files older than the memory do not move a track. |
| Self reports | An address belongs to one track. It joins the radar track that fits at the time of the report, by a clear margin; else it has its own track (id `R...`), joined later. Two reports that do not fit free the address. What reports that it stands still takes no detections, and gives up its name if radar saw the track go on. A name silent for 30 min gives way to one whose reports fit. |
| Signals | With a position: evidence for the class only. Bearings and detections are not used. |
| Classification | Evidence for the class of a track that was there at the time, else a still object (id `S...`). |
| Class | Product over the published classes with a floor, from size, strength, top speed, emitters, reports and images. Repeated radar looks count less and less. |
| Output | At confirmation, on a change of class, domain or name, when dropped, and otherwise at most every 15 s of simulated time. Tentative tracks are not written. Projections to 30 min (air 15). `sources` lists every file used since the last point and no rejected one. |
| Restart | `out/tracker.json` says how far the output is complete. A restart tracks everything again and writes only what is newer. If that file is missing or the input is another run, `out/tracks` is removed and tracking starts over. |

## Checks

`docs/hifi/checks/tracker.py` compares track files with the truth and shares no code with the tracker. A track belongs
to the entity that gave most of its measurements.

**These figures are out of sample.** The changes below were chosen on two windows of the 72 h run (seed 1, hours 0-12
and 48-60). The table is a run made afterwards: seed 5, 12 h, all feeds, 237,238 files. Its figures were looked at
before the last fix, but every choice was made on the 72 h run. Before is the tracker as it was, on the same files.

| What | Expected | Ground before | after | Sea before | after | Air before | after |
|---|---|---|---|---|---|---|---|
| Entities with 5 or more detections | | 997 | 997 | 440 | 440 | 338 | 338 |
| of these with a confirmed track | high | 91 % | 91 % | 96 % | 97 % | 90 % | 90 % |
| Time covered between first and last detection | high | 40 % | 40 % | 87 % | 87 % | 71 % | 71 % |
| Position error, median | | 84 m | 83 m | 23 m | 23 m | 108 m | 110 m |
| Position error, 95 % | | 1,574 m | 1,251 m | 651 m | **732 m** | 580 m | 608 m |
| Velocity error, median, m/s | | 2.1 | 2.1 | 0.11 | 0.11 | 1.3 | 1.3 |
| Position: squared error over covariance below 5.99 | 95 % | 87 % | 87 % | 92 % | 92 % | 87 % | 87 % |
| Velocity: the same | 95 % | 88 % | 90 % | 93 % | 93 % | 91 % | 91 % |
| Mean of the same for position (NEES) | 2 | 1e7 | **2e7** | 1e5 | **7e6** | 4e5 | 4e5 |
| False or mixed tracks | 0 | 3.1 % | 3.2 % | 2.1 % | 1.8 % | 0.7 % | 0.5 % |
| Detections given to a track of another name | 0 | 10.2 % | 8.8 % | 10.5 % | **8.0 %** | 11.4 % | 9.1 % |
| Names at the end that are right | 100 % | 97.6 % | 98.4 % | 96.3 % | 96.9 % | 98.7 % | 99.3 % |
| ID changes for each entity and hour | 0 | 1.2 | 1.2 | 0.13 | **0.19** | 0.84 | 0.85 |
| Domain right | 100 % | 96 % | 96 % | 99.7 % | 99.7 % | 99 % | 99 % |
| Likeliest class right at the end | | 59 % | 59 % | 89 % | 87 % | 56 % | 57 % |

- Errors are judged within 2 s of a true state, of which there is one a minute. Earlier figures (ground 76 %) used a curve
  through the minutes, and a car takes corners that no such curve shows. Among ground tracks that only ever held one
  entity, 97 % are inside within 1 s of a true state and 74 % half a minute away from one.
- What is left outside is wrong association. A few tracks hundreds of kilometres from their entity rule the mean NEES, so
  it says little; it did not improve. Neither did the sea's largest errors.
- The changes trade a few more tracks at sea for fewer wrong names: a ship that sets out starts a new track, which its
  next report joins to its name.

### Why the map's scores of the 72 h run looked bad

They were 394 m typical error, 21 % of objects untracked, 40 % of tracks without an object, and a velocity uncertainty
that held 46 % of the time instead of 95 %. Hours 0-12 and 48-60 score alike, with the old tracker and the new: **nothing
degrades with time.** Most of it was the counting (`internal/score`, `internal/store`):

| Cause | Effect | Now |
|---|---|---|
| A track's last point has the time of its last measurement, before that of its "coasting" point, so the newest by time still said coasting | Tracks already dropped counted, and stayed on the map, for up to an hour: 27,400 of 41,300 false tracks in 12 h | The point issued last decides |
| Points were used before they were issued | Late reports and still objects (`S...`) counted before anyone knew of them: 1,000 false tracks, and a few percent of objects tracked by hindsight | Only what was issued |
| A coasting ground track is unsure by kilometres after minutes, and says so | False if its object was over 5 km off | Not called false if its own 95 % ellipse exceeds 5 km |
| The velocity covariance is of the time of the report, and was held against the velocity up to an hour later | Looks overconfident on every turn and stop | Only reports up to 20 s old |
| Speed up or down was held to 1 mm/s for ships, which heave | Outside the ellipsoid nearly always (sea: 28 % inside) | Tracker: 0.3 m/s at sea, 0.7 m/s on roads |

The new scores of the check run, from the map's own scorer in a database of its own (tracker before its last small fix):
27 % of objects untracked, 1.7 % of tracks without an object, 301 m, velocity inside 85 %. `docs/hifi/checks/tracker_map.py`,
which shares no code with it, gives:

| Seed 5, 12 h | Counted as before, old tracker | Counted anew, old tracker | Counted anew, new tracker |
|---|---|---|---|
| Objects without a track | 24 % | 27 % | 27 % |
| of ground, sea, air | 36, 3, 36 % | 41, 3, 47 % | 41, 2, 47 % |
| Tracks without an object | 31 % | 1.6 % | 1.8 % |
| Position error, median over all | 94 m | 104 m | 98 m |
| Velocity inside 95 %, ground, sea, air | not comparable | 79, 96, 88 % | 81, 96, 88 % |

The third rule matters most for false tracks: with the first two alone, 32 % became 18 % (hours 0-12 of the 72 h run),
and the third takes that to 1.6 %. Those tracks are lost, not right: on average 75 on the ground and 74 in the air at a time.

**More objects are untracked than the old score said**, as dropped tracks no longer stand in for them. Of the 27 %, 8 are
objects measured fewer than three times in half an hour, which cannot confirm a track. The page's typical error is a
mean over the domains' medians, so ground at 500 m rules it: three quarters of the ground tracks were last seen over two
minutes ago. A match is the nearest object, not surely the right one: 66 % are on the ground, 93 % at sea.

| Other check | Expected | Got |
|---|---|---|
| NEES on synthetic straight legs with turns (sea, ground, air) | 2 | 1.9, 1.9, 1.8 |
| Crossing ships, late report, dropping, seaplane and amphibian, images and signals | one right track each | pass |
| Order of files within a moment | same points | same |
| S3 run against a replay in memory (50,668 points) | identical | identical |
| Stopped and started again on S3 (synthetic files) | identical | identical |
| `sources` of the S3 run | no id twice | 57,325 ids, all unique |
| Throughput with S3 on 2 cores, first 4 h, machine shared (load 10) | 1,500 files/s | about 1,750 files/s |
| the same over all 12 h | 1,500 files/s | **1,370 files/s**, before the changes the same; S3 is the brake |
| Throughput with S3 on 2 cores, `-feeds mti` | | 2,500 files/s |
| Throughput of the tracker alone, one core, 12 h | | 2,800 files/s (before: 2,000 to 2,600) |
| Memory of the tracker's own state, 12 h | bounded | 180 MB, the same at hour 60 |

The S3 comparison, the restart and `-feeds mti` were measured on an earlier 4 h run.

## Plots

![Map](../plots/tracker/map.png)
Seed 5. Tracks lie on the roads, lanes and airways. Straight orange lines across bends are gaps; those across the sea are wrong joins or aircraft taken for vehicles.

![Errors](../plots/tracker/errors.png)
The last bin, 12 and more, is wrong association. On the ground and at sea such tracks also make projections err more than stated.

![Story](../plots/tracker/story.png)
One ship over 12 h: the name comes after 40 minutes and settles the class at once.

![Completeness](../plots/tracker/completeness.png)
Nearly all moving ships have a track. Of the vehicles, a quarter seen three times in an hour have none at a given moment. Small ground classes are mixed up.

## Known limits

- **Ground traffic is the weak spot.** Convoys and close cars on one road swap tracks at a revisit of minutes. More process noise did not help; road maps or multiple hypotheses would.
- About one in thirty named ships carries another's name, mostly after both lay in one port. Ships that never report still swap there.
- Ten times the density of unknown vehicles, against swaps, left 56 % of ground objects untracked instead of 42 %. Shorter coasting changed next to nothing. Neither was kept.
- Car, box truck, tracked and amphibious vehicles look alike to HRR at this signal strength.
- Stops are not modelled: a halted vehicle is lost and starts a new track.
- Still objects are not linked to the track that left or arrived.
- A restart reads the whole run again: about 15 minutes for a million files at the rate above.
- A file that S3 delays by more than 3 s when simulated time is slow is used late, and a replay may then differ slightly.
- The new tracker was replayed on two windows of the 72 h run, not on all of it; the old one ran through all.
