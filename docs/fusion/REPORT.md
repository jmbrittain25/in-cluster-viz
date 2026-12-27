# Feature-aided fusion beside a low-latency tracker

*First version. All numbers are from simulated data: two days that nothing was learned from,
8 hours each.*

**The fusion raises identity F1, our score for keeping identities, from 0.59 to 0.77, without
touching the tracker.** An entity is split over 1.9 identities instead of 3.5. Its class is
right for 96 % of detections instead of 73 %. Entities that report themselves gain most.
Silent vehicles improve from 0.30 to 0.48 and stay the hard case, and they are also mixed up
more often than before.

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
  F -. "feature scores<br>(later)" .-> T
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

**Old opinions stay.** Each change makes a new version of the entity, with its whole path as
seen at that moment and the time it was issued. Earlier versions are never changed or removed,
so you can ask what was believed at any time and watch an estimate evolve. The tracker's own
files are not touched either. [README](README.md) says how to read them.

This is where fusion pays. For the present it can add little, because the late data is not
there yet. For the past it adds much:

![What is known now and later](plots/hindsight.png)

For entities that report themselves, the place an hour ago is known 84 % of the time, and 51 %
with the tracker alone. For silent ones it is 25 % against 16 %. "Known" means within 500 m of
the truth (2 km in the air), at every minute from first to last sight, also in the gaps
between satellite passes.

### Uncertainty of matches over time

- Between two sightings, uncertainty grows as things of that domain really behave. Ten ways
  to spend a gap (go on straight, turn, stop, wander and so on) are weighed for each length
  of gap. The weights are learned. A truck that stopped for half an hour is no surprise.
- A match also has to beat the chance that something new turned up there, which is higher
  on a busy road than on an empty sea.
- Each match has a probability, and it goes into the record. Most matches are near 100 %, and those are right 98 % of the time. In the
  middle the numbers are too modest: matches stated at about 50 % are right 73 % of the time.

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
size and class get clearer from pass to pass. With one tracker
track as the memory, the class is right for 73 % of detections. With the fused entity it is
96 %, and the length is off by 5 % on average. The library explains much of that; see the
limits below.

The tracker can use the same numbers: `Engine.Score` turns them into one log likelihood
ratio to add to its own score for a pair of track and detection. It knows more than the
tracker can, because reports, images and earlier passes are in it. With these scores the stand-in tracker gives slightly better tracks, and
the fused result goes from 0.77 to 0.78. It is off by default, and the next
section says how a tracker could take it.

### What to ask of the tracker's developers

You said that they can add scores, estimate features and put them out, and that they are
working on tracing each track back to its detections. In the order of what it brings:

1. **The IDs of all detections behind each track point.** The fusion can't run beside your
   tracker without them. The covariances that it puts out already are not needed for joining,
   because the fusion smooths again from the detections.
2. **An extra score for each pair of detection and track**, added to the kinematic log
   likelihood ratio, with a limit (here -5 to +3) so that one odd look can't break a track.
3. **Features in the track's state.** I suggest the 189 numbers: start them from the prior, add
   those of each detection that the track takes, and the score for the next detection
   follows from them. They stay apart from position and velocity, so the kinematic
   filter does not change. For each hypothesis this is one addition of a short list.
4. **Those numbers in the output**, or at least class probabilities and length with its
   deviation.

One thing to watch: **evidence must count once.** If the tracker uses RCS and HRR for its
matches, a track that looks alike all along no longer proves by itself that it was matched
rightly. The fusion goes back to the detections, so it does not add the looks twice, but its
weights have to be learned again on the output of such a tracker. For the same reason, the
tracker should use scores from the fusion only for matching and not store them in its state.

### The entity memory

One record for each entity, in versions: class and size with probabilities, the parts of
tracks that belong to it and how sure each is, name, address, emitters, images, the sides
that radar has seen, and the smoothed path. Earlier versions are kept. When two entities turn out to be one, one ends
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

The class is right for 53 % of detections with the wrong library, 83 % once taught, and 96 %
with the right one. Keeping identities hardly depends on the library, because motion and
reports carry most of it: F1 is 0.76 to 0.77 in all three. The wrong library does mix up
more (purity 0.86, against 0.88 with the right one).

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

Joining on motion alone gives nearly half of the gain. Features and self reports give most
of the rest. Images and signals add almost nothing to this score: few entities are in an
image, and signals go to entities that are mostly known by then. What they add is identity
and class for the few they touch.

| | Identity F1 (each day) | Purity | Identities per entity | Class right |
|---|---|---|---|---|
| Tracker alone | 0.588, 0.587 | 0.91 | 3.5 | 73 % |
| Joined on kinematics | 0.671, 0.669 | 0.83 | 2.3 | 90 % |
| + size, RCS, HRR, terrain | 0.703, 0.710 | 0.83 | 2.1 | 96 % |
| + self reports | 0.758, 0.777 | 0.88 | 1.9 | 96 % |
| + images | 0.759, 0.774 | 0.88 | 1.9 | 96 % |
| + signals | 0.761, 0.777 | 0.88 | 1.9 | 96 % |
| + scores for the tracker | 0.774, 0.784 | 0.89 | 1.9 | 96 % |
| Everything except features in joining | 0.724, 0.735 | 0.87 | 2.1 | 92 % |

Purity is the share of an identity's detections that belong to its main entity. The class
always uses all looks of the identity; the rows differ in what was joined.

