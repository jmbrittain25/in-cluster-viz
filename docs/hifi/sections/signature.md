# Radar signatures: RCS and range profiles

`internal/hifi/signature` holds one three-dimensional model of scattering
centres for each of the 26 classes, with 100 (fast boat) to about 1,600 parts
(container ship). RCS, range profiles and the scatterers for SAR images all come
from the same coherent sum

    E(f) = Σ √σᵢ · exp(j(φᵢ + 4πf/c · u·rᵢ)),   RCS = mean over the band of |E|²

with u the direction to the radar. The sizes are those of the class; the
proportions are common ones for the kind, not those of any real model.

## Parts and formulas

| Part | Used for | Peak RCS | Pattern |
|---|---|---|---|
| Plate | hulls, trucks, containers, wings | 4πA²/λ² | sinc², or a wider lobe when dented |
| Dihedral | wall on road, sea or deck; fin on tail plane | 8πa²b²/λ² | narrow along the edge, wide in elevation |
| Trihedral | deck fittings, brackets, frames | 4πl⁴/3λ² | Siegel's formula, about 40° wide |
| Cylinder, cone | bodies, leading edges, pipes, masts, guns | 2πrL²/λ | flash across the axis |
| Ellipsoid | noses, floats | πa²b²c²/(Σa²u²)² | the bright point moves over the surface |
| Edge | trailing edges, booms, rails, blades | L²/π | flash across the edge, depends on polarisation |
| Cavity | inlets, nozzles, cockpits, holds, wheel wells | 4A · share returned | cos³, with echoes from several depths |
| Detail | brackets, rails, lamps, lashings | drawn at random | about half of all directions |

Formulas: Knott, Shaeffer and Tuley, *Radar Cross Section*; Ruck et al., *Radar
Cross Section Handbook*. Real plates are not flat to λ/10, so a spread of slopes
(0.01 to 0.16 radians) widens and lowers each lobe while keeping its power. The
limit is A/(2·s₁·s₂), geometric optics for a rough surface.
Corners lose strength when their faces are out of square.

- **Hiding.** A part shows only on its own side, and solid blocks (hull, stacks,
  body, wings) hide what is behind them. Rays are traced once for 528 directions.
- **Ground and sea.** Vehicles and hulls make a corner with what they stand on.
  Its strength uses Fresnel reflection of dry asphalt (ε = 5) or sea water
  (53-38j). Road roughness is 2 mm. Slopes of waves spread the ship's corner.
- **One entity.** `variant` picks one of six layouts of the class (stacks, cranes,
  wheelhouse, fittings), scales each dimension by up to 2%, and gives every part
  its own phase and strength. The same entity at the same aspect gives the same profile.
- **Polarisation.** HV comes from corners that are turned, thin edges and a share
  for each kind of part (0.3% for plates, 15% for details).

## Range profile

The profile is the Fourier transform of the windowed band, with 1.5 bins for each
cell of c/2B. A lone point of σ m² in the middle of a bin peaks at σ. The sum of the
bins is `Spread` times the RCS averaged over the band with the squared window as weight.
For `rect` that average is what `RCS` returns.
Points are gridded with a Kaiser-Bessel kernel before the FFT, which is within
0.1% of the peak of the plain sum.

`Measure` (RCS and profile together, 150 MHz) takes 5-10 µs for a car, 14-20 µs
for an airliner, 70-100 µs for a tanker and 75-185 µs for a container ship, the range
being how busy the shared machine was, with one allocation. All layouts together take about 24 MB and are built on first use
(20 to 150 ms each).

## Checks

`docs/hifi/checks/signature.py` works these out in Python from dumped numbers.

