# Imagery

Four cameras and four radars in sun-synchronous orbits photograph ports, airfields
and ground sites when a tasker tells them to. An image is a 16-bit GeoTIFF that
arrives hours to days later. Every pixel is computed from the true scene at the
moment of the image: the site's layout, the entities that stand or move there, the
sun, the weather and the place of the satellite.

## What is modelled

**Satellites** (`imagery.go`). All values can be changed in the settings.

| Plane | Satellites | Altitude | Local time | Pixel | Resolution | Angle from vertical at the target | Location error, CE90 |
|---|---|---|---|---|---|---|---|
| EO-A | 2 optical | 620 km | 10:30 | 0.5 m | 0.6 m | up to 38° | 3.6 m |
| EO-B | 2 optical | 500 km | 13:15 | 0.6 m | 0.7 m | up to 38° | 4.9 m |
| SAR-A | 2 radar | 515 km | 06:00 / 18:00 | 0.5 m | 0.8 m | 20° to 45° | 1.5 m |
| SAR-B | 2 radar | 560 km | 22:30 / 10:30 | 0.6 m | 1.0 m | 20° to 45° | 1.9 m |

These are typical of what commercial operators publish; none is a copy of a real one.
38° at the target is about 35° off nadir at the satellite.

**Tasking** (`plan.go`). Each site has a priority (1 is most urgent) and a wish for
how often it is seen; about a quarter of the sites have a time of 12 to 36 h with
more interest. Every 3 h, and at each sudden request, the tasker predicts all passes
of the next 27 h with SGP4, checks angles, daylight and a cloud forecast, and fills
the satellites' time in order of worth. Worth falls when another image of the place
is near in time. Time to settle and to turn between two targets is respected. The
forecast is the true cloud with an error that grows as the root of the lead time
(about 0.25 a day ahead). A plan that changes publishes a new version of the task, or
cancels it. The last 40 minutes before an image are fixed.

**Optical image** (`optical.go`, `expose.go`). The scene is a map of heights and
materials with cells of half a pixel. Shadows come from sweeping it away from the sun;
the lean of tall things from sweeping it away from the camera, which also shows the
walls that face it. Brightness is reflectance times sun and sky light, with slopes
shaded. Water has waves from the Phillips spectrum for the wind and sun glint after
Cox and Munk (1954). Clouds are a layer with its own shadow on the ground. Then come
haze, blur (contrast about 0.12 at the finest pattern pixels can hold), shot and read
noise, and 11-bit numbers. North is up.

**SAR image** (`sar.go`). Rows run along the flight path, columns away from the radar,
so the sensor is always beyond the top edge and shadows fall down. Each surface patch
the beam reaches adds its power at its own distance, which gives layover and shadow
without special rules. Backscatter by material is a round value within the X-band ranges of Ulaby
and Dobson (1989); water follows wind and incidence. Entities are the scattering
centres of the `signature` package at their true aspect, so an image, an RCS and an HRR
profile of one entity agree. Walls and the corners at their feet are bright points.
All pass through a Taylor-weighted response (35 dB), with fully developed speckle of
three looks and a noise floor of -21 dB. A moving target appears displaced along the
path by v_r·R/V (Raney 1971) and is smeared; its wake stays where it is.
Backscatter per area is (number / 250)².

**Delivery.** Ground station wait plus a log-normal queue that depends on priority:
median 8 h, one in ten under about 3 h, a tail to 60 h.

**For the classifier**, each image comes with the pixel at which each object appears
(with lean, layover and displacement), what share can be seen, and its contrast.
That goes only to the classifier of the simulator, never into the feed.

## Checks

`docs/hifi/checks/imagery.py` works everything out anew and reads the files with GDAL.

The world of seed 1 over 72 h, planned in full, with 7 images drawn and read back.

