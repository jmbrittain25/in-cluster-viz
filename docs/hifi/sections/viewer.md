# The map: runs of the simulator, live and afterwards

`viz watch` (or `viz serve -watch`, or `VIZ_WATCH=1`) looks for `runs/<name>/clock.json`, follows the files of each run and puts them into ClickHouse. The page then offers the run like any other dataset. `RUNS_PREFIX` names another folder than `runs`. `VIZ_TRACKS` names another folder of tracks than `out`: with `VIZ_TRACKS=fusion` the map and the scores show `runs/<name>/fusion/tracks/`. When it changes, the runs are read again.

## What it does

- **Reading** (`internal/runs`). Each run has followers for its measurements, its tracks, its truth and its clock. Stored are the values that the map needs and the key of the file. Of an image only the description is read, with range requests. A started-over run (`-fresh`) replaces the old one; a run whose files are deleted goes from the list. A page that has it open says so, and follows it again if it starts over.
- **Time.** *Live* keeps to the simulated clock, but no further than what is stored. *Show by: when it arrived* (the default for runs) lights up each file when it was delivered. *When it was measured* puts it at its collection time, and *Only what had arrived* (on by default) then leaves out what was still on its way. A feed with nothing in the look back shows the time of its newest file instead of a number; a click goes there, or looks back that far.
- **Speed.** While a run goes on, the bar at the top pauses it or sets its pace (1x to 1000x, or as fast as it can) by writing `control.json`. When the tracker is far behind the simulation, the bar says up to when there are tracks.
- **Marks.** Radar: a dot, with a tick along the line of sight. Signals: a filled star with its ellipse where located, a line for a bearing (with a fan while there are few), a hollow star where only heard. Images: a footprint with strong corners, and the pixels themselves on a close map. Objects in images: an oriented box. Self reports: a hollow arrowhead. Colour is the domain where it is known. The help (`?`) explains all of them.
- **Windows.** A click opens the file itself, read from S3: a summary in words, times and delay, a view made for the feed, all values, the tracks that used it, the key and a download. With the truth layer on it also says what the thing really was and how far off the position is. Several can be open; they move by mouse or arrow keys. Where many things lie at one place, a click lists the nearest 24 by sort, with a button to zoom in. The list, or the track that was selected, stays beside the window.
- **Feed activity.** Files over time and the spread of delays, by feed.
- **Scores.** An object counts as missed only if a sensor had measured it, and the file had arrived, in the last 30 minutes. What nothing measured for 6 hours is left out. A track that the tracker dropped no longer counts. The scores window says so.

## Pictures

All from the full run: 2,000 entities, 72 h, seen while it was going on as fast as it could.

| | |
|---|---|
| ![overview](../plots/viewer/overview.jpg) | All feeds and 1,600 tracks. Thin lines are bearings of signals. |
| ![on the map](../plots/viewer/on_the_map.jpg) | A radar image of a port laid on the map, with the objects found in it, the truth (crosses) and the true site (circle). |
| ![mti](../plots/viewer/mti.jpg) | Radar detection of a large container ship: range profile, noise, length of the echo, geometry. |
| ![signals](../plots/viewer/signals.jpg) | Signal: likely emitters, pulses and scan (sketched from the values). |
| ![imagery](../plots/viewer/imagery.jpg) | An optical image with what the classifier found. It zooms to full detail. |
| ![classification](../plots/viewer/classification.jpg) | One object: its crop, class probabilities, tick at the true class. |
| ![truth](../plots/viewer/truth.jpg) | A self report against the truth, and the track that used it. |
| ![track](../plots/viewer/track.jpg) | A track point, with links to its measurements. |
| ![activity](../plots/viewer/activity.jpg) | Feed activity: seconds for radar, minutes to hours for the rest. |
| ![live](../plots/viewer/live.jpg) | A run at full speed, followed live. The bar says how far the tracker is. |
| ![scores](../plots/viewer/scores.jpg) | Scores of the basic tracker over all 72 h: typical position error 394 m, 21% of the measured objects without a track, 40% of the tracks without an object. Its velocity uncertainty is far too small, most of all for ships. |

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
| Run started over with `-fresh`, and its files removed, while a page had it open | the page says so, then follows the new run | |

The restart test found an error: a watcher stopped in its first second stored track points twice. It now always compares with what is stored, and removes rows of a half-finished insert.

## Known limits

- At full speed on a busy machine of 4 cores the basic tracker fell up to 9 simulated hours behind the simulator. The newest moment then has no tracks; the bar says so.
- Truth is written about once a minute, so near the live edge a window may say that the truth has yet to be written. The page does not show up to when it is known.
- Speed and delay were measured on Linux, not on a MacBook Air.
- The length in the radar window is a simple estimate: from the first to the last echo 10 dB over the noise and within 30 dB of the peak. Weak targets come out too short.
- Pulse and scan drawings are sketches from the parameters, not recorded signals.
- At most 40,000 marks are drawn at once, the newest first.
- A run that a person removed comes back with *Load*, after some seconds.
