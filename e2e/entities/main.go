// Command entities writes made-up versions of entities of a fusion into a run
// of the simulator that has tracks of the tracker, for the browser tests of
// the entity view. They show what the fusion may do and a short run may not:
// an entity made of many tracks, a merge, a split, a merge that is undone, and
// one that goes dormant and is seen again. Fused tracks go with them.
//
//	sim hifi -run runs/viewer-syn -duration 3h -speed 0 -tasking http://localhost:1
//	tracker feeds -feeds mti -features none -in runs/viewer-syn/in -out runs/viewer-syn/out
//	go run ./e2e/entities -run runs/viewer-syn
//
// The run must have no fusion of its own: these are written to <run>/fusion.
// The S3 settings come from the same variables as for viz.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

func main() {
	run := flag.String("run", "runs/viewer-syn", "the run, with tracks in <run>/out/tracks")
	clear := flag.Bool("clear", false, "remove what <run>/fusion holds first")
	heavy := flag.Int("heavy", 0, "write only one entity, made of this many tracks from all over the run, to time queries")
	records := flag.String("records", "", "write only these records of a fusion, from .jsonl files or .json files with versions, comma-separated")
	clock := flag.String("clock", "", "with -records: copy clock.json from this run, so that the records make a run of their own")
	flag.Parse()
	ctx := context.Background()
	obj, err := objstore.Open(objstore.FromEnv())
	if err != nil {
		log.Fatal(err)
	}
	if *clear {
		if err := obj.RemoveAll(ctx, *run+"/fusion/"); err != nil {
			log.Fatal(err)
		}
	}
	if old, _ := obj.List(ctx, *run+"/fusion/"); len(old) > 0 {
		log.Fatalf("%s/fusion already holds %d files; remove them first", *run, len(old))
	}
	w := &writer{obj: obj, run: *run}
	if *records != "" {
		if err := w.records(ctx, strings.Split(*records, ","), *clock); err != nil {
			log.Fatal(err)
		}
		return
	}
	tracks, err := w.tracks(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if *heavy > 0 {
		if err := w.heavy(ctx, tracks, *heavy); err != nil {
			log.Fatal(err)
		}
		return
	}
	signals, err := w.signals(ctx)
	if err != nil {
		log.Fatal(err)
	}
	chains := chain(tracks)
	log.Printf("%d tracks, %d located signals, %d chains of two or more", len(tracks), len(signals), len(chains))
	if len(chains) < 5 {
		log.Fatal("too few tracks follow one another: simulate a longer run")
	}
	for _, c := range chains {
		if err := w.read(ctx, c); err != nil {
			log.Fatal(err)
		}
	}
	w.scenarios(chains, signals)
	if err := w.flush(ctx); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %d versions of %d entities and %d fused track points", w.versions, len(w.ids), w.points)
	for _, id := range w.ids {
		log.Printf("  %s: %s", id, w.about[id])
	}
}

// track is one track of the tracker: its files, and its points once read.
type track struct {
	id     string
	files  []feed.File
	first  feed.TrackPoint
	last   feed.TrackPoint
	points []feed.TrackPoint
}

func (t *track) start() time.Time { return time.UnixMilli(t.first.T) }
func (t *track) end() time.Time   { return time.UnixMilli(t.last.T) }

type writer struct {
	obj      *objstore.Store
	run      string
	files    map[string][]byte
	ids      []string
	about    map[string]string
	versions int
	points   int
}

func (w *writer) get(ctx context.Context, keys []string, each func(i int, b []byte) error) error {
	var mu sync.Mutex
	var first error
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			b, err := w.obj.Get(ctx, k)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				err = each(i, b)
			}
			if err != nil && first == nil {
				first = fmt.Errorf("%s: %w", k, err)
			}
		}()
	}
	wg.Wait()
	return first
}

