# Self reports and image classification

Code: `internal/hifi/selfreport`, `internal/hifi/classify`. Checks: `docs/hifi/checks/reports.py`.

## Self reports: what is modelled

| | AIS (ships) | ADS-B (aircraft) | FLEET (trucks, buses) |
|---|---|---|---|
| Messages | class A every 2 to 10 s by speed and turn, 3 min at rest; class B every 30 s / 3 min (ITU-R M.1371-5, annex 1, tables 1 and 2) | 2 a second in the air (DO-260B); off when parked | on the provider's clock |
| Steps | 1/10,000 minute, 0.1 kn, 0.1°, heading 1° or none | CPR 17 bits: 5 m in the air, 1.3 m on the ground; whole knots east and north; 64 ft/min; 25 ft | 1e-5°, km/h, 1° |
| GNSS error, each axis | 2 to 4 m, 70 % of the variance slow (15 min) | the same | 1.4 times that |
| Other errors | time to a UTC second (± 0.5 s times speed) | timing 0.1 s: about 24 m along track at cruise | |
| Heard by | stations at ports (radio horizon, 4.12 km·√m), satellites | stations at airfields (line of sight, 350 km), satellites | mobile network with outages |

- **Position is the middle of the ship.** The transmitter sends its antenna's place; the provider moves it by the
  entered dimensions (whole metres) and the heading. Without a compass at rest it cannot, and the covariance grows.
- **Height of aircraft.** 88 % send GNSS height (`altitude_source: geometric`). The rest have pressure altitude only,
  off by pressure (8.3 m/hPa) and temperature (4 % for 10 K): the variance is stated, but all aircraft are off together.
- **Status of ships** is set by hand: 88 % within minutes of a change, 12 % hours late.
- **Satellites** (6 at 590 km, store and forward). Ships agree on time slots only with those they hear, so in a view
  5,000 km wide messages collide. One is clear with probability exp(-(1+s)·R/(75·G)): R messages a second in view,
  75 slots a second on two channels, overlap 1+s = 1.3, and G = 2.5 for a receiver that separates some collisions.
  The form follows Eriksen et al., Acta Astronautica 58 (2006) and ITU-R M.2084; G is our choice. Some 15,000
  ships around the region are a rough table of crowds (our estimate, not data).
- **Thinning.** After a delivery a channel pauses (ship 10 min, at rest 40; aircraft 5; vehicle 8, at rest 60).
  The next message heard becomes the next file.
- **Delay.** Satellites wait for one of three ground stations; one contact in ten fails and costs an orbit. Providers
  hand over in batches of 10 or 15 minutes. Lines to stations fail now and then; then hours arrive at once.
- **Who reports** is drawn by class and persona (`selfreport.PolicyOf`, and `self_reports` in `truth/entities.json`).
  Merchant ships and airliners nearly always, fishing boats 35 % always and 45 % sometimes, military almost never, cars never.
  "Sometimes" means off for hours; some also go silent while fishing or in certain sea areas. The shares are judgement.

## Classification: what is modelled

No pixels are read. For each true object of an image the detector's result is drawn, then the classifier reasons from
the noisy measurements alone.

- **Found or not:** Johnson's curve P = r^E/(1+r^E), r = N/N50, E = 2.7 + 0.7 r, with N cycles over √(length·width);
  N50 = 0.75 optical, 1.1 SAR (the latter ours). Times factors for contrast, hidden share, crowding and smear.
- **Measured:** length and width to 0.45 of a resolved pixel (SAR 0.8, and 0.7 too long from bright echoes), heading to a
  few degrees with rare 90° errors, six shape traits whose noise falls with pixels on target. Odd members of a class
  stay odd in every image, so repeated looks are not independent.
- **Class:** Bayes' rule over all 26 classes from size, shape and how common a class is at ports, airfields and ground sites.
- **Confidence:** a logistic curve of the detector's score, fitted as in Platt scaling.
- **Place:** the image's shift, the centre's noise, 3 m of terrain error, lean of tall things taken back for the guessed
  height; in SAR for ships also 0.12 m/s of rocking times R/V.
- **False alarms** from clutter (1.2 %) and background (0.12 per km² optical, twice that in SAR).
  About 1 % duplicates and 1.5 % splits of large things, noted in `truth/links`.

## Checks

Self reports: 12 h of files of the whole simulator with few images. Classification: 72 h of the imagery system's real
shots, without drawing the images. Truth between two minutes is a cubic; reports during turns are left out.

