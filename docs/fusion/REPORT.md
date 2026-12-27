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

To put numbers on this, I built the alternatives into this repository's simple tracker and ran
the fusion behind each of them, on the same two days as the results below.

![What a different tracker would change](plots/tracker.png)

| Tracker | Identity F1, alone | with fusion | Purity, alone | with fusion | Class right, tracker alone |
|---|---|---|---|---|---|
| Purely kinematic (the baseline) | 0.59 | 0.77 | 0.91 | 0.88 | 73 % |
| Compares size and strength in its own simple way | 0.61 | 0.77 | 0.91 | 0.88 | 74 % |
| **Estimates class and size in the state of each track** | 0.63 | 0.78 | 0.91 | 0.88 | 91 % |
| Asks the fusion for scores | 0.61 | 0.78 | 0.92 | 0.89 | 75 % |
| Says where its second-best choice was close | 0.59 | 0.76 | 0.91 | 0.91 | 73 % |
| Always takes the right one of close choices (needs the truth: a ceiling) | 0.74 | 0.85 | 0.98 | 0.94 | 77 % |

In the order in which I would ask:

1. **The IDs of all detections behind each track point**, which you have under way. The fusion
   can't run beside your tracker without them. The covariances that it puts out already are not
   needed for joining, because the fusion smooths again from the detections.
2. **Class and size in the state of each track.** It keeps two short lists of numbers (189
   each: one for strength and profile, one for terrain and search mode) and how many looks
   came from each side. A detection that the track takes is added to them, and the score for
   the next one follows from them. Position and velocity stay apart, so the kinematic filter
   does not change. This brings most to the live picture: better tracks, and the right class
   for 91 % of detections by the end of a track, without waiting for any late feed. The fusion behind it gains only 0.01.
3. **Class probabilities and length with its deviation in the output**, from the same state.
4. **Not yet: the other hypotheses.** The next section says why.

The simple tracker shows it as an example: `internal/feedtracker/features.go` is all that a
tracker needs to know, `internal/fusion/trackstate.go` is the state. It is off unless asked for
(`sim feed-tracker -features state`), and `-features none` is purely kinematic.

Three things to watch:

- **A tracker that takes detections more readily scores better too**, without any features, and
  mixes up more. I checked that this is not what we see: at the same purity, the state is
  still 0.03 to 0.05 better in identity F1 than kinematics alone on these two days.
- **Evidence must count once.** The fusion goes back to the detections, so it does not add looks
  twice, but a track that was chosen for looking alike no longer proves itself by looking alike.
  In principle the fusion's weights should then be learned again. Here that made the result worse
  (0.76 instead of 0.78), so the table uses the old ones: learning scores single matches, which
  is not quite the same as whole identities.
- **The library decides how much it is worth**, and here it is too good; see the limits.

### Are the other hypotheses worth asking for?

**There is much to gain, but the alternatives alone don't bring it.** The last row of the table lets
the simulator's truth decide whenever two choices were close (the truth moves a score by up to 2
units of log likelihood, either way). That is the most that a tracker could gain by keeping such
close choices open (choices that are less close would add more): 0.08 in identity F1 behind the fusion, and purity 0.94 instead of 0.88.

What is missing is something that can tell which hypothesis is right. The fusion already
considers alternatives by itself, because it cuts tracks where they are doubtful and joins them again.
As a test of the cheapest form of the request, the tracker named each detection for which another
choice was nearly as good, and the fusion cut there too. Pieces got cleaner (purity 0.94 to
0.99), and so did the result (0.88 to 0.91), but more entities stayed broken, and
identity F1 fell by 0.01. With the fusion's weights learned again for
this it was worse (0.69).

So my advice is to **wait**. Ask when one of these is true:

- Your tracker already is an MHT that holds the hypotheses inside, and writing them out is a small
  job. Then ask only for the runner-up of each decision and how much worse it was, which is one ID
  and one number for each doubtful detection.
- Better evidence arrives that can choose: a road network, or profiles that tell two trucks
  apart. The ceiling says it would pay then.

What is not measured: a tracker that carries several hypotheses along for some scans and then
decides, as an MHT does. Our simple tracker decides at once. The next step would be a small version
of that in the simulator, a few scans deep, to see how much of the 0.08 it gets without the truth.

### A tracker of many regional processes

Your tracker is C++, in many processes by region, with handoffs between neighbours and one pod that
reports all tracks. That changes how the parts connect, and not what they do:

```mermaid
flowchart LR
  M[MTI] --> R[Routing pod] --> A[Tracker<br>region A] & B[Tracker<br>region B]
  A <-- "handoff: track, ID,<br>class and size state" --> B
  A & B --> P[Reporting pod]
  P -- "tracks with IDs<br>of their detections" --> F[Fusion]
  M --> F
  L[Late feeds] --> F
  F -. "library of what classes<br>look like, as a file" .-> A & B
```

- **The fusion listens at the reporting pod**, the one place where all tracks come together. The regional
  trackers don't know of it, and it can't slow them down.