// tracks lists the tracks of the tracker, and reads the first and last point of each.
func (w *writer) tracks(ctx context.Context) ([]*track, error) {
	prefix := w.run + "/out"
	objs, err := w.obj.List(ctx, prefix+"/tracks/")
	if err != nil {
		return nil, err
	}
	by := map[string]*track{}
	for _, o := range objs {
		f, err := feed.ParseKey(prefix, o.Key)
		if err != nil {
			continue
		}
		// Files are named by the track, or by the track and a count of its points.
		id := f.ID
		if i := strings.LastIndexByte(id, '-'); i > 0 && strings.Trim(id[i+1:], "0123456789") == "" {
			id = id[:i]
		}
		t := by[id]
		if t == nil {
			t = &track{id: id}
			by[id] = t
		}
		t.files = append(t.files, f)
	}
	var out []*track
	var keys []string
	for _, t := range by {
		if len(t.files) < 5 {
			continue
		}
		sort.Slice(t.files, func(i, j int) bool { return t.files[i].Available.Before(t.files[j].Available) })
		out = append(out, t)
		keys = append(keys, t.files[0].Key, t.files[len(t.files)-1].Key)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	keys = keys[:0]
	for _, t := range out {
		keys = append(keys, t.files[0].Key, t.files[len(t.files)-1].Key)
	}
	err = w.get(ctx, keys, func(i int, b []byte) error {
		p := &out[i/2].first
		if i%2 == 1 {
			p = &out[i/2].last
		}
		return json.Unmarshal(b, p)
	})
	return out, err
}

// signal is a located signal.
type signal struct {
	id       string
	t        time.Time
	lon, lat float64
	params   feed.SignalParams
	kind     string
}

func (w *writer) signals(ctx context.Context) ([]signal, error) {
	prefix := w.run + "/in"
	objs, err := w.obj.List(ctx, prefix+"/signals/")
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, o := range objs {
		keys = append(keys, o.Key)
	}
	var out []signal
	err = w.get(ctx, keys, func(_ int, b []byte) error {
		var s feed.Signal
		if json.Unmarshal(b, &s) != nil || s.Position == nil {
			return nil
		}
		kind := ""
		if len(s.Emitters) > 0 {
			kind = s.Emitters[0].Name
		}
		out = append(out, signal{s.ID, s.Collected, s.Position.Lon, s.Position.Lat, s.Params, kind})
		return nil
	})
	return out, err
}

func (w *writer) read(ctx context.Context, c []*track) error {
	for _, t := range c {
		if t.points != nil {
			continue
		}
		var keys []string
		for _, f := range t.files {
			keys = append(keys, f.Key)
		}
		t.points = make([]feed.TrackPoint, len(keys))
		if err := w.get(ctx, keys, func(i int, b []byte) error { return json.Unmarshal(b, &t.points[i]) }); err != nil {
			return err
		}
		// Only points that took in a detection: not those of a track that
		// coasts, or ends.
		if fresh := slices.DeleteFunc(slices.Clone(t.points), func(p feed.TrackPoint) bool { return len(p.Sources) == 0 }); len(fresh) >= 2 {
			t.points = fresh
		}
		sort.SliceStable(t.points, func(i, j int) bool { return t.points[i].Issued < t.points[j].Issued })
	}
	return nil
}

func km(lon1, lat1, lon2, lat2 float64) float64 {
	const r = 6371.0
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := p2-p1, (lon2-lon1)*math.Pi/180
	a := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}

// chain finds tracks that start where and soon after another of the same kind
// ended, and strings them together, longest first. Each track is in one chain.
func chain(ts []*track) [][]*track {
	next := map[*track][]*track{}
	for _, a := range ts {
		for _, b := range ts {
			gap := b.start().Sub(a.end())
			if a == b || a.first.Kind != b.first.Kind || gap < 20*time.Second || gap > 20*time.Minute {
				continue
			}
			if km(a.last.Lon, a.last.Lat, b.first.Lon, b.first.Lat) < 2+gap.Minutes()*1.2 {
				next[a] = append(next[a], b)
			}
		}
	}
	used := map[*track]bool{}
	var out [][]*track
	for {
		var best []*track
		var walk func(c []*track)
		walk = func(c []*track) {
			if len(c) > len(best) {
				best = slices.Clone(c)
			}
			if len(c) >= 7 {
				return
			}
			for _, b := range next[c[len(c)-1]] {
				if !used[b] && !slices.Contains(c, b) {
					walk(append(c, b))
				}
			}
		}
		for _, a := range ts {
			if !used[a] && len(next[a]) > 0 {
				walk([]*track{a})
			}
		}
		if len(best) < 2 {
			return out
		}
		for _, t := range best {
			used[t] = true
		}
		out = append(out, best)
	}
}

// entity builds the versions of one entity.
type entity struct {
	w       *writer
	rec     feed.EntityRecord
	parts   []*track
	probs   []float64
	emitter []feed.EntityEmitter
	heard   []time.Time // when each emitter was heard
}

func (w *writer) entity(id, about string) *entity {
	w.ids = append(w.ids, id)
	if w.about == nil {
		w.about = map[string]string{}
	}
	w.about[id] = about
	return &entity{w: w, rec: feed.EntityRecord{Entity: id, Status: feed.EntityOpen, Classes: []feed.Guess{},
		Settings: &feed.EntitySettings{Level: "global", Horizon: 6 * 3600, Threshold: 0.6}}}
}

// issue writes a new version at a time, with the parts it holds by then.
func (e *entity) issue(at time.Time, change func(r *feed.EntityRecord)) {
	r := e.rec
	r.Version++
	if at.Before(r.Issued) { // versions come in order
		at = r.Issued.Add(time.Second)
	}
	r.Issued = at
	r.SplitFrom, r.MergedFrom, r.SplitOff = "", nil, nil
	if r.Version == 1 {
		r.SplitFrom = e.rec.SplitFrom
	}
	r.Parts, r.Path = []feed.EntityPart{}, []feed.EntityPlace{}
	hits := 0
	for i, t := range e.parts {
		var n int
		var from, to int64
		for _, p := range t.points {
			if p.Issued > at.UnixMilli() {
				break
			}
			if from == 0 {
				from = p.T
			}
			to = p.T
			n += len(p.Sources)
			r.Path = append(r.Path, feed.EntityPlace{T: p.T, Lon: p.Lon, Lat: p.Lat, Sigma: 60,
				Speed: math.Hypot(float64(p.Vel[0]), float64(p.Vel[1]))})
		}
		if from == 0 {
			continue
		}
		hits += n
		r.Parts = append(r.Parts, feed.EntityPart{Track: t.id, From: time.UnixMilli(from), To: time.UnixMilli(to), Hits: n, Prob: e.probs[i]})
		if len(t.points[0].Classes) > 0 && len(r.Classes) == 0 {
			r.Classes = t.points[len(t.points)-1].Classes
		}
		if r.Domain == "" {
			r.Domain = t.first.Kind.String()
		}
	}
	sort.Slice(r.Path, func(i, j int) bool { return r.Path[i].T < r.Path[j].T })
	if len(r.Path) > 0 {
		r.FirstSeen, r.LastSeen = time.UnixMilli(r.Path[0].T), time.UnixMilli(r.Path[len(r.Path)-1].T)
	}
	r.Emitters = nil
	for i, m := range e.emitter {
		if e.heard[i].Before(at) {
			r.Emitters = append(r.Emitters, m)
		}
	}
	if change != nil {
		change(&r)
	}
	e.rec = r
	b, _ := json.Marshal(r)
	e.w.put(feed.Key(e.w.run+"/fusion/entities", at, fmt.Sprintf("%s-v%04d", r.Entity, r.Version), "json"), b)
	e.w.versions++
}

// fused writes the fused track of an entity: a point for each point of its
// parts issued from one time to another.
func (e *entity) fused(from, to time.Time) {
	for _, t := range e.parts {
		for _, p := range t.points {
			if p.Issued < from.UnixMilli() || p.Issued > to.UnixMilli() {
				continue
			}
			q := feed.TrackPoint{Track: p.Track, Classes: p.Classes, Status: "confirmed", Hits: p.Hits}
			q.ID = e.rec.Entity
			q.Name = e.rec.Name
			b, _ := json.Marshal(q)
			e.w.put(feed.Key(e.w.run+"/fusion/tracks", time.UnixMilli(p.Issued), fmt.Sprintf("%s-v%04d", q.ID, max(1, e.rec.Version)), "json"), b)
			e.w.points++
		}
	}
}

func (w *writer) put(key string, b []byte) {
	if w.files == nil {
		w.files = map[string][]byte{}
	}
	w.files[key] = b
}

func (w *writer) flush(ctx context.Context) error {
	keys := make([]string, 0, len(w.files))
	for k := range w.files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for _, k := range keys {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := w.obj.Put(ctx, k, w.files[k]); err != nil {
				mu.Lock()
				first = cmp.Or(first, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return first
}

// ends is when the last point of a track came.
func ends(t *track) time.Time { return time.UnixMilli(t.points[len(t.points)-1].Issued) }

// soon is when the nth point of a track came.
func soon(t *track, n int) time.Time { return time.UnixMilli(t.points[min(n, len(t.points)-1)].Issued) }

func (w *writer) scenarios(chains [][]*track, signals []signal) {
	sec := time.Second
	// The longest chain is one entity of many tracks, with a name and an address,
	// and a signal near its path.
	long := chains[0]
	a := w.entity("F900001", fmt.Sprintf("many tracks: %d of them", len(long)))
	a.rec.Name, a.rec.Address, a.rec.AddressP = "Synthetic Longrunner", "AIS:999000001", 0.97
	for _, t := range long {
		for _, p := range t.points {
			if len(p.Names) > 0 && a.rec.Address == "AIS:999000001" {
				a.rec.Address = p.Names[0]
			}
		}
	}
	for _, s := range signals {
		for _, t := range long {
			for _, p := range t.points {
				if math.Abs(float64(s.t.UnixMilli()-p.T)) < 180e3 && km(s.lon, s.lat, p.Lon, p.Lat) < 15 && len(a.emitter) < 3 {
					a.emitter = append(a.emitter, feed.EntityEmitter{Type: s.kind, Freq: s.params.Frequency, SF: s.params.FrequencySigma,
						PRI: s.params.PRI, SP: s.params.PRISigma, ID: s.id, Confidence: 0.8})
					a.heard = append(a.heard, s.t)
					goto next
				}
			}
		}
	next:
	}
	for i, t := range long {
		a.parts = append(a.parts, t)
		a.probs = append(a.probs, map[bool]float64{true: 0.62, false: 0.97}[i == 2])
		if i == 0 {
			a.probs[0] = 1
			a.issue(soon(t, 3), nil)
		}
		a.issue(ends(t).Add(30*sec), nil)
	}
	a.fused(time.Time{}, ends(long[len(long)-1]).Add(time.Hour))
	if len(long) >= 3 {
		a.issue(ends(long[len(long)-1]).Add(2*time.Minute), func(r *feed.EntityRecord) {
			r.Settings = &feed.EntitySettings{Level: "domain:" + r.Domain, Horizon: 12 * 3600, Threshold: 0.7, Learned: true}
		})
	}

	// A merge: two entities turn out to be one.
	x, y := chains[1][0], chains[1][1]
	b := w.entity("F900002", "took in F900003 when it ended")
	c := w.entity("F900003", "merged into F900002")
	b.parts, b.probs = []*track{x}, []float64{1}
	b.issue(soon(x, 3), nil)
	b.issue(ends(x).Add(30*sec), nil)
	c.parts, c.probs = []*track{y}, []float64{1}
	c.issue(soon(y, 3), nil)
	b.fused(time.Time{}, ends(x))
	c.fused(time.Time{}, ends(y))
	merged := ends(y).Add(45 * sec)
	c.issue(merged, func(r *feed.EntityRecord) { r.Status, r.Into = feed.EntityMerged, "F900002" })
	b.parts, b.probs = []*track{x, y}, []float64{1, 0.88}
	b.issue(merged, func(r *feed.EntityRecord) { r.MergedFrom = []string{"F900003"} })

	// A split: one entity was two.
	p, q := chains[2][0], chains[2][1]
	d := w.entity("F900004", "split F900005 off")
	e := w.entity("F900005", "split off F900004")
	d.parts, d.probs = []*track{p}, []float64{1}
	d.issue(soon(p, 3), nil)
	d.issue(ends(p).Add(30*sec), nil)
	d.parts, d.probs = []*track{p, q}, []float64{1, 0.71}
	d.issue(soon(q, 3), nil)
	d.fused(time.Time{}, soon(q, 3))
	split := ends(q).Add(time.Minute)
	d.parts, d.probs = []*track{p}, []float64{1}
	d.issue(split, func(r *feed.EntityRecord) { r.SplitOff = []string{"F900005"} })
	e.rec.SplitFrom = "F900004"
	e.parts, e.probs = []*track{q}, []float64{1}
	e.issue(split, nil)

	// A merge that is undone.
	u, v := chains[3][0], chains[3][1]
	f := w.entity("F900006", "took in F900007, then let it go again")
	g := w.entity("F900007", "merged into F900006, then open again")
	f.parts, f.probs = []*track{u}, []float64{1}
	f.issue(soon(u, 3), nil)
	f.issue(ends(u).Add(30*sec), nil)
	g.parts, g.probs = []*track{v}, []float64{1}
	g.issue(soon(v, 3), nil)
	f.fused(time.Time{}, ends(u))
	g.fused(time.Time{}, ends(v))
	join := soon(v, 4).Add(10 * sec)
	g.issue(join, func(r *feed.EntityRecord) { r.Status, r.Into = feed.EntityMerged, "F900006" })
	f.parts, f.probs = []*track{u, v}, []float64{1, 0.64}
	f.issue(join, func(r *feed.EntityRecord) { r.MergedFrom = []string{"F900007"} })
	undo := ends(v).Add(90 * sec)
	f.parts, f.probs = []*track{u}, []float64{1}
	f.issue(undo, func(r *feed.EntityRecord) { r.SplitOff = []string{"F900007"} })
	g.issue(undo, func(r *feed.EntityRecord) { r.Status, r.Into = feed.EntityOpen, "" })

	// One that goes dormant, and is seen again. Its horizon is short.
	gi := 4
	for i := 4; i < len(chains); i++ {
		if chains[i][1].start().Sub(chains[i][0].end()) > 6*time.Minute {
			gi = i
			break
		}
	}
	m, n := chains[gi][0], chains[gi][1]
	h := w.entity("F900008", "dormant, then seen again")
	h.rec.Settings = &feed.EntitySettings{Level: "global", Horizon: 300, Threshold: 0.6}
	h.parts, h.probs = []*track{m}, []float64{1}
	h.issue(soon(m, 3), nil)
	h.issue(ends(m).Add(30*sec), nil)
	h.fused(time.Time{}, ends(m))
	h.issue(time.UnixMilli(m.points[len(m.points)-1].T).Add(300*sec), func(r *feed.EntityRecord) { r.Status = feed.EntityDormant })
	h.parts, h.probs = []*track{m, n}, []float64{1, 0.55}
	h.issue(ends(n).Add(30*sec), func(r *feed.EntityRecord) { r.Status = feed.EntityOpen })
	h.fused(soon(n, 0), ends(n))
}

// heavy writes one entity made of n stretches of tracks, one in each nth of
// the run: of each, the track with the most points then. It has a version for
// each stretch it takes in.
func (w *writer) heavy(ctx context.Context, ts []*track, n int) error {
	lo, hi := ts[0].files[0].Available, ts[0].files[0].Available
	for _, t := range ts {
		lo, hi = minTime(lo, t.files[0].Available), maxTime(hi, t.files[len(t.files)-1].Available)
	}
	step := hi.Sub(lo) / time.Duration(n)
	used := map[string]bool{}
	var pick []*track
	for i := range n {
		a, b := lo.Add(time.Duration(i)*step), lo.Add(time.Duration(i+1)*step)
		var best *track
		for _, t := range ts {
			if used[t.id] {
				continue
			}
			var in []feed.File
			for _, f := range t.files {
				if !f.Available.Before(a) && f.Available.Before(b) {
					in = append(in, f)
				}
			}
			if len(in) >= 5 && (best == nil || len(in) > len(best.files)) {
				best = &track{id: t.id, files: in, first: t.first, last: t.last}
			}
		}
		if best != nil {
			used[best.id] = true
			pick = append(pick, best)
		}
	}
	if err := w.read(ctx, pick); err != nil {
		return err
	}
	e := w.entity("F990001", fmt.Sprintf("%d stretches of tracks from all over the run, for timing", len(pick)))
	e.rec.Name = "Synthetic Heavy"
	for _, t := range pick {
		e.parts, e.probs = append(e.parts, t), append(e.probs, 0.9)
		e.issue(ends(t).Add(30*time.Second), nil)
	}
	e.fused(time.Time{}, ends(pick[len(pick)-1]))
	if err := w.flush(ctx); err != nil {
		return err
	}
	log.Printf("wrote %d versions of F990001, %s to %s", w.versions, lo.UTC().Format(time.DateTime), hi.UTC().Format(time.DateTime))
	return nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// records writes records that a fusion wrote elsewhere.
func (w *writer) records(ctx context.Context, files []string, clock string) error {
	if clock != "" {
		b, err := w.obj.Get(ctx, clock+"/clock.json")
		if err != nil {
			return err
		}
		if err := w.obj.Put(ctx, w.run+"/clock.json", b); err != nil {
			return err
		}
	}
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		var recs []json.RawMessage
		if strings.HasSuffix(name, ".jsonl") {
			for line := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
				if line != "" {
					recs = append(recs, json.RawMessage(line))
				}
			}
		} else {
			var f struct{ Versions []json.RawMessage }
			if err := json.Unmarshal(b, &f); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			recs = f.Versions
		}
		for _, raw := range recs {
			var r feed.EntityRecord
			if err := json.Unmarshal(raw, &r); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			w.put(feed.Key(w.run+"/fusion/entities", r.Issued, fmt.Sprintf("%s-v%04d", r.Entity, r.Version), "json"), raw)
		}
		log.Printf("%s: %d records", name, len(recs))
	}
	return w.flush(ctx)
}
