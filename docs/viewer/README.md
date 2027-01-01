# The map: runs of the simulator, live and afterwards

`viz watch` (or `viz serve -watch`, or `VIZ_WATCH=1`) looks for `runs/<name>/clock.json`, follows the files of each run and puts them into ClickHouse. The page then offers the run like any other dataset. A run and a recording never share a name: a run beside a recording of its name is called `<name>-run`, and a recording of `scenarios/<name>` beside a run is called `<name>-recording`. `RUNS_PREFIX` names another folder than `runs`, and may end in a pattern such as `runs/viewer-*`. `VIZ_TRACKS` names another folder of tracks than `out`: with `VIZ_TRACKS=fusion` the map and the scores show `runs/<name>/fusion/tracks/`. When it changes, the runs are read again. The fusion's own tracks and entities are read as well, whatever `VIZ_TRACKS` says (see *Entities* below).

## What it does

- **Reading** (`internal/runs`). Each run has followers for its measurements, its tracks, its truth and its clock. Stored are the values that the map needs and the key of the file. Of an image only the description is read, with range requests. A started-over run (`-fresh`) replaces the old one; a run whose files are deleted goes from the list. A page that has it open says so, and follows it again if it starts over.
- **Time.** *Live* keeps to the simulated clock, but no further than what is stored. *Shown when it arrived* (the default for runs) lights up each file when it was delivered. *Shown when it was measured* puts it at its collection time, and *Only what had arrived* (on by default) then leaves out what was still on its way. A feed with nothing in the look back shows the time of its newest file instead of a number; a click goes there, or looks back that far.
- **Speed.** While a run goes on, the bar at the top pauses it or sets its pace (1x to 1000x, or as fast as it can) by writing `control.json`. When the tracker is far behind the simulation, the bar says up to when there are tracks.
- **Marks.** Radar: a dot, with a tick along the line of sight. Signals: a filled star with its ellipse where located, a line for a bearing (with a fan while there are few), a hollow star where only heard. Images: a footprint with strong corners, and the pixels themselves on a close map. Objects in images: an oriented box. Self reports: a hollow arrowhead. Colour is the domain where it is known. The help (`?`) explains all of them.
- **Windows.** A click opens the file itself, read from S3: a summary in words, times and delay, a view made for the feed, all values, the tracks that used it, the key and a download. With the truth layer on it also says what the thing really was and how far off the position is. Several can be open; they move by mouse or arrow keys. Where many things lie at one place, a click lists the nearest 24 by sort, with a button to zoom in. The list, or the track that was selected, stays beside the window.
- **Feed activity.** Files over time and the spread of delays, by feed.
- **Scores.** An object counts as missed only if a sensor had measured it, and the file had arrived, in the last 30 minutes. What nothing measured for 6 hours is left out. A track that the tracker dropped no longer counts. The scores window says so.

## Data quality and trust

A consistency check beside a tracker writes what it finds to `runs/<name>/fusion/consistency/` and how far it trusts each feed and source to `runs/<name>/fusion/trust.json`; the simulator writes what it falsified on purpose to `truth/lies.json` and `truth/offsets.json`. The formats are in `internal/feed/quality.go`. The map reads them from `fusion/` whatever `VIZ_TRACKS` says and follows them while the run goes on. All that it shows is as of the selected time: only what had been said by then.

- **Trust window.** The button *Trust* appears once a run has been checked, with the number of findings believed at the selected time. It lists the trust in each feed for position, kind and size, and identity, with how it was learned; the least trusted sources; the constant offsets found; and the findings, with those taken back. A row or a finding leads to its place on the map. `trust.json` holds only the newest word on sources and offsets, so the map keeps what it saw of earlier ones while it followed the run, also over restarts of the viewer. For a time before the first it kept, the window says that it shows a later report.
- **On the map**, a warning triangle stands beside a track, or the newest self report of an address, that a finding doubts (a false position, a copied or changed address, a false type) or that the tracker flags itself. A recent finding that nothing carries is marked at its place. A click on a triangle is a click on the thing. *Warnings* in the list of layers switches them off.
- **Details.** A track's details and a finding's say what is doubted. The window of a self report, a signal or an object in an image also shows how far its source and its feed are trusted. The search finds tracks and self reports by address, and findings by address or kind.
- **With the truth layer on**, each finding is right, partly right, wrong or cannot be told (as for a run that keeps no record of what was falsified); what was falsified and not yet found is listed; and a window says whether what the file says was falsified. Without it nothing of the truth is shown.

## Entities