- **No scores from the fusion on the way of a detection.** `Engine.Score` lives in the fusion's process,
  so each regional tracker would have to ask over the network for each pair. The state in the
  track needs no one: its only input is the library, a file of 1.5 MB that each process loads
  at the start. It must be the same version everywhere. In C++ it is a small piece of code: look up,
  add, and sum over 189 numbers.
- **The state goes along at a handoff.** It is at most 3 kB, and two states merge by adding them. No
  history has to be sent.
- **Keep the ID of the track across a handoff.** If the new tracker gives a new one, it should say
  which it follows. A detection that both neighbours use in their overlap is counted once, by its ID.

**Even handoffs that fail do little harm to the fused picture.** In the worst case, each region of 2 by 2
degrees has its own tracker and nothing is handed over. The tracker alone falls from 0.59 to 0.48.
With the fusion it is 0.76 instead of 0.77, because the fusion joins the ends at the
borders like any other gap. The live picture does suffer, so handoffs still matter there.

### How long to remember an entity

**The curve is flat: how long matters much less than how well an entity can be recognised.** Each
point is the same run with another memory time, on a crowded part of the area of two simulated worlds.

![Memory times](plots/memory.png)

| Memory | Identity F1 | Mixed into another entity | Identities per entity | Entities kept at hand |
|---|---|---|---|---|
| 30 minutes | 0.54, 0.58 | 16 %, 18 % | 4.7, 4.0 | 129, 144 |
| 1 hour | 0.54, 0.57 | 18 %, 20 % | 4.6, 3.9 | 163, 181 |
| 2 hours | 0.53, 0.57 | 19 %, 21 % | 4.6, 3.9 | 224, 249 |
| 4 hours | 0.55, 0.59 | 20 %, 21 % | 4.6, 3.8 | 322, 362 |
| 8 hours | 0.55, 0.58 | 21 %, 22 % | 4.5, 3.9 | 473, 538 |
| 12 hours (now) | 0.56, 0.58 | 21 %, 22 % | 4.6, 3.9 | 607, 654 |
| 24 hours | 0.57, 0.58 | 21 %, 21 % | 4.5, 3.9 | 873, 784 |
| 36 hours | 0.57 | 21 % | 4.5 | 951 |

*First number: 36 hours of one world. Second: 24 hours of another.*

- **Short (30 minutes to 1 hour)** mixes up least and needs the least memory. An entity that comes
  back later is a new one, unless it reports itself.
- **Long (12 to 24 hours)** gives the best identity F1 in the longer run, by 0.03, and nothing certain
  in the other. More is mixed up, and four to seven times as many entities have to be kept.
- **Beyond 24 hours** nothing changes any more.

Why so flat? First, **few entities stay away for long.** In the whole area over 48 hours, silent entities
that came back did so within 1 hour in 82 % of cases, within 4 hours in 96 %, and within 12 hours in
99.6 %. Second, **after an hour the fusion rarely knows an entity again**: with 12 hours of memory it finds
about one in five, and four in ten of the joins that it makes over such a gap are right. More time gives
more chances to be right and more to be wrong.

**I would keep 12 hours** for as long as broken and mixed-up entities weigh the same. If a mix-up becomes
worse for you, go down to 1 hour or less. It is one setting (`-forget`), and entities that report
themselves are known by their address however long they were away.

Limits: this is about a fifth of the detections, in a box of 4 by 4 degrees, where an entity that leaves the box also
counts as unseen, so the scores are lower than elsewhere in this report. Differences below
about 0.02 can be chance. The gaps come from the simulator's satellites and its entities; with a real
constellation, or vehicles that hide for days, the curve has to be drawn again. The question for
the operation is which gap matters: how long can something hide and still be worth calling the
same?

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
is 0.81 and F1 0.73. So 0 to 2 is the range worth using. Neither error is worse for you, so
it stays at 2, which has the best identity F1.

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
- **The score from the fusion works inside one process only**, so it does not fit a tracker of many
  processes. The state in each track does.
- **The map shows fused tracks, but not the entity memory.** Start it with `TRACKS=fusion` (see
  `compose.hifi.yaml`). Probabilities and older versions are only in the files.

## Next steps

You want to stay with simulated data until the whole solution works with all feeds, so real
data comes last.

1. **Run it beside your tracker on simulated data**, in the shadow, and compare with the numbers
   here. This waits for the tracing of detections, and for nothing else.
2. **Feed the flags** to the tracker's false alarm density, for each detection.
3. **Class and size in the tracker's state**, as in the example here. Then check on its output
   whether the fusion's weights still fit.
4. **Rehearse real data in the simulator**: learn the library, motion and weights from self
   reports only, with some of them hidden to keep score, and compare with the truth.
5. **Then real data**, first to teach the library from real self reports. Do this before anyone
   trusts a class.
6. **Roads.** Most errors left are on the ground, in gaps on busy roads. A road network would
   tell which way something can have gone.
7. **Learned models**, starting with HRR, each against what is there.

## What you decided

On 27 December: the tracker puts out covariances and will list its detections, and its developers can
add scores and features. It is C++, in many regional processes with one reporting pod. It puts
out its best hypothesis only. Old estimates are kept, data stays simulated for now, and an entity
in two parts is no worse than two mixed into one.

**Left for you:** pick a memory time from the curve above, together with someone who knows the
operation.
