# MTI radar

`internal/hifi/mti` flies 32 satellites with an X-band array each, plans their
dwells, and turns what they would detect into one file per detection. The radar is
an imagined one with round numbers of our own choice, not a model of a real system.

## Satellites and radar

| | Value |
|---|---|
| Orbits | Walker 32/8/3, 1,000 km, 50° |
| Field of regard | grazing 6 to 70° (a hole below), squint up to 67° from broadside at the target |
| Array | 16 m along track by 4 m, faces the Earth, 9.8 GHz, efficiency 0.65 |
| Power | 15 kW average; noise figure 2.5 dB, other losses 4 dB; scan loss cos^1.25 each way |
| Search cell | 0.25° (28 km); transmit beam widened to fill it, receive beams formed side by side |

| Mode | Intervals | Bandwidth | Bin | Detection cell | Revisit goal |
|---|---|---|---|---|---|
| ground | 3 × 50 ms | 600 MHz | 0.17 m | 6 m | 240 s |
| maritime | 3 × 60 ms | 150 MHz | 0.67 m | 30 m | 400 s |
| air | 3 × 30 ms | 300 MHz | 0.33 m | 10 m | 120 s |

Each satellite always takes the most overdue cell, weighted by how well it can see
it. A look from so far away that it is weak counts only in part. Cells with a port,
airfield or ground site are due 1.5 times as often. All of this is in `Config`.

## How a detection comes about

1. **Energy.** SNR = P·T·Gt·Ar·σ / ((4π)²·R⁴·k·T₀·F·L), with loss off the beam's
   middle, clear air, and rain from the world's weather (ITU-R P.838-3). σ comes
   from the signature model at the true aspect. Terrain may hide the target.
2. **Clutter.** Land: constant gamma, -15 dB (flat) to -5 dB (mountains). Sea: the
   NRL model (Gregers-Hansen and Mital 2012, NRL/MR/5310--12-9346). Clutter at the
   target's Doppler shift comes from an angle off by v/V. The best space-time filter
   leaves 1 - w·g² of the signal (Ward 1994, MIT-LL TR-1015), g = sinc(πLv/Vλ),
   w = c/(1+c). Channel mismatch (-35 dB) and the clutter's own motion leave a
   residue. Three PRFs (4.7, 5.3, 6.1 kHz) spread the blind speeds.
3. **Decision.** Power summed over 72, 90 or 60 looks against a threshold for
   Pfa = 2·10⁻¹⁰ in a cell. Then gates on measured speed, and on elevation, which
   tells aircraft from the ground.
4. **Merging.** Targets that touch in range, differ by less than one Doppler bin
   and share a receive beam become one detection with their profiles added.
5. **Errors.** Cramér-Rao bounds of the array and the interval from the SNR. Near
   the clutter notch the angle gets much worse, and taking out the radar's own motion
   turns that into range rate error. Per dwell there are errors of orbit (3 m an axis),
   range (2 m), pointing (8 and 60 µrad) and gain (0.7 dB).
6. **Place.** Ground and sea: range and angle meet the terrain. Air: range, angle,
   and elevation, which is good to about a kilometre. The covariance follows from the
   same geometry, plus the unevenness of terrain and the part of a target seen.
7. **Profile.** The signature's profile plus complex noise at the level of the SNR
   budget, averaged over three intervals, 128 to 512 bins. RCS is read from the noisy
   profile. `ref_bin` is the middle of what stands out, and lies at `range_m`.
8. **Also emitted.** Noise false alarms, sea spikes from sea state 4 on, and parts
   that turn: helicopter hubs, and the antenna of a radar truck on station. Files
   do not say which is which; `truth/links` notes `false_alarm`, `sea_spike` and
   `rotating_part`.

## Checks

From a run of 4 h starting 05:00 UTC (72,780 files), and a dump of 1.5 h with every
dwell and chance. `docs/hifi/checks/mti.py` says how to repeat them; it joins files
with `truth/links` and `truth/states` and has its own geometry, orbits and theory.

| Check | Expected | Got |
|---|---|---|
| Within the 95% error ellipsoid: ground, maritime, air | 0.95 | 0.947, 0.963, 0.963 |
| Median NEES | 2.37 | 2.02, 1.88, 2.03 |
| Mean NEES inside the 99.9% ellipsoid | 2.98 | 2.70, 2.53, 2.65 |
| Beyond the 99.9% ellipsoid | 0.001 | 0.007, 0.002, 0.002 |
| Range rate error over sigma, rms | 1 | 0.97, 1.00, 1.02 |
| Range error over sigma, rms | 1 | 1.05, 0.72, 0.89 |
| Horizontal miss, median (95%) | | 90 (498), 39 (234), 213 (782) m |
| Aircraft detected, against the sum of Marcum's Pd | 2,468 | 2,469 |
| Detections of things that stand (turning parts aside) | 0 | 0 |
| Files a second; in 72 h | about 5; 1 to 1.5 million | 5.1 (busiest 49); 1.3 million |
| Time between detections on the move, median (90%) | minutes | 2.1 (6.1), 0.7 (6.4), 2.0 (6.9) min |
| Latency, median (2.5 to 97.5%) | 2 to 8 s | 3.9 (2.0 to 8.7), at most 30 s |
| File size, mean (95%) | 2 to 4 kB | 1.7 (2.6) kB |
| A place is in view, own orbit model | most of the time | 96.7%; worst place 90%; longest gap 8 min |
| False alarms; sea spikes; turning parts; merged | few | 5.2%; 0.05%; 0.22%; 0.06% |

The dump tells the turning parts apart: 41 from radar trucks and 3 from helicopters.
Its 28 merged files hold up to 6 vehicles, mostly convoys of tracked ones.

![](../plots/mti/errors.png)
Errors follow the stated covariance. Position is a little on the safe side.

![](../plots/mti/detection.png)
The clutter notch below about 2 m/s, the fall with distance, and the detector on Marcum's curve. Vehicles level off at 0.97 because the elevation gate loses 2%.

![](../plots/mti/rcs_aspect.png)
RCS in the files follows the signature over aspect, with flashes at nose, side and tail.

![](../plots/mti/profiles.png)
Profiles against the true outline. The shift of some metres is the range error of the dwell.

![](../plots/mti/rates.png)
Rate, revisit and latency. Ships at sea are often seen twice within seconds, by dwells that overlap.

![](../plots/mti/coverage.png)
Coverage over a day, from the published orbits.

![](../plots/mti/dwells.png)
One minute of dwells. Footprints stretch at low grazing angles.

## Known limits

- Position errors are slightly overstated, most for ships, whose seen middle is
  given a wide margin in range. In mountains and at steep coasts 0.7% of ground
  detections lie outside the 99.9% ellipsoid: the terrain there is not a plane.
- The covariance of a merged detection does not grow for being merged.
- About 0.2% of files are low aircraft of small range rate that a ground or
  maritime dwell puts on the surface below, far outside their covariance. Real
  radars do this too.
- Small slow boats and drones (about 0 dBsm) are seldom detected. Many aircraft
  are lost beyond 2,000 km: Pd is one half at about 2,100 km.
- At high SNR a vehicle or aircraft shows only about half of its length above the
  noise, a ship 82%. Do not read length from a single look.
- Range and Doppler ambiguities count as resolved. There are no range walk, rain
  echoes, jamming or wind turbines.
- The world gives lakes in the mountains a height of 0 m, so places at their
  shores can be wrong.
- The NEES of the run uses only minutes of nearly even motion, because the truth is
  saved once a minute. The dump, with exact truth for all, gives 0.953, 0.963 and
  0.965 within 95%.