Two more days, recorded with newer versions of the simulator, give the same picture: 0.57 and 0.59
for the tracker, 0.66 and 0.68 joined on kinematics, 0.70 and 0.70 with features, 0.76 and 0.77 with
everything. In the last of them the order of IDs is shuffled, so nothing was read from that.

![Who gains](plots/groups.png)

| Entities | Number per day | Identity F1 | Purity | Identities per entity |
|---|---|---|---|---|
| Ground, reports itself | 277 | 0.32 to 0.75 | 0.98 to 0.95 | 6.5 to 2.4 |
| Ground, silent | 708 | 0.30 to 0.48 | 0.83 to 0.74 | 3.7 to 2.3 |
| Cross-domain, silent | 16 | 0.25 to 0.46 | 0.96 to 0.91 | 8.5 to 4.2 |
| Air, reports itself | 234 | 0.50 to 0.79 | 0.97 to 0.93 | 2.9 to 1.4 |
| Air, silent | 80 | 0.49 to 0.54 | 1.00 to 0.93 | 1.2 to 1.0 |
| Maritime, reports itself | 346 | 0.91 to 0.95 | 0.95 to 0.97 | 1.5 to 1.3 |
| Maritime, silent | 80 | 0.79 to 0.92 | 0.98 to 0.97 | 1.9 to 1.4 |

*From tracker alone to everything (without scores for the tracker).*

Signals are matched to an entity only when it is clear: 26 % of them on these days, 83 % of
those rightly. For single detections that no track claimed, 78 % of the matches are right.
The threshold for both asks for 90 %, so these are overconfident.

### Broken or mixed up: one number decides

`join` in `learned.json` is added to the worth of every match. The value 2.0 was learned and
is used in all results above. With 0 the fusion joins less, and overall mixes up no more than the
tracker alone does, at nearly the same identity F1. Means of the three days:

| | Identity F1 | Purity | Identities per entity | Silent ground: F1, purity |
|---|---|---|---|---|
| Tracker alone | 0.58 | 0.91 | 3.5 | 0.29, 0.84 |
| Careful, `join` 0 | 0.76 | 0.92 | 2.1 | 0.39, 0.81 |
| As learned, `join` 2 | 0.77 | 0.89 | 1.9 | 0.46, 0.74 |

On one day I also tried lower and higher values. With -2 purity is 0.93 and F1 0.75; with 4 purity
is 0.81 and F1 0.73. So 0 to 2 is the range worth using. If a mix-up is worse for you than a
gap, set it to 0.

## What to know before you rely on it

- **Everything is simulated, and the library is too good.** The RCS and HRR library comes from
  the same reflection model that the simulator uses. Real features will be worth less at
  first. The test with the wrong library shows how much less, and that it can recover.
- **The baseline is not your tracker.** It is this repository's own simple one, not an MHT. A
  good MHT breaks fewer tracks, so expect a smaller gain than here.
- **Some numbers come from simulated truth**: motion, weights and flags were learned from one
  simulated day (not one of the days measured here). Real data has to replace them.
- **Joining costs purity.** Some things that were apart get mixed, mostly silent vehicles on
  busy roads. Without reports this is a real loss.
- **One range profile tells the class, not the individual.** Two trucks of a kind look the
  same. Only the largest ships can be told apart a little.
- **Images add little here**: few entities are in one, and they come hours late.
- **Probabilities are too modest in the middle.** A match stated at 50 % is right more often
  than that. The high end, where most matches are, is right.
- **The place of an entity is scored kindly**: when several tracks hold parts of one entity, the
  best one counts, for the tracker and for the fusion.
- **Long runs cost more, for a while.** An hour of about 1,700 entities takes 10 seconds at
  first and about 2 minutes from hour 8 on, on 4 cores that also did other work. So it keeps
  up easily, but replays of several days take hours.
- **Both get worse over longer times.** Over 14 hours identity F1 is 0.47 for the tracker and
  0.70 with fusion, and silent aircraft gain nothing any more (0.40 in both).
- **The score for the tracker works inside one process only.** For another process it needs a
  small service around `Engine.Score`.
- **The map shows fused tracks, but not the entity memory.** Start it with `TRACKS=fusion` (see
  `compose.hifi.yaml`). Probabilities and older versions are only in the files.

## Next steps

You want to stay with simulated data until the whole solution works with all feeds, so real
data comes last.

1. **Run it beside your tracker on simulated data**, in the shadow, and compare with the numbers
   here. This waits for the tracing of detections, and for nothing else.
2. **Feed the flags** to the tracker's false alarm density, for each detection.
3. **Add the score, then the features** to the tracker, as above. Measure each alone, and learn
   the fusion's weights again after each.
4. **Rehearse real data in the simulator**: learn the library, motion and weights from self
   reports only, with some of them hidden to keep score, and compare with the truth.
5. **Then real data**, first to teach the library from real self reports. Do this before anyone
   trusts a class.
6. **Roads.** Most errors left are on the ground, in gaps on busy roads. A road network would
   tell which way something can have gone.
7. **Learned models**, starting with HRR, each against what is there.

## Questions for you

Answered on 27 December: the tracker puts out covariances and will list its detections, its
developers can add scores and features, old estimates are kept, and data stays simulated for
now. Still open:

1. In which process does the tracker run, and in which language? That decides whether the score is
   a library or a small service.
2. Does it put out alternatives (its other hypotheses)? The fusion could start from those.
3. What is worse for you: one entity in two parts, or two entities mixed into one? I would
   use `join` 0 if you act on single identities, and 2 if you look for patterns.
4. How long must an entity be remembered? Now a silent one is matched over gaps up to 12 hours.