| Check | Expected | Got |
|---|---|---|
| Images | 150 to 300 in 3 days | 230 (79 optical, 151 SAR) in 3 days |
| Angle and bearing to the sensor, from positions | < 0.05° | 0.001°, 0.030° |
| Satellite position against its track | < 5 m | 0.02 m |
| Sun, against NOAA's formulas | < 0.05° | 0.027° |
| Incidence of SAR | 20° to 45° | 20.3° to 44.4° |
| Incidence of optical | up to 38° | 0.3° to 37.5° |
| Sun in optical images | above 12° | 22.4° to 34.5° |
| Images within the window of their task | all | 230 of 230 |
| Cancelled tasks that have an image | 0 | 0 |
| Versions count up from 1 | all | all |
| Shortest time between two images of a satellite | > 7 s (settle and dwell) | 9.0 s |
| Delay: 10 %, median, 99 % | about 3, 8 and 48 h | 3.1, 8.2, 58.6 h |
| Corners by GDAL against the description | < 0.01 m, EPSG:4326 | 7.9e-10 m |
| Size of a file | 4 to 12 MB | 6.9 to 10.3 MB |
| Shift of the image, measured from known outlines | within 1 m of the true one | 0.36 m typical, 6.58 m at worst |
| CE90 of all images | optical 3 to 5 m, SAR 1 to 2 m | 4.2 m, 1.8 m |
| Looks in even areas of SAR images (mean²/variance of power) | 3 (three looks) | 2.81, 2.99, 2.95 |

The shift is measured by matching outlines with edges in the 7 images. In 4 of them it agrees within 0.5 m. In the
other 3 it is off by 5 to 7 m. The likely reason is the match: where most edges run one way, as beside a runway, a shift
along them fits as well (see the plot). This was not settled for each image. The audit finds classified objects 3.2 m
from the truth in the median, which is what the location error allows.

Tests in Go (`go test ./internal/hifi/imagery/...`):

| Check | Expected | Allowed error |
|---|---|---|
| Place of a point 0 to 40 m high against the ray (camera) or distance (radar) | same | 0.1 m, 0.05 m |
| Shadow of a 20 m wall, sun at 35° | 28.6 m | 1 m |
| Length of a tanker measured in the pixels | as built | 3 m |
| Displacement of a boat at ±4 m/s | ±214 m | 4 m |
| Speckle of an even sea | 3 looks | 2.5 to 3.4 |
| Power of one point of 30 dBsm, summed over its response | 30 dBsm | 0.3 dB |
| Width of that response | 0.75 m | 0.12 m |
| Damaged files | an error, no crash | 3,000 tries |

## Plots

![](../plots/imagery/pair_port.png)
A port by camera and by radar. The arrow points to the sensor: the camera sees the walls on that side, and in the radar image tall things fall towards it.

![](../plots/imagery/pair_airfield.png)
An airfield by both.

![](../plots/imagery/pair_ground.png)
A ground site by both.

![](../plots/imagery/objects.png)
Entities cut out around the pixel the classifier is given. If those pixels were wrong, objects would not be centred.

![](../plots/imagery/geolocation.png)
Known outlines fall beside the edges in the image by just the location error that was put in.

![](../plots/imagery/cloud.png)
Clouds hide the ground, and their shadows lie away from the sun.

![](../plots/imagery/timeline.png)
Images are taken only in passes over the region; cameras only by day.

![](../plots/imagery/delay.png)
Delivery times, and the effect of priority.

## Limits and choices

- The ground of a site is flat. Hills do not lean, shade or cast radar shadows.
- Map projection is simplified to a plane in degrees: up to about 0.25 m error at the edges.
- Fields, orchards and small houses around sites are invented, the same in every image
  of a site. Coasts, runways and quays come from the world.
- Things held up in the air (crane arms, rotor blades, flying aircraft) throw their
  shadow on flat ground only. Aircraft above 1,500 m are left out.
- Speckle looks are independent draws, not parts of one aperture. Azimuth ambiguities are not modelled.
- A ship's sway does not blur its SAR image.
- Exposure is set so that the brightest roofs can saturate, as in real products.
- SAR files are stored without the TIFF predictor: speckle packs 15 to 19 % better so.