| Check | Expected | Got |
|---|---|---|
| RCS from the scatterers, plain sum, 32 looks | same | within 0.003 dB |
| Profile from the scatterers, 4 windows | same | within 6e-4 of the peak |
| Sum of profile / `Spread` / RCS, rect | just under 1 (far sidelobes are cut) | 0.984 to 1.000 |
| Ideal plate, sphere, cylinder, dihedral, trihedral, edge | textbook peaks | within 0.1 dB (Go test) |
| Width at half power, rect / Hann / Hamming / Taylor | 0.886 / 1.44 / 1.30 / 1.19 cells | within 0.02 (Go test) |
| HV below HH, medians | about 10 dB [1] | 8 to 10 dB |
| Speckle of a bulk carrier over 2° | exponential, deviation/mean 1 | 0.96, distributions at most 0.016 apart |
| Correlation: same entity 0.1° on / same class / other class | falling | 0.97 / 0.91 / 0.52 |
| Class from one noisy profile, 26 classes, unseen entities | chance is 4% | 71% |
| Growth of merchant ships' RCS, 5 to 17 GHz | f⁰ to f⁰·⁵ | f⁰·⁰⁵ to f⁰·¹¹ |
| Ships: mean RCS against 1 m² a ton [2] | within 3 dB | -1.5 to **+5.3 dB: patrol boat and fast boat are too high** |

**RCS levels are calibrated, not predicted.** How many small fittings a class has
cannot be known from its shape. One factor for each class (`fits`) scales the
details and random corners so that the median lands where the grey bars are. That the medians
fit is therefore no proof. What the geometry does give by itself is the shape: the
flashes, the ranges, the widths and the spread.

![RCS levels](../plots/signature/levels.png)
Medians and 10% to 90% bands. Grey: vehicles [1], aircraft [3] ±3 dB, ships [2] for a
typical displacement of the size, ×0.5 to ×2. The bars for the business jet, helicopter and
drone are the goals set for this work, not sources; the turboprop, transport and
seaplane borrow the values of airliners of like size.

![Polar plots](../plots/signature/polar.png)
RCS against aspect: broadside flashes, leading edges of swept wings, trucks as crosses.

![Waterfalls](../plots/signature/waterfalls.png)
Each scatterer draws a sine wave as the target turns, inside the box of the class.
Ends stop short where a ship tapers or its own cargo hides them.

![Profiles](../plots/signature/profiles.png)
The Go result and the plain sum in Python lie on each other, sidelobes included.

![Confusion matrix](../plots/signature/confusion.png)
Large ships and aircraft are told apart by shape alone. Vehicles of 7 to 12 m and
small boats are not, at 0.75 m resolution: a tracker should use speed and place too.

![Fluctuation](../plots/signature/fluctuation.png)
Left: RCS over its local mean against the exponential law. Right: how alike profiles are.

![Layouts](../plots/signature/layouts.png)
Where the parts are, coloured by their best RCS over all directions.

## Known limits

- Mean power of aircraft is 6 to 11 dB above the textbook value because of the broadside
  flash of the body; the median fits. Textbooks give one number for all aspects.
- No creeping waves, no multiple bounces beyond corners, no true Bragg lines of corrugated walls.
- Propellers, rotors and fans stand still: no blade flash or Doppler lines.
- Skolnik's formula for ships at grazing angles (52 √f D^1.5, 63 dBsm for 50,000 tons)
  is not reproduced: large merchant ships are 16 to 19 dB lower here, as looks from space are well above grazing.
- The amphibious vehicle keeps a road as its floor when afloat, and is not sunk in the water.
- Shadows are worked out down to 30° below the deck plane; lower looks use that row.
- The classifier test uses templates from this same model: it shows that classes
  differ, not how a real classifier would do.

Sources: [1] Raynal et al. 2011, "Radar Cross Section Statistics of Ground Vehicles at
Ku-band", Sandia (osti.gov/servlets/purl/1140880), which also has X-band sets. [2] Skolnik's
rule as quoted by Stove et al. (discovery.ucl.ac.uk/id/eprint/10068617). [3] Skolnik 1980,
*Introduction to Radar Systems*, p. 44, as listed at copradar.com.
