package runs

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/runs/sample"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

type object struct {
	b    []byte
	read int64
}

func (o *object) GetRange(_ context.Context, _ string, from, n int64) ([]byte, int64, error) {
	size := int64(len(o.b))
	end := min(from+n, size)
	o.read += end - from
	return o.b[from:end], size, nil
}

func TestReadImageReadsLittle(t *testing.T) {
	want := feed.Image{Header: feed.Header{ID: "img-1"}, Target: "a port", Width: 2000, Height: 1000}
	b, err := sample.TIFF(make([]uint16, 2000*1000), 2000, 1000, want)
	if err != nil {
		t.Fatal(err)
	}
	o := &object{b: b}
	got, err := ReadImage(t.Context(), o, "")
	if err != nil || got.ID != "img-1" || got.Target != "a port" {
		t.Fatal(got, err)
	}
	if o.read > 40<<10 {
		t.Errorf("read %d bytes of %d", o.read, len(b))
	}
	for _, cut := range []int{0, 7, 9, 30} {
		if _, err := ReadImage(t.Context(), &object{b: b[:cut]}, ""); err == nil {
			t.Errorf("took %d bytes for an image", cut)
		}
	}
}

func TestItems(t *testing.T) {
	p := feed.FromENU(33, 35, 0, geo.Cov3{400, 100, 0, 900, 0, 1})
	line := [][2]float64{{34, 36}, {33, 34}}
	ring := make([][2]float64, 500)
	for i := range ring {
		ring[i] = [2]float64{30 + 4*math.Cos(float64(i)/80), 34 + 4*math.Sin(float64(i)/80)}
	}
	h := feed.Header{ID: "a", Collected: time.Unix(1e9, 0), Sensor: "X"}
	hdg := 12.0
	for _, c := range []struct {
		feed  string
		v     any
		check func(m *store.Item) bool
	}{
		{feed.MTI, &feed.Detection{Header: h, Mode: "air", Position: p, RangeRate: -9, LookBearing: 40}, func(m *store.Item) bool {
			return m.Located && m.Kind.String() == "air" && m.Speed == -9 && m.Dir == 40 && math.Abs(float64(m.EE)-400) < 1 && math.Abs(float64(m.EN)-100) < 1 && math.Abs(float64(m.NN)-900) < 1
		}},
		{feed.Signals, &feed.Signal{Header: h, Level: "detection", Region: ring}, func(m *store.Item) bool {
			return !m.Located && len(m.Shape.Ring) <= mostCorners && len(m.Shape.Ring) > 40
		}},
		{feed.Signals, &feed.Signal{Header: h, Level: "bearing", Region: ring, Bearing: &feed.Bearing{Azimuth: 200, Sigma: 2, Line: line}}, func(m *store.Item) bool {
			return !m.Located && m.Lon == 33 && m.Shape.Sigma == 2 && len(m.Shape.Line) == 2
		}},
		{feed.SelfReports, &feed.Report{Header: h, Domain: "maritime", Position: p, Course: 90, Heading: &hdg, Callsign: "CALL"}, func(m *store.Item) bool { return m.Name == "CALL" && m.Dir == 12 }},
	} {
		if m := item(feed.File{Feed: c.feed, ID: "a"}, c.v); m == nil || !finite(m) || !c.check(m) {
			t.Errorf("%s: %+v", c.feed, m)
		}
	}
	if finite(item(feed.File{}, &feed.Detection{Header: h, Position: feed.Position{Lat: math.NaN()}})) {
		t.Error("took a place that is none")
	}
}

