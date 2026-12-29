# Signals: emitters and the satellites that hear them

Package `internal/hifi/sigint`; one file per interception in `in/signals/`.

## What is modelled

**Emitters** (`emitters.go`, `use.go`). `EmittersOf(env, entity)` lists what an entity carries; `System` switches each on and off with what the entity does. Values are typical of the kind, from public sources, not of any real model.

| Kind (as in `emitter_types`) | Frequency | Pulses | Antenna and scan | Power |
|---|---|---|---|---|
| `marine_navigation_radar_x` / `_s` | 9375-9445 / 3050 MHz | 0.07, 0.3, 1 us at about 3000, 1500, 750 Hz by range scale; constant or jittered | 30 / 27 dBi, 1.1 / 1.9 by 22 / 25 deg, 22-42 rpm | 12-30 kW |
| `small_boat_radar` | 9410 MHz | 0.08-0.8 us, 540-2500 Hz | 25 dBi, 3.5 deg, 24-48 rpm | 2-6 kW |
| `naval_surveillance_radar` | 2.9-3.3 or 5.45-5.85 GHz | 1-25 us, 480-2600 Hz, stagger | cosec², 2-6 s | 30-100 kW |
| `tracking_radar` | 8.7-9.9 GHz | 4-9 kHz | 1.8 deg, stays on a target | 40 kW |
| `mobile_air_surveillance_radar` | 2.72-3.08 GHz | 12-90 us, 250-1000 Hz, stagger | cosec², 5-12 s | 80 kW |
| `airborne_weather_radar` | 9333-9375 MHz | 1.5-18 us, 380-1500 Hz | 3-6 deg pencil, sector of 60 or 90 deg either side | 0.15 or 10 kW |
| `airborne_pulse_doppler_radar` | 8.7-10.3 GHz | 9-18 or 110-220 kHz | 3.3 deg, sector | 8 kW |
| `transponder_1090` | 1090 MHz | 12-40 messages a second at random | all round | 70-500 W |
| `radar_altimeter` | 4.2-4.4 GHz | continuous, 130 MHz sweep | straight down | 0.1-1 W |
| `marine_vhf_voice`, `airband_voice`, `land_mobile_radio`, `tactical_vhf_radio` | 156, 118-137, 150/450, 30-88 MHz | bursts of 3.5-5 s | all round | 5-50 W |
| `l_band_satellite_terminal`, `asset_tracking_terminal` | 1626.5-1660.5 MHz | bursts | 11 / 0 dBi | 2-15 W |
| `ku_band_satellite_terminal`, `drone_datalink` | 14-14.5 GHz; 5.03-5.09 and 14.4-15.3 GHz | continuous | dishes; all round at C band | 6-25 W |

Sources: Skolnik, *Introduction to Radar Systems*; Stimson, *Introduction to Airborne Radar*; ITU-R M.1313 (marine radars), M.2059 (altimeters), M.1084 (marine VHF), S.580 (dish sidelobes); ICAO Annex 10; ARINC 708A; RTCA DO-362; public data sheets.

- **Fingerprint**: each has its own frequency, PRI (about 0.8% between sets of one make), scan rate and mode shifts, the same all run. Magnetrons also wander by some 0.1 MHz over 8 to 30 hours.
- **Use** by phase and owner: a ship's radar is on 97% of the time at sea, 60% at anchor and 3% at berth; radar trucks radiate only while halted, about 45% of that time in spells of half an hour or so; fighters 25%; military transponders 40%. Covert entities use everything a tenth as much, and 45% of them nothing. Cars have none, most trucks none.

**Satellites** (`config.go`), all below 700 km:

| Fleet | Number | Says | Antenna |
|---|---|---|---|
| SIGDET | 10 singles, 550 km, 53 deg | `detection`: heard within a spot | 15 dBi, spot of 18 deg half-angle, pointed anew at each dwell |
| SIGDF | 6 singles, 700 km, 63 deg | `bearing`: a line, 1 to 4 deg | 6 dBi, all it sees |
| SIGLOC | 3 clusters of 3, 580 km, 50 deg, about 170 km apart | `geolocation` | 7 dBi |
| SIGQUAD | 2 clusters of 4, 620 km, 60 deg | `geolocation` | 7 dBi |

**Hearing** (`link.go`). Each receiver goes through a plan of bands, 3 to 9 s each, a cycle of about a minute, so one emitter gives at most about one file a minute. For each emitter that is on, in the band, over the horizon (8 deg elevation) and not behind a mountain:
received power = ERP towards the satellite - 20 log10(4πdf/c) - 3 dB polarisation - gases + gain; noise = -174 dBm/Hz + 10 log10 B + 3.5 dB, or man-made noise (ITU-R P.372) at VHF. A pulse is found at 10 dB SNR. The turning beam's passes over the satellite are counted from its true phase; between them only sidelobes arrive, spread by 5 dB. A scan period is stated only after two passes (three for sector scans). A dwell can take 15 to 24 emitters apart; others are lost.

