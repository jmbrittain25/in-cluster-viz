## The world: the hidden truth

`internal/hifi/world` moves about 2,000 entities of 25 classes over real terrain
in 22–37° E, 30–41° N. Sensors read it; the tracker never does. The names, call
signs and identity numbers are invented. The classes are generic.

### What is modelled

| Part | Model | Source |
|---|---|---|
| Heights | 30 arcsec grid, bilinear; flat at sites; lakes at their level | AWS Terrain Tiles |
| Water | 1/1200° mask (about 90 m); 5 m outline at ports | ESA WorldCover 2021 v200, CC BY 4.0 |
| Roads, towns | 17,428 road nodes, 108 towns | Natural Earth 1:10 m, public domain |
| Airfields | 26, with true runway ends; taxiways, stands and buildings are generated | OurAirports, public domain |
| Ports | 32, with quays laid along the real shoreline; stacks and sheds are generated | WorldCover |
| Ground sites | 26 depots, truck stops, camps and similar, placed by us beside roads | invented |
| Sea lanes | 630 routes: least-cost paths away from land, through the Suez Canal, Dardanelles and Bosporus | computed |
| Weather | travelling pressure waves plus smooth noise: wind, cloud, rain, sea state | our own; sea state follows the Beaufort/Douglas tables |

**Movement.** Each trip is a planned path. Curves have eased entries, so curvature
never jumps. Speed follows from the limits of the class:

- turning: `v² · curvature` ≤ the sideways limit (cars about 2.3 m/s², large ships below 0.1);
- bank of aircraft: `tan(bank) = v² · curvature / g`;
- roads: at most 17 % grade, with heavy vehicles slower uphill;
- aircraft fly through moving air, so speed over ground includes the wind;
- ships roll, pitch and heave with the sea state and crab against the wind.

**Behaviour.** Road traffic, airlines and fishing follow the local hour. Aircraft
book runways and stands; ships book berths or wait at anchor. Tracked vehicles
move in columns. Radar vehicles stop, set up, radiate and move on. The world runs
10–44 h before the start, so a run does not begin with everybody parked.

**Cross-domain.** The amphibious vehicle drives, goes down a beach, swims across
one of 14 inlets or lakes and drives on. The seaplane rolls down a ramp, taxies on
water, takes off, and lands on water or at an airfield. `State.Domain` changes
from second to second as they do so.

### Checks

`HOURS=72 go test -run Report -v .` steps all 2,002 entities second by second for
72 h. It tests the surface under each one every 30 s (17 million samples).

| What | Expected | Got |
|---|---|---|
| Position against velocity, per second | no teleports | ≤ 0.74 m; fighter in 5 g turns 3.8 m |
| Ships and swimmers on land | 0, give or take the mask | 1 sample (patrol boat, 50 m from water) |
| Vehicles on water, away from bridges | 0 | 77 samples, 71 of them on one İzmir road (see limits) |
| Aircraft below the ground | 0 | 0 |
| Speed of an airliner over ground | 230–300 m/s | at most 284 |
| Bank of airliner / fighter | about 25–30° / below 80° | 28.4° / 78.6° |
| Climb / descent of an airliner | below 15 m/s | 13.1 / 14.9 m/s |
| Fighter, sideways | below 6 g | 48.7 m/s² (5.0 g) |
| Same seed twice | identical | identical |
| Suez Canal | ships stay in it | they do (`TestCanal`) |
| Two entities in one slot | never | never (`TestSlots`) |
| `World.Step`, full scale | < 0.5 ms | 0.19 ms on average, planning included |
| `Visible` | cheap | 0.7 µs |

`docs/hifi/checks/world.py` repeats part of this in Python from dumped positions:
its own speeds agree with the class limits, and away from sites 0.007 % of ship
minutes and 0.04 % of vehicle minutes are on the wrong side of the 90 m mask.

The audit found errors which are now fixed. Ships on legs of several hundred km
crossed small islands, because a constant course and a line straight in degrees
differ by kilometres; long legs now have points every 50 km. Large ships turned
too wide just outside three ports.

### Plots

![Tracks](../plots/world/tracks.png)
Tracks of 24 h: ships stay off land, vehicles on roads, and canal traffic in the canal.

![Sites](../plots/world/sites.png)
Two ports, two airfields and a truck stop at 09:00 UTC: ships lie at quays, aircraft on stands.

![Histories](../plots/world/histories.png)
Speed, height and bank or pitch of single trips. Colour is the domain; both cross-domain classes change it smoothly.

![Activity](../plots/world/activity.png)
Share moving by hour: 4 % of cars at night and 25–38 % by day; airlines stop at night; merchant ships do not.

![Weather](../plots/world/weather.png)
Cloud, wind and rain at three hours; sea state follows wind.

![Limits](../plots/world/limits.png)
Speed from positions alone, and accelerations, for each class.

### Known limits

- Natural Earth roads are coarse. One in İzmir runs up to 600 m out over the gulf.
- Where the grade limit meets mountains, roads run up to 200 m below the surface,
  as in a tunnel. Line-of-sight tests hide those vehicles.
- At Heraklion the outer taxiway lies 14 m above the terrain model, near the shore.
- There are few roads, so traffic is denser on them than in life and absent on side
  streets. Vehicles do not queue, overtake or avoid each other; nor do ships and
  aircraft, apart from bookings of runways, berths and stands.
- Air routes are nearly direct, without airways or holding patterns.
- The share moving is higher than in life: a parked fleet teaches a tracker little.
- Weather is plausible, not a forecast. It is one storm-prone winter pattern, with
  rain over a larger area than usual.
- Layouts other than runways and shorelines are ours.
- Some merchant ships (6–10 %) are outside the region at any time, in phase `away`.