The fusion beside a tracker keeps an ID of its own for each object: an *entity*, such as `F000123` or `E0000283`. It is never renumbered. One entity is often made of several tracks of the tracker, one after the other, because the tracker loses an object and finds it again under a new ID, or changes its mind. Each change of an entity is a new *version* in `runs/<name>/fusion/entities/` (`feed.EntityRecord`, in `internal/feed/entity.go`). The fusion's tracks are in `runs/<name>/fusion/tracks/`, with the entity's ID as their track ID.

- **Reading.** The watcher follows both folders into ClickHouse while the run goes on and afterwards: versions into the table `entities`, fused tracks as the dataset `<name>~fused` beside the tracker's. A fusion run again from the start replaces what it wrote before.
- **On the map**, the layer *Fused entities* shows each entity as a pale ring, with a wide pale band for its past path. The tracker's tracks keep their own symbols and IDs (starting with `T`) inside it. The layer shows only for runs with a fusion.
- **Search** finds entities by their ID, name or address, and by a track ID of the tracker: all entities that hold a part of that track. A track's details name its entities too. A click on a ring opens its entity.
- **The entity view** shows the entity as it was believed at the selected time: the newest version issued by then. *As known now* shows the newest of all. On the map:
  - its fused path over its whole life, as a pale band;
  - each part of a tracker's track on it, in a colour of its own with the track's ID, and dashes from one part to the next;
  - all its files lit and the rest of the map dimmed, whenever they were measured: the detections of its parts, its self reports by address while it was seen, its signals, the objects of it in images and their images, and detections that no track took;
  - a dot where it was at the selected time.
- **Its detections** are the sources of its parts' track points from each part's start to its end. The newest point that names a detection says which track it belongs to, and `withdrawn` counts only from the track that named it last. As believed at a time, only what the tracker had said and what had arrived by then counts.
- **The panel** has a time strip of its parts (lanes for tracks that overlap, dashes for gaps) and of its radar detections, reports, images and signals; a click sets the time. Below are its class, size, name, address and the settings that joined it; the parts, with how likely each follows the one before (in yellow below 90%); the entities it was split from, merged with or split off; and its versions, each with what changed. A click on a version goes to the time it was issued. A merged entity leads to the one it went into, and shows what it held before the merge. Routine versions that only took in more of the same are one row.
- **On a phone** the panel is a sheet over the lower half of the map. The grip makes it taller.

| | |
|---|---|
| ![entity](plots/entity-desktop.jpg) | An entity made of five tracks over two hours, each part in its own colour with its ID. All else is dimmed. (Made-up entity on real tracks of the tracker: `runs/viewer-syn`.) |
| ![versions](plots/entity-versions.jpg) | As known now: F900002 took in F900003 when the tracker had lost the object for 12 minutes. The second part is 88% likely to follow the first. |
| ![merged](plots/entity-merged.jpg) | A version that the fusion wrote (by the `ids` branch): E0001334 went into E0000440. The view shows what it held before the merge. |
| ![phone](plots/entity-phone.jpg) | The same entity on a phone. |
| ![end to end](plots/entity-e2e.jpg) | A real run end to end (simulator, the MHT, the fusion with public IDs): E0000686, a tractor-trailer, as believed at 04:00, made of eight parts of six tracks of the MHT. |
| ![end to end, now](plots/entity-e2e-now.jpg) | The same as known now: 19 parts, with the MHT's later lives of a track (`T0056273b`) and a track it cut in two; its versions show a split into E0002634 and the merge back. |

Made-up entities for tests: `go run ./e2e/entities -run runs/<name>` writes an entity of many tracks, a merge, a split, an undone merge and one that goes dormant and comes back, on the tracks of the run. `-records` loads records that a fusion wrote elsewhere; `-heavy 60` writes one entity of 60 stretches over the whole run, to time queries.

## Pictures

All from the full run: 2,000 entities, 72 h, seen while it was going on as fast as it could.

| | |
|---|---|
| ![overview](plots/overview.jpg) | All feeds and 1,600 tracks. Thin lines are bearings of signals. |
| ![on the map](plots/on_the_map.jpg) | A radar image of a port laid on the map, with the objects found in it, the truth (crosses) and the true site (circle). |
| ![mti](plots/mti.jpg) | Radar detection of a large container ship: range profile, noise, length of the echo, geometry. |
| ![signals](plots/signals.jpg) | Signal: likely emitters, pulses and scan (sketched from the values). |
| ![imagery](plots/imagery.jpg) | An optical image with what the classifier found. It zooms to full detail. |
| ![classification](plots/classification.jpg) | One object: its crop, class probabilities, tick at the true class. |
| ![truth](plots/truth.jpg) | A self report against the truth, and the track that used it. |
| ![track](plots/track.jpg) | A track point, with links to its measurements. |
| ![activity](plots/activity.jpg) | Feed activity: seconds for radar, minutes to hours for the rest. |
| ![live](plots/live.jpg) | A run at full speed, followed live. The bar says how far the tracker is. |
| ![scores](plots/scores.jpg) | Scores of the basic tracker over all 72 h: typical position error 394 m, 21% of the measured objects without a track, 40% of the tracks without an object. Its velocity uncertainty is far too small, most of all for ships. |