**Bearing**: interferometer error (1 deg, plus λ/(2πD√SNR)) and a boresight error of 0.5 deg that stays for a pass, over the sine of the angle from nadir.

**Position** (`locate.go`): real TDOA and FDOA are made from the true positions and velocities of satellites and emitter, noise is added (50-70 ns clock and orbit, ionosphere at VHF, Stein 1981 for the signal itself: `σt = 0.55/(B√(2BT·SNR))`, `σf` alike with T; clock 1-2·10⁻¹¹ of f), and a weighted least-squares solver (Ho and Chan 1997 derivatives) finds position *and* velocity. The covariance is (JᵀWJ)⁻¹. What is not known enters as a prior around zero height and speed: 30 m and 6 m/s for ship's kinds, 900 m and 7 m/s for vehicles, 11 km and 220 m/s for aircraft (airliners at cruise are the rule, not the tail), mixed by the guessed kind. An emitter's own speed matters: 10 m/s shifts the FDOA at X band by some 60 Hz, far more than the receivers' error. At least three receivers must hear it in its *sidelobes*, since a narrow beam reaches them one after another; otherwise the file is a `detection`.

**Kind** (`library.go`): Bayes over a library of 18 kinds with flat ranges of frequency, PRI, pulse width, bandwidth, scan. `sigint.Library` is public knowledge, with the platform (maritime, air, ground, any) of each kind; a tracker may use it.

**Errors on purpose**: 0.8% spurious files (`spurious` in the truth), 2% of pulse trains with PRI doubled or halved. The `note` in `truth/links` names the emitter behind each file.

**Delay** (`downlink.go`): files wait on board until the satellite passes one of seven stations (Svalbard, Fairbanks, Punta Arenas, Hartebeesthoek, Awarua, Dongara, Hawaii; 8 deg; 70% of passes are granted), then their turn, then processing: lognormal around 5, 8 or 15 min by level, 6% wait about an hour more.

## Checks

`docs/hifi/checks/sigint.py` reads the files of a run and compares them with its truth. The numbers are from a full
run of 72 h, seed 1.

| Check | Expected | Got |
|---|---|---|
| Files | | 114,160: 34% located, 34% with a bearing, 32% only heard |
| Bearing error over stated sigma, rms (38,649) | 1 | 1.02 |
| Located on the surface: within the 95% ellipse (27,435) | 95% | 97.1% |
| Located in flight: within the 95% ellipse (11,092) | 95% | 96.1%, but fast aircraft are worse: see the audit |
| Median error of a located emitter, surface and flying | hundreds of metres, more in flight | 343 m, 2.9 km |
| Delay, median (5 to 95%), longest | minutes to hours | bearing 62 (27 to 165) min; located 71 (38 to 231) min; 11.5 h |
| First guess of the kind right | most | 92.5%; 88.6% with a wrong pulse interval |
| Files collected while the emitter was off | 0 | 0 |
| Files from the 31 emitters that are always silent | 0 | 0 |
| Spurious files; wrong pulse interval | 0.8%; 2% of pulse trains | 0.8%; 1.6% of all files |
| Kinds never heard | altimeters, Ku-band terminals | the same: 0 of 281 and 0 of 237 |

## Plots

![](../plots/sigint/pass_map.png)
What one satellite with bearings and one cluster hear in ten minutes.

![](../plots/sigint/honest_errors.png)
Errors against the stated ellipses and bearings.

![](../plots/sigint/error_by_distance.png)
Position errors grow with distance as a separate calculation says, and a little less than stated.

![](../plots/sigint/parameters.png)
Measured frequency and pulse interval by kind.

![](../plots/sigint/guesses.png)
True kind against first guess, and stated against true probability.

![](../plots/sigint/delays.png)
Delay by how much a file tells.

![](../plots/sigint/who_is_heard.png)
Files by kind of emitter, how many are heard at all, and files a day by class and owner.

![](../plots/sigint/radar_trucks.png)
Radar vehicles radiate while they stand, and are heard only then.

## Limits and choices

- **Never heard**: radar altimeters (their upward lobe is some 40 dB too weak) and Ku-band terminals and links (dishes that point elsewhere). That is what the link budget says; they stay in the truth.
- X-band radars of ships and boats look much alike: a small boat's radar is always taken for a ship's first, with the boat's kind second. Probabilities stated between 0.3 and 0.6 are off by up to 0.2 for this reason; the high ones, three in four files, are right.
- The position solver starts at the truth: finding the right one of several solutions is taken as solved. All of a cluster's members are taken to downlink with the first.
- An emitter in flight that is taken for a ship's gets a small ellipse in the wrong place. Rare, real, and a trap for trackers.
- With the height unknown, a flying emitter's position is a long thin ellipsoid from the ground up: use the whole 3D covariance, not the map ellipse.
- Geometry is that of the start of a dwell; `collected` is that moment. Ionospheric bending, rain and multipath are left out. Fixed emitters, such as airport radars, do not exist in this world.
