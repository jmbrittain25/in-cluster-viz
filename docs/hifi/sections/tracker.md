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
| Self reports | An address belongs to one track. It joins the radar track that fits at the time of the report, by a clear margin; else it has its own track (id `R...`), joined later. Two reports that do not fit free the address. |
| Signals | With a position: evidence for the class only. Bearings and detections are not used. |
| Classification | Evidence for the class of a track that was there at the time, else a still object (id `S...`). |
| Class | Product over the published classes with a floor, from size, strength, top speed, emitters, reports and images. Repeated radar looks count less and less. |
| Output | At confirmation, on a change of class, domain or name, when dropped, and otherwise at most every 15 s of simulated time. Tentative tracks are not written. Projections to 30 min (air 15). `sources` lists every file used since the last point and no rejected one. |
| Restart | `out/tracker.json` says how far the output is complete. A restart tracks everything again and writes only what is newer. If that file is missing or the input is another run, `out/tracks` is removed and tracking starts over. |

## Checks

`docs/hifi/checks/tracker.py` compares track files with the truth and shares no code with the tracker. Run: `runs/int1`,
all feeds, 4 h, 67,471 files. A track belongs to the entity that gave most of its measurements.

**These figures are in-sample.** The association margins were tuned on this run, and the table of typical RCS comes
from earlier simulator runs with the truth at hand. Expect somewhat worse on a new run; no separate one was scored.

| What | Expected | Ground | Sea | Air |
|---|---|---|---|---|
| Entities with 5 or more detections | | 462 | 351 | 65 |
| of these with a confirmed track | high | 89 % | 97 % | 82 % |
| Time covered between first and last detection | high | 58 % | 90 % | 65 % |
| Position error, median / 95 % | | 89 / 486 m | 24 / 199 m | 102 / 545 m |
| Velocity error, median | | 2.4 m/s | 0.11 m/s | 1.5 m/s |
| Squared error over covariance below 5.99 | 95 % | **76 %** | 94 % | **87 %** |
| Mean of the same (NEES) | 2 | 1.1 million | 71,000 | 1,081 |
| False or mixed tracks | 0 | 3.9 % | 1.0 % | 0 % |
| ID changes for each entity and hour | 0 | **2.2** | 0.17 | 0.64 |
| Median length of a track | | 15 min | 219 min | 13 min |
| Domain right | 100 % | 99 % | 99.7 % | 99 % |
| Likeliest class right at the end | | 66 % | 91 % | 79 % |
| Tracks with a name or address | | 21 % | 77 % | 42 % |
| of these the right one | 100 % | 98 % | 94 % | 100 % |

The mean NEES is ruled by a few tracks that follow one thing and are named after another, kilometres off; the share
below the limit says more.

| Other check | Expected | Got |
|---|---|---|
| NEES on synthetic straight legs with turns (sea, ground, air) | 2 | 1.9, 1.9, 1.8 |
| Crossing ships, late report, dropping, seaplane and amphibian, images and signals | one right track each | pass |
| Order of files within a moment | same points | same |
| S3 run against a replay in memory (50,668 points) | identical | identical |
| Stopped and started again on S3 (synthetic files) | identical | identical |
| `sources` of the S3 run | no id twice | 57,325 ids, all unique |
| Throughput with S3 on 2 cores, all feeds | 1,500 files/s | 2,400 files/s |
| Throughput with S3 on 2 cores, `-feeds mti` | | 2,500 files/s |
| Throughput of the tracker alone, one core | | about 6,000 files/s |
| Memory, 4 h run | | 290 MB |

The S3 comparison, throughput and memory were measured just before a last small change to one association term.

## Plots

![Map](../plots/tracker/map.png)
Tracks lie on the roads, lanes and airways. Straight orange lines across bends are gaps; the few across the sea are wrong joins.

![Errors](../plots/tracker/errors.png)
Ships match theory. The ground excess sits in the last bin, 12 and more: mostly wrong associations, as more process noise did not help. Projections grow about as stated.

![Story](../plots/tracker/story.png)
One ship: the name comes after 50 minutes and settles the class at once.

![Completeness](../plots/tracker/completeness.png)
Nearly all moving ships have a track. Aircraft are fewer because radar sees fewer of them. Small ground classes are mixed up.

## Known limits

- **Ground traffic is the weak spot.** Convoys and close cars on one road swap tracks at a revisit of minutes. More process noise did not help; road maps or multiple hypotheses would.
- About one in twenty named ships carries another's name, mostly small craft near ports.
- Car, box truck, tracked and amphibious vehicles look alike to HRR at this signal strength.
- Stops are not modelled: a halted vehicle is lost and starts a new track.
- Still objects were tested with synthetic files only: no classification reached them within the 4 h of this run. They are not linked to the track that left or arrived.
- A restart reads the whole run again: about 7 minutes for a million files at the rate above.
- A file that S3 delays by more than 3 s when simulated time is slow is used late, and a replay may then differ slightly.
- Memory is bounded for each track, but a full 3 day run was not tried.