## Checks

Measured on 4 shared cores with S3 and ClickHouse on the same machine.

| Check | Result | Wanted |
|---|---|---|
| Reading a finished run: 106,847 measurements and 70,187 track points, plus 435,000 true states | 36 s, about 4,900 files/s | 1,000 files/s |
| The full run, 1.4 million measurements and 0.86 million track points stored: overlay picture 10 min, 3 h and 24 h back | 0.12 to 0.55 s; 0.5 to 0.6 s; 1.4 to 1.5 s | |
| The same: counts in view; feed activity; bars on the time line | 0.11 s; 0.17 s; 0.07 s | |
| Memory of the viz service over the same run, with its watcher | 280 MB | 2 GB |
| Scoring the full run, a moment about every 10 min of it (446 of them) | 4.4 min, 0.6 s each; was about 38 s each, so scores fell many hours behind | faster than the run |
| Stored time behind the run's clock at 60x, 25 samples | median 0.5 s, most 1.6 s of real time | 2 s |
| Overlay picture 1720 x 1040, all feeds and tracks, 10 min back | 0.04 to 0.10 s | |
| The same without paths, 3 h back | 0.14 to 0.19 s | |
| Counts in view; feed activity | 0.02 s; 0.02 s | |
| Watcher restarted twice while files arrive (`TestFollowRun`, 3 runs after the fix below) | each file once, none lost | |
| Run started over; run deleted (same test) | replaced; gone from the list | |
| `e2e/runs.cjs` in Chromium: layers, time modes, a click on an item of each feed, windows, tracks, activity | pass | |
| The same: following, pausing and resuming a running simulation | pass | |
| `e2e/page.cjs`, all 7 tests, with live data over Kafka | pass | |
| `VIZ_INTEGRATION=1 go test ./internal/store ./internal/runs` | pass | |
| `e2e/entities.cjs`, all 6 tests, desktop and phone: search, the entity view, highlighting, versions, a click on a ring, records of the fusion | pass | |
| Entity with 60 parts over 24 h (`runs/viewer-day`, 306,000 track points, 519,000 files), panel first time; again | 2.2 s (0.1 s for 1 part); 1 to 15 ms | |
| The same: map picture 1720 x 1040 with the entity lit; without | 0.07 to 0.36 s; 0.07 to 0.26 s | |
| Search of entities, 19,000 entities in 64,000 versions (`runs/viewer-a`, real fusion, 6 h) | median 0.41 to 0.72 s | |
| Findings, trust and the record of what was falsified followed while written, over restarts of the watcher and of the check (`TestFollowQuality`) | pass | |
| Run started over with `-fresh`, and its files removed, while a page had it open | the page says so, then follows the new run | |

The restart test found an error: a watcher stopped in its first second stored track points twice. It now always compares with what is stored, and removes rows of a half-finished insert.

## Known limits

- Entities were tried with the fusion of multi-int-tracker on a 6 h run, with made-up entities on real tracks, and with records from the `ids` branch without their tracks. Not yet with the MHT tracker's output and the fusion together.
- Search of entities reads the newest version of every entity; with 64,000 versions it takes about 0.4 s. Far more versions will want an index.

- The data-quality views were tried with sample files made to the formats. The checks that write them are not part of this repository.
- A finding marks a thing by the track it names, or by the address it sends. A finding about a sensor or a classifier marks nothing on the map.
- At full speed on a busy machine of 4 cores the basic tracker fell up to 9 simulated hours behind the simulator. The newest moment then has no tracks; the bar says so.
- Truth is written about once a minute, so near the live edge a window may say that the truth has yet to be written. The page does not show up to when it is known.
- Speed and delay were measured on Linux, not on a MacBook Air.
- The length in the radar window is a simple estimate: from the first to the last echo 10 dB over the noise and within 30 dB of the peak. Weak targets come out too short.
- Pulse and scan drawings are sketches from the parameters, not recorded signals.
- At most 40,000 marks are drawn at once, the newest first.
- A run that a person removed comes back with *Load*, after some seconds.
