# Independent audit of a full run

**Later runs.** This page describes the first run. A second run (commit bd1289d and before) failed 3 of 63 checks:
aircraft ellipses again (p95 15.3), and two new ones. With the longer profiles of finding 3, ships in the ground mode were
seen in pieces, and the middle of one piece was reported as the ship: range errors of 3.1 stated deviations. And
one tanker that began outside the region was written to the truth as parked at 30 W on the equator. Both are fixed, with tests that
failed before. A third run of the delivered code (e0be35e, seed 1, 72 h) passes 62 of 63. What remains is finding 4:
p95 13.4 for emitters aloft, where 6.0 is right. The plots are of the third run.

Subject: `runs/full`, 72 h, seed 1, 1.55 million links from files to entities, made by commit 0c10474.
Method: `docs/hifi/checks/audit.py` (with `auditlib.py`) reads the files as a tracker would and compares them with
`truth/`. WGS84, SGP4 (`sgp4` package), sun position and statistics are its own; no simulator code is used. 37 s from
disk; `s3://viz/runs/<name>` also works, with one detection in ten. True positions between the minutes are a cubic
through position and velocity; error statistics use only minutes of steady motion.

**Verdict: the data are sound and consistent with truth in all five feeds.** Of 63 checks 5 failed in the run. They
are four faults, all changed in this branch (commits after 0c10474); **the run itself still has them**.

| Claim | Expected | Found in the run | Verdict |
|---|---|---|---|
| Names, folders, times, finite numbers, covariances positive | no fault | none in 16,154 files | holds |
| Files do not tell the entity | ID order and addresses random | number rises with ID in 99.8 % of MTI pairs of one dwell, 99.9 % of signals; fleet addresses rise always | **failed, fixed** |
| Delay MTI, p50 / p99 / max | seconds | 3.9 / 17 / 30 s | holds |
| Delay signals | minutes to hours | 67 min / 5.2 h / 9.8 h | holds |
| Delay self reports | minutes to hours | 8 min / 3.1 h / 9.0 h | holds |
| Delay imagery | hours to days | 8.2 h / 57 h / 60 h | holds |
| Classification after its image, p5 / 50 / 95 | minutes | 2.8 / 7.3 / 19.5 min | holds |
| MTI position NEES p95, ground / sea / air | 7.8 | 8.2 / 7.6 / 7.4 | holds |
| MTI range rate error over sigma | 1.0 | 0.99 / 1.00 / 1.04 | holds |
| MTI range error over sigma: bias, spread | 0, 1 | sea -0.43, 0.33; ground -0.36, 0.86; air -0.28, 0.75 | cautious, see 5 |
| Range, bearing, grazing agree with the platform | rounding | 0.11 m, 0.005°, 0.005° | holds |
| Platform on its orbit in `in/orbits` | few metres | 4.6 m median, 13.7 m worst | holds |
| Nothing at rest detected | 0 | 0 of 22,070 (turning antennas are marked in truth) | holds |
| HRR extent over projected size, ships | 0.7 to 1 | 0.75 / 0.84 / 0.93 (p10, 50, 90); rank correlation 0.97 | holds |
| The same in the ground mode, ships seen over 100 m | alike | cut at 85 m for a median of 179 m (n 543) | **failed, fixed** |
| RCS broadside over 45°: container ship, lorry, fishing boat | several dB | +4.8, +5.3, +8.1 dB | holds |
| HRR likeness: same aspect / other aspect / other class | high, low, low | 0.78 / 0.36 / 0.35 | holds |
| Emitter within the stated region | > 0.98 | 0.993 | holds |
| Bearing error over sigma | 1.0 | 1.00 (n 5,034) | holds |
| Location ellipse NEES p95, surface | 6.0 | 5.2 | holds |
| Location ellipse NEES p95, aloft | 6.0 | 17.2 | **failed, better** |
| Fingerprint: radar truck frequency within one / between | small / large | 0.014 / 116 MHz | holds |
| Self reports NEES p95: ADS-B, AIS, FLEET | 6.0 | 6.0, 5.7, 5.8 | holds |
| Reports per entity: never / sometimes / always | 0 / some / more | 0 / 142 / 276 | holds |
| Image corners, pixel size, sun | exact | same as the geo tags; 0.02 %; 0.01° | holds |
| Classified place, heading, length | few m, few °, 1 | 3.2 m, 1.7°, 1.02 (medians) | holds |
| First class right against stated probability | equal | 0.92 against 0.93 | holds |
| Confidence against share that is real | equal | 0.90 against 0.90 | holds |
| Ships on water, vehicles on land (Natural Earth, first 7 h) | few km | no vehicle over 3 km out; ships over 3 km inland seen in the Suez Canal or at a port | holds |