| Check | Expected | Got |
|---|---|---|
| self reports per second | 0.5 to 1 | 0.85 |
| ADS-B: mean squared horizontal error over stated (5680 reports) | 2.00 | 2.03 |
| ADS-B: inside the stated 95 % ellipse | 95 % | 94.8 % |
| AIS: mean squared horizontal error over stated (13103 reports) | 2.00 | 2.12 |
| AIS: inside the stated 95 % ellipse | 95 % | 95.8 % |
| FLEET: mean squared horizontal error over stated (4204 reports) | 2.00 | 2.03 |
| FLEET: inside the stated 95 % ellipse | 95 % | 95.3 % |
| height, barometric: rms error / rms stated | 1 | 58.3 m / 119.2 m |
| height, fleet: rms error / rms stated | 1 | 7.3 m / 7.3 m |
| height, geometric: rms error / rms stated | 1 | 6.4 m / 5.7 m |
| height, on ground: rms error / rms stated | 1 | 2.9 m / 3.0 m |
| AIS latitudes on the 1/10,000 minute grid | all | 100.0 % |
| AIS speeds in whole tenths of a knot | all | 100.0 % |
| ADS-B latitudes on the even or odd CPR grid | all | 100.0 % |
| AIS class A status out of date | a few % | 4.9 % |
| delay by station: median, 95 %, longest | minutes to hours | 8, 14, 161 min |
| delay by satellite: median, 95 %, longest | minutes to hours | 34, 99, 104 min |
| delay by fleet: median, 95 %, longest | minutes to hours | 7, 17, 150 min |
| time between reports, AIS: median | several minutes | 10.9 min |
| time between reports, ADS-B: median | several minutes | 4.6 min |
| time between reports, FLEET: median | several minutes | 8.5 min |
| entities that never report but did | 0 | 0 |
| entities that always report and were heard | most | 745 of 748 |
| satellite passes (38): ships heard minus expected, in standard deviations | 0 ± 1 | 0.04 ± 0.69 |
| classification files: duplicate, false_alarm, found, split | few duplicates and splits | 13, 188, 1594, 8 |
| images with files; false alarms in each | some | 222; 0.85 |
| first guess: mean probability / share right | equal | 0.923 / 0.919 |
| confidence: mean / share of real objects | equal | 0.897 / 0.896 |
| files with confidence 0.7 to 0.9 (270) | 0.82 real | 0.80 real |
| position of things at rest: mean squared error over stated (1560) | 2.00 | 1.83 |
| position of moving things (34): outside the stated 95 % ellipse | many: SAR displaces them | 50 % |
| optical: unhidden objects found / model | equal | 0.979 / 0.982 |
| sar: unhidden objects found / model | equal | 0.901 / 0.898 |
| class probability: expected calibration error | < 0.05 | 0.016 |
| confidence: expected calibration error | < 0.05 | 0.016 |
| length error of things under 100 m, optical: median, half-width of 68 % | SAR longer | -0.06 m, 0.47 m |
| length error of things under 100 m, sar: median, half-width of 68 % | SAR longer | +0.62 m, 0.73 m |

The fit of confidence and of how common classes are used the world of seed 1, and so did these checks. In a world not
used for the fit (seed 3, 621 files): confidence 0.900 said, 0.900 real; first guess 0.925 said, 0.942 right.

## Plots

![](../plots/reports/1-report-errors.png)
Left: squared errors follow the theoretical curve. Middle: reports of a moored ship on the AIS grid. Right: pressure altitude is biased.

![](../plots/reports/2-delay-and-interval.png)
Stations and fleets take minutes; satellites half an hour or up to two, by the way of the orbit to its ground station.

![](../plots/reports/3-policy.png)
Shares by class as drawn in this run.

![](../plots/reports/4-gaps.png)
Ships that report sometimes fall silent for hours.

![](../plots/reports/5-reception.png)
Reception falls with ships in view; every pass heard about as many ships as the formula expects.

![](../plots/reports/6-detection.png)
Small things are missed in SAR. With half-metre images nothing is small enough to test the steep part of the curve.

![](../plots/reports/7-confusion.png)
Mix-ups lie between classes alike in size and shape; most pickups are taken for cars, which are far more common.

![](../plots/reports/8-reliability.png)
Probabilities and confidence are honest; SAR lengths are too long.

## Known limits

- **Moving things in SAR** lie off by up to kilometres and their files do not say so, as with real classifiers.
- **Ships are told apart almost without error**: they span hundreds of pixels. A real classifier would do worse on
  unusual ships; ours knows the size and shape of all classes.
- The reception check uses the model's own formula for what it expects: it proves the code, not the physics.
- Shape traits and their noise are invented. Pressure altitude errors (58 m rms) were below the stated 119 m, for the
  weather of that half day was close to the standard one.
- No jamming or false positions, though both are common in that region: the task asked for truthful reports.
- Added to the contract: `pressure_altitude_m` and `altitude_source` in reports.
