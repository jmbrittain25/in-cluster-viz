package runs

import (
	"context"
	"encoding/json"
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