## Findings by severity

1. **Order gave the entity away (high, fixed).** Within a dwell detections were numbered in the order of the entity
   list, false alarms last. The list is sorted by class, so IDs carried class. Now shuffled in `mti` and `sigint`.
2. **Identities were counters (high, fixed).** Fleet device number was `350…0 + 7919·n`, plate was `n`, aircraft and
   ship addresses came from `n` too. Now random and unique. Ships of the same seed therefore differ from earlier runs.
3. **HRR cut at 85 m in the ground mode (medium, fixed).** 512 bins of 0.17 m do not hold a ship near the shore: length
   and RCS came out too small with nothing to show it. Now up to 2,048 bins. Trackers reading old runs should take
   a ground-mode length of 80 m or more as a lower limit.
4. **Ellipses of fast aircraft were too small (medium, improved, open).** The locator assumed 8.5 km and 145 m/s (one sigma
   about zero). With 11 km and 220 m/s a 4 h test gives p95 11.6 instead of 15.2 for those above 100 m/s; ideal
   is 6. The rest is probably curvature (not proven). Suggested: solve from a prior around 9 km for airborne kinds, or sample.
5. **Range errors are not independent (low, open).** For ships the stated sigma (18 m for a tanker) covers not knowing where
   on the hull the echo lies. The error is the same from look to look: about -8 m. Averaging many looks will not remove it.
6. **Boats in fields, lorries at sea (low, fixed).** False alarms of the classifier ignored the coast and so were easy to
   tell. Findings over 150 m on the wrong side are now dropped.
7. **Satellites jump at new elements (low, open).** Every 6 h each orbit is renewed and the satellite moves some 160 m at once.
   Files and elements agree before and after.
8. **False alarms look different in HRR (low, open).** Peak 6.6 dB over noise against 10 to 12 dB for weak true ones, and
   `ref_bin` ends in .5 in 14 % against 47 %. The first is physics, the second a small tell.

## Images, looked at

About a dozen optical and SAR images of ports, airfields and ground sites. Shadows fall away from the sun by the stated azimuth, and
away from the radar in SAR; tall things lean towards the radar; clouds have shadows; a boat moving at 2.6 m/s stands
about 100 m beside its true place in SAR, as theory asks. A 304 m container ship measures 308 m in pixels. Boxes sit on the objects.
Weak points: towns are blocks on a grid, and water in optical images is one uniform texture.

![](../plots/audit/imagery.png)
Boxes, true places and shadow directions. The green ring is at ground level, so tall objects lie beside it.

![](../plots/audit/follow.png)
Five entities through all feeds: self reports nearest to truth, then MTI, then signals.

![](../plots/audit/mti_errors.png)
Errors against stated covariance. Right: ships' range errors are narrower than stated and shifted (finding 5).

![](../plots/audit/shape.png)
Left: profiles grow with the size seen. Right: RCS against aspect.

![](../plots/audit/latency.png)
Delays by feed.

![](../plots/audit/classifier.png)
Stated against true probability, with two standard errors.