func services(t *testing.T) (context.Context, *store.Store, *objstore.Store) {
	if os.Getenv("VIZ_INTEGRATION") == "" {
		t.Skip("set VIZ_INTEGRATION=1 to run")
	}
	st, err := store.Open(t.Context(), store.FromEnv())
	if err != nil {
		t.Fatal(err)
	}
	obj, err := objstore.Open(objstore.FromEnv())
	if err == nil {
		err = obj.EnsureBucket(t.Context())
	}
	if err != nil {
		t.Fatal(err)
	}
	return t.Context(), st, obj
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1200 { // a busy machine may need its time
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("still waiting: " + what)
}

// A run is followed while it is written, over restarts of the watcher at awkward
// moments, and holds each file once. Then it starts over, and then it is removed.
func TestFollowRun(t *testing.T) {
	ctx, st, obj := services(t)
	const root, name = "tests/runs", "follow-test"
	clean := func() {
		c := context.WithoutCancel(ctx)
		obj.RemoveAll(c, root+"/")
		st.Delete(c, name)
		st.ForgetRun(c, name)
	}
	clean()
	t.Cleanup(clean)
	t.Cleanup(func() {
		if t.Failed() {
			ctx := context.WithoutCancel(ctx)
			known, err := st.Runs(ctx)
			all, err2 := st.Datasets(ctx)
			t.Log(known[name], err, all, err2)
		}
	})
	watching := func(tracks string) (stop func()) {
		c, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { Watch(c, st, obj, root, tracks, time.Hour); close(done) }()
		return func() { cancel(); <-done }
	}
	set := func() store.Dataset {
		all, err := st.Datasets(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(all, func(d store.Dataset) bool { return d.Name == name }); i >= 0 {
			return all[i]
		}
		return store.Dataset{}
	}
	check := func(r *sample.Run) {
		t.Helper()
		items := 0
		for f, n := range r.Counts {
			if f != feed.Tracks {
				items += n
			}
		}
		until(t, "all files", func() bool { d := set(); return int(d.Measurements) >= items && int(d.Tracks) >= r.Counts[feed.Tracks] })
		var n, ids uint64
		if err := st.Conn.QueryRow(ctx, "SELECT count(), uniqExact(id) FROM items WHERE dataset = ?", name).Scan(&n, &ids); err != nil {
			t.Fatal(err)
		}
		if int(n) != items || ids != n {
			t.Errorf("%d items, %d different; want %d", n, ids, items)
		}
		if d := set(); int(d.Tracks) != r.Counts[feed.Tracks] {
			t.Errorf("%d track points, want %d", d.Tracks, r.Counts[feed.Tracks])
		}
	}

	r, err := sample.New(ctx, obj, root+"/"+name)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Stopped at any moment of taking up a run, it never leaves one that looks as if
	// a person took it off the list, or like a recording of that name.
	must(r.Clock(sample.Start, "running"))
	for i := range 12 {
		stop := watching(feed.Out)
		time.Sleep(300*time.Millisecond + time.Duration(i)*40*time.Millisecond)
		stop()
		known, err := st.Runs(ctx)
		must(err)
		if r, ok := known[name]; ok && r.Identity != "" && set().Name == "" || !ok && set().Name != "" {
			t.Fatalf("known: %v %+v; in the list: %+v", ok, r, set())
		}
		must(st.Delete(ctx, name))
		must(st.ForgetRun(ctx, name))
	}
	stop := watching(feed.Out)
	for m := range 12 {
		must(r.Minute(m, 200, "running"))
		if m == 3 || m == 8 { // in the middle of things
			stop()
			stop = watching(feed.Out)
		}
	}
	check(r)
	if d := set(); d.Status != "running" || !d.Run || !d.From.Equal(sample.Start) {
		t.Errorf("%+v", d)
	}
	must(r.Truth(sample.Start.Add(12 * time.Minute)))
	must(r.Clock(sample.Start.Add(12*time.Minute), "done"))
	until(t, "the truth", func() bool { d := set(); return d.Status == "ready" && d.Truth == 60*12 })

	// What came in is what was written.
	w := store.ItemFilter{Feeds: []string{feed.Classification}, Window: store.Window{From: sample.Start.Add(-24 * time.Hour), To: sample.Start.Add(time.Hour)}}
	world := store.View{Level: 8, W: 256, H: 256}
	got, err := st.Items(ctx, name, world, w, 1, 100)
	if err != nil || len(got) == 0 || got[0].Length != 180 || got[0].Class == "" || got[0].Ref == "" {
		t.Fatal(got, err)
	}
	w.Known = sample.Start.Add(-time.Minute)
	if n, err := st.CountItems(ctx, name, world, w); err != nil || len(n) != 0 {
		t.Errorf("nothing had arrived by then, but got %v %v", n, err)
	}
	w.Known, w.ByArrival = time.Time{}, true
	w.Window = store.Window{From: sample.Start.Add(4 * time.Minute), To: sample.Start.Add(6 * time.Minute)}
	if n, err := st.CountItems(ctx, name, world, w); err != nil || n[feed.Classification] != 6 {
		t.Errorf("6 arrived in that time, but got %v %v", n, err)
	}
	if last, err := st.NewestItems(ctx, name, []string{feed.MTI, feed.Classification}, sample.Start.Add(5*time.Minute), true); err != nil ||
		last[feed.MTI] == 0 || last[feed.Classification] > sample.Start.Add(5*time.Minute).UnixMilli() {
		t.Errorf("the newest by the fifth minute: %v %v", last, err)
	}
	if ls, err := st.LinksTo(ctx, name, "E-00001", store.Window{From: sample.Start.Add(-24 * time.Hour), To: sample.Start.Add(time.Hour)}, 100); err != nil || len(ls) < 12 {
		t.Errorf("%d links, %v", len(ls), err)
	}

	// Another tracker's tracks can be shown in their place, and the first again.
	stop()
	stop = watching("other")
	until(t, "the tracks to go", func() bool { d := set(); return d.Tracks == 0 && int(d.Measurements) >= 12*200 })
	list, err := obj.List(ctx, root+"/"+name+"/out/tracks/")
	must(err)
	b, err := obj.Get(ctx, list[0].Key)
	must(err)
	must(obj.Put(ctx, strings.Replace(list[0].Key, "/out/", "/other/", 1), b))
	until(t, "the other track", func() bool { return set().Tracks == 1 })
	stop()
	stop = watching(feed.Out)
	check(r)

	// Started over, with less in it.
	must(obj.RemoveAll(ctx, root+"/"+name+"/"))
	time.Sleep(1100 * time.Millisecond) // times of files are whole seconds in S3
	r, err = sample.New(ctx, obj, root+"/"+name)
	must(err)
	must(r.Minute(0, 30, "running"))
	until(t, "the run to start over", func() bool { d := set(); return d.Status == "running" && d.Measurements > 0 && d.Truth == 0 })
	check(r)

	must(obj.RemoveAll(ctx, root+"/"+name+"/"))
	until(t, "the dataset to go", func() bool { return set().Name == "" })
	stop()
}

// What consistency checks beside a tracker write is followed with the run, and
// so is the simulator's own record of what it falsified.
func TestFollowQuality(t *testing.T) {
	ctx, st, obj := services(t)
	const root, name = "tests/quality", "quality-test"
	clean := func() {
		c := context.WithoutCancel(ctx)
		obj.RemoveAll(c, root+"/")
		st.Delete(c, name)
		st.ForgetRun(c, name)
	}
	clean()
	t.Cleanup(clean)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r, err := sample.New(ctx, obj, root+"/"+name)
	must(err)
	must(r.Minute(0, 30, "running"))
	put := func(key string, v any) {
		t.Helper()
		b, err := json.Marshal(v)
		must(err)
		must(obj.Put(ctx, root+"/"+name+"/"+key, b))
	}
	at := sample.Start.Add(30 * time.Second)
	const address = "212000001" // that the self reports of the sample give
	flagged := feed.TrackPoint{Track: wire.Track{ID: "T999", Issued: at.UnixMilli(), State: wire.State{T: at.UnixMilli(), Lon: 33, Lat: 34.2}},
		Names: []string{"AIS:" + address}, Warnings: []string{feed.CopiedID}, Status: "confirmed"}
	put("out/"+feed.Key(feed.Tracks, at, flagged.ID, "json"), flagged)
	finding := func(version int, issued time.Time, withdrawn bool) {
		t.Helper()
		f := feed.Finding{ID: "f-1", Version: version, Issued: issued, Kind: feed.CopiedID, Feed: feed.SelfReports, Source: "AIS:" + address,
			Entity: "T999", Prob: 0.8, Withdrawn: withdrawn, Detail: "two senders", Files: []string{"sel-000001"}, Lon: 33, Lat: 34.2}
		put("fusion/"+feed.Key("consistency", issued, fmt.Sprintf("%s_%d", f.ID, version), "json"), f)
	}
	trust := func(updated time.Time, v float64) {
		t.Helper()
		of := feed.Trust{Feed: feed.SelfReports, Claim: feed.ClaimIdentity, Trust: v, N: 10}
		put("fusion/trust.json", feed.TrustFile{Updated: updated, Feeds: []feed.Trust{of}, Sources: []feed.Trust{of},
			History: []feed.TrustAt{{T: updated, Feed: of.Feed, Claim: of.Claim, Trust: v, N: 10}}})
	}
	finding(1, at, false)
	trust(at, 0.9)
	put("truth/lies.json", []feed.Lie{{Entity: "E-00001", Kind: feed.CopiedID, From: at, Address: address}})
	put("truth/offsets.json", []feed.SensorOffset{{Feed: feed.MTI, Sensor: sample.Sensor, East: 100}})

	watching := func() (stop func()) {
		c, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { Watch(c, st, obj, root, feed.Out, time.Hour); close(done) }()
		return func() { cancel(); <-done }
	}
	stop := watching()
	defer func() { stop() }()

	findings := func() []feed.Finding {
		t.Helper()
		fs, err := st.Findings(ctx, name)
		must(err)
		return fs
	}
	docs := func(kind string) []store.Doc {
		t.Helper()
		d, err := st.Docs(ctx, name, kind)
		must(err)
		return d
	}
	until(t, "the findings, the trust and the truth", func() bool {
		return len(findings()) == 1 && len(docs(store.DocTrust)) == 1 && len(docs(store.DocLies)) == 1 && len(docs(store.DocOffsets)) == 1
	})
	if f := findings()[0]; f.Version != 1 || !f.Issued.Equal(at) || f.Source != "AIS:"+address || f.Entity != "T999" || len(f.Files) != 1 || f.Prob != float64(float32(0.8)) {
		t.Errorf("%+v", f)
	}

	// Tracks and self reports say what they send, to be matched with findings.
	window := store.Window{From: sample.Start.Add(-time.Hour), To: sample.Start.Add(time.Hour)}
	until(t, "the flagged track", func() bool {
		notes, err := st.TrackNotes(ctx, name, window)
		must(err)
		n := notes[flagged.ID]
		return slices.Equal(n.Warnings, []string{feed.CopiedID}) && slices.Equal(n.Addresses, []string{"AIS:" + address})
	})
	until(t, "the self report", func() bool {
		got, err := st.Senders(ctx, name, []string{address}, sample.Start.Add(time.Hour))
		must(err)
		return got[address].Item != ""
	})
	if got, err := st.FindSenders(ctx, name, "2120", sample.Start.Add(time.Hour), 5); err != nil || len(got) != 1 || got[0].Address != address {
		t.Errorf("found %+v %v", got, err)
	}
	if got, err := st.Senders(ctx, name, []string{address}, sample.Start.Add(-time.Hour)); err != nil || len(got) != 0 {
		t.Errorf("nothing had come by then: %+v %v", got, err)
	}

	// How many steps of simulated time have what was said then, of two at most.
	kept := func() int {
		t.Helper()
		d, err := st.TrustBefore(ctx, name, at.Add(time.Hour))
		must(err)
		return len(d)
	}

	// A finding is taken back, and more is known of the feed later on.
	finding(2, at.Add(time.Minute), true)
	trust(at.Add(20*time.Minute), 0.5)
	latest := func() (tf feed.TrustFile) {
		t.Helper()
		if d := docs(store.DocTrust); len(d) == 1 {
			must(json.Unmarshal(d[0].Body, &tf))
		}
		return tf
	}
	// Waiting for the step as well: it is stored after the file, and a watcher
	// that is stopped in between leaves it for the next.
	until(t, "the second version and the later trust", func() bool {
		return len(findings()) == 2 && latest().Updated.Equal(at.Add(20*time.Minute)) && kept() == 2
	})
	if fs := findings(); fs[0].Version != 1 || fs[1].Version != 2 || !fs[1].Withdrawn {
		t.Errorf("%+v", fs)
	}
	// What was said before is kept, to show what was known at a selected time.
	before, err := st.TrustBefore(ctx, name, at.Add(10*time.Minute))
	must(err)
	var old feed.TrustFile
	if len(before) == 0 || json.Unmarshal(before[0].Body, &old) != nil || !old.Updated.Equal(at) || len(old.History) != 0 {
		t.Errorf("by the tenth minute: %d files, %+v", len(before), old)
	}

	// Taken up again, the run holds it all once more, and what was said at
	// earlier times, which no file says any longer. The record of the lies is
	// read last, so when it is back all of it is.
	stop()
	must(st.ClearQuality(ctx, name))
	stop = watching()
	until(t, "the run to be taken up again", func() bool { return len(findings()) == 2 && len(docs(store.DocLies)) == 1 })
	if n := kept(); n != 2 {
		t.Errorf("%d files of trust are kept, want 2", n)
	}

	// A check that is run again from the start takes its findings with it, and
	// what it said before: whether this happens while the run is watched or not.
	for i, watched := range []bool{true, false} {
		if !watched {
			trust(at.Add(25*time.Minute), 0.4)
			until(t, "a later file", func() bool { return latest().Updated.Equal(at.Add(25 * time.Minute)) })
			stop()
		}
		must(obj.RemoveAll(ctx, root+"/"+name+"/fusion/"))
		updated := at.Add(time.Duration(i+1) * time.Minute)
		finding(1, at, false)
		trust(updated, 0.7)
		if !watched {
			stop = watching()
		}
		until(t, "the new start", func() bool {
			fs := findings()
			return len(fs) == 1 && fs[0].Version == 1 && latest().Updated.Equal(updated) && kept() == 1
		})
	}
}

// TestWriteSample makes a run to look at: VIZ_SAMPLE=runs/sample go test -run WriteSample ./internal/runs
func TestWriteSample(t *testing.T) {
	prefix := os.Getenv("VIZ_SAMPLE")
	if prefix == "" {
		t.Skip("set VIZ_SAMPLE to a prefix to run")
	}
	obj, err := objstore.Open(objstore.FromEnv())
	if err != nil {
		t.Fatal(err)
	}
	r, err := sample.New(t.Context(), obj, prefix)
	for m := 0; m < 90 && err == nil; m++ {
		err = r.Minute(m, 120, "running")
	}
	if err == nil {
		err = r.Truth(sample.Start.Add(90 * time.Minute))
	}
	if err == nil {
		err = r.Clock(sample.Start.Add(90*time.Minute), "done")
	}
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r.Counts)
	t.Log(string(b))
}

// The fusion's entities and fused tracks are followed with the run, each
// version once over restarts of the watcher, and go when their folder goes.
func TestFollowFusion(t *testing.T) {
	ctx, st, obj := services(t)
	const root, name = "tests/fusion", "fusion-test"
	clean := func() {
		c := context.WithoutCancel(ctx)
		obj.RemoveAll(c, root+"/")
		st.Delete(c, name)
		st.ForgetRun(c, name)
	}
	clean()
	t.Cleanup(clean)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	watching := func() (stop func()) {
		c, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { Watch(c, st, obj, root, feed.Out, time.Hour); close(done) }()
		return func() { cancel(); <-done }
	}
	prefix := root + "/" + name
	r, err := sample.New(ctx, obj, prefix)
	must(err)
	// Each minute: one more version of each of three entities, and a point of each fused track.
	fusion := func(m int) {
		at := sample.Start.Add(time.Duration(m)*time.Minute + 30*time.Second)
		for i := range 3 {
			id := fmt.Sprintf("F%06d", i+1)
			rec := feed.EntityRecord{Entity: id, Version: m + 1, Issued: at, Status: feed.EntityOpen, Domain: "maritime", FirstSeen: sample.Start, LastSeen: at,
				Parts: []feed.EntityPart{{Track: fmt.Sprintf("T%03d", i+1), From: sample.Start, To: at, Hits: m + 1, Prob: 1}}, Path: []feed.EntityPlace{{T: at.UnixMilli(), Lon: 34, Lat: 35}}}
			if i == 2 && m == 5 {
				rec.Status, rec.Into = feed.EntityMerged, "F000001"
			}
			b, err := json.Marshal(rec)
			must(err)
			must(obj.Put(ctx, prefix+"/fusion/"+feed.Key("entities", at, fmt.Sprintf("%s-v%04d", id, rec.Version), "json"), b))
			p := feed.TrackPoint{Track: wire.Track{ID: id, Issued: at.UnixMilli(), Kind: wire.Maritime, State: wire.State{T: at.UnixMilli(), Lon: 34, Lat: 35}}, Status: "confirmed"}
			for _, k := range []int{0, 6, 11, 15, 18, 20} {
				p.Cov[k] = 400
			}
			b, err = json.Marshal(p)
			must(err)
			must(obj.Put(ctx, prefix+"/fusion/"+feed.Key(feed.Tracks, at, fmt.Sprintf("%s-v%04d", id, rec.Version), "json"), b))
		}
	}
	count := func(q string) (n, distinct uint64) {
		must(st.Conn.QueryRow(ctx, q).Scan(&n, &distinct))
		return
	}
	stop := watching()
	for m := range 6 {
		must(r.Minute(m, 20, "running"))
		fusion(m)
		if m == 2 {
			stop()
			stop = watching()
		}
	}
	until(t, "all versions", func() bool {
		n, _ := count("SELECT count(), toUInt64(0) FROM entities WHERE dataset = '" + name + "'")
		return n >= 18
	})
	until(t, "the fused tracks", func() bool {
		n, _ := count("SELECT count(), toUInt64(0) FROM track_files WHERE dataset = '" + store.Fused(name) + "'")
		return n >= 18
	})
	if n, d := count("SELECT count(), uniqExact(entity, version) FROM entities WHERE dataset = '" + name + "'"); n != 18 || d != 18 {
		t.Errorf("%d versions stored, %d different; want 18", n, d)
	}
	found, err := st.FindEntities(ctx, name, "T003", time.Time{}, 10)
	if err != nil || len(found) != 1 || found[0].Status != feed.EntityMerged || found[0].Version != 6 {
		t.Errorf("found %+v, %v", found, err)
	}
	// The raw tracks are still the run's own, apart from the fused ones.
	if n, _ := count("SELECT count(), toUInt64(0) FROM track_files WHERE dataset = '" + name + "' AND startsWith(track, 'F')"); n != 0 {
		t.Errorf("%d fused points among the tracker's", n)
	}
	until(t, "marks of where it got to", func() bool {
		known, err := st.Runs(ctx)
		must(err)
		return known[name].EntityMark != "" && known[name].FusedMark != ""
	})

	// The fusion is run again from the start: what it wrote before goes.
	must(obj.RemoveAll(ctx, prefix+"/fusion/"))
	until(t, "the entities to go", func() bool {
		n, _ := count("SELECT count(), toUInt64(0) FROM entities WHERE dataset = '" + name + "'")
		f, _ := count("SELECT count(), toUInt64(0) FROM track_files WHERE dataset = '" + store.Fused(name) + "'")
		return n == 0 && f == 0
	})
	stop()
}
