# Feature-aided fusion beside a low-latency tracker

@@SUMMARY@@

![One truck, before and after](plots/example.png)

*A good case, picked to show what the fusion does; the averages are below.*

## The answer in short

**How to solve it.** Leave the tracker alone and put a second layer beside it with another
job. The tracker says *where things are now*, within seconds. The fusion says *who they are
and where they have been*, and may change its mind when late data comes in.

```mermaid
flowchart LR
  MTI[MTI detections<br>seconds] --> G[Flags<br>likely false alarms] -.-> T[Your tracker<br>unchanged]
  MTI --> T
  MTI --> F
  T -- tracks, with the IDs<br>of their detections --> F[Fusion<br>rounds of 5 minutes]
  L[Self reports, signals,<br>images: minutes to days] --> F
  F <--> M[(Entity memory<br>versions, can be undone)]
  F -. "feature scores<br>(optional)" .-> T
  M --> U[Map, analysts,<br>other programs]
  T --> U
```

Three decisions carry the rest:

1. **One currency for all evidence.** Each look, report, image or signal becomes the same
   thing: 189 numbers, the log likelihood for each of 27 classes at 7 sizes. They add up, in
   any order, whenever they arrive. Taking a wrong match back is a subtraction. "Are these
   two the same thing?" is one formula, whatever feeds are involved.
2. **Cut first, then join.** The tracker's tracks are cut wherever it had to guess: after a
   gap, or where a detection fits badly. What is left are pieces that are almost surely one
   thing each. The fusion decides which pieces, images and reports belong together, and it
   can decide again. It goes back to the detections and does not use the tracker's states,
   which would count the same measurement twice.
3. **Several answers stay open.** The search over matches is a random walk that visits good
   answers in proportion to how good they are ([MCMC data
   association](https://aima.eecs.berkeley.edu/~russell/papers/tr-mcmcda.pdf)). How often a
   match comes up is its probability, and it is stored with the match.

## Your questions

### Late data: forward and backward in time

A late file goes in at the time when it was *collected*. Its entity then gets a new answer
to "what belongs together" around that time, and its whole path is smoothed again, forward
and backward. Nothing is patched up afterwards: the path is always computed from all
detections, reports and images that the entity has now.

This is where fusion pays. For the present it can add little, because the late data is not
there yet. For the past it adds much:

![What is known now and later](plots/hindsight.png)

@@HINDSIGHT@@

### Uncertainty of matches over time

- Between two sightings, uncertainty grows as things of that domain really behave. Ten ways
  to spend a gap (go on straight, turn, stop, wander and so on) are weighed for each length
  of gap. The weights are learned. A truck that stopped for half an hour is no surprise.
- A match also has to beat the chance that something new turned up there, which is higher
  on a busy road than on an empty sea.
- Each match has a probability, and it goes into the record. @@CHANCES@@

![Stated and actual probabilities](plots/chances.png)

### Before the tracker

A small model looks at each detection alone: its strength, the shape of its range profile,
speed and terrain.

![Flags](plots/gate.png)

It flags, and leaves the decision to the tracker. **Do not use terrain alone as a gate.** Of
the detections of the ship search that lie on land, 97 % were real: trucks on the coast.
False alarms in the simulator are plain noise, so this result is on the easy side. Real
clutter (wind farms, waves, rain) will be harder.

### A measurement space for features

It is the 189 numbers above. For RCS and HRR, a library holds what each class looks like
from each side: the mean and spread of its RCS, and how its reflection is spread along the
line of sight, for 37 angles, 6 elevations and 3 bandwidths. Aspect comes from the direction
of travel. A track that heads an unknown way is compared at several angles.

Many looks from one side say little more than one; looks from *different* sides add up. So
size and class get clearer from pass to pass. @@CLASS@@

The tracker can use the same numbers: `Engine.Score` turns them into one log likelihood
ratio to add to its own score for a pair of track and detection. It knows more than the
tracker can, because reports, images and earlier passes are in it. @@HOOK@@

### The entity memory

One record for each entity, in versions: class and size with probabilities, the parts of
tracks that belong to it and how sure each is, name, address, emitters, images, the sides
that radar has seen, and the smoothed path. When two entities turn out to be one, one ends
with a pointer to the other. [README](README.md) lists the fields.

### Better with more data, and how to start

| What | Starts from | Gets better with | Needs truth? |
|---|---|---|---|
| What classes look like | physics: a model of reflections | entities that say what they are | no |
| How things move and pause | judgement, then a simulated day | tracks that a self report joins for certain | no |
| Weights of the evidence | a simulated day | the same | no |
| How special an emitter is | counted while running | every signal heard | no |
| Flags | a simulated day | detections in and out of long tracks | no |

**Self reports are the teacher.** AIS, ADS-B and fleet positions label radar detections for
free. This version already uses that for the library. To test it, the library was made wrong
on purpose (each class too bright or too dark by about 4 dB, and 16 % too long or short) and
was then taught by one simulated run of 4 hours:

![A wrong library recovers](plots/library.png)

@@LIBRARY@@

The other rows of the table are learned from the simulator's truth so far. The same code can
take labels from self reports. One trap is built in: **things that report are not like things
that don't.** So every result here is also given for silent entities, and classes that never
report keep what physics says, corrected only by the average error.

Learned networks come last, and only where they beat this. The first candidate is an
embedding of HRR profiles that replaces the library: it needs many labelled looks, and the
labels come from the running system.

## What it achieves

Two simulated days that nothing was learned from, 8 hours each. The baseline is this
repository's own tracker with MTI only and no features. "Identity F1" asks, over all
detections, how well one identity stands for one entity: 1 is perfect, and both broken and
mixed-up tracks cost.

![Steps](plots/steps.png)

@@STEPS@@

![Who gains](plots/groups.png)

@@TABLE@@

## What to know before you rely on it

@@LIMITS@@

## Next steps

1. **Run it beside your tracker** on recorded data, in the shadow, and look at what it joins.
   This needs track files that list their detections, and nothing else.
2. **Feed the flags** to the tracker's false alarm density, for each detection.
3. **Teach the library** from real self reports. Do this before anyone trusts a class.
4. **Learn motion and weights from self reports** too, with some of them hidden from the
   fusion to keep score. That is the only honest score that real data allows.
5. **Turn on the score** in the tracker, once shadow results are good.
6. **Roads.** Most errors left are on the ground, in gaps on busy roads. A road network would
   tell which way something can have gone.
7. **Learned models**, starting with HRR, each against what is there.

## Questions for you

1. Do your tracker's outputs list the detections behind each track point? The fusion needs that.
2. Can your tracker take one extra number in its score, and in which process does it run?
3. Does it put out alternatives (its other hypotheses)? The fusion could start from those.
4. What is worse for you: one entity in two parts, or two entities mixed into one? One number
   sets this (`join` in `learned.json`).
5. How long must an entity be remembered? Now a silent one is matched over gaps up to 12 hours.
