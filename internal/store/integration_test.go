package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// These tests need ClickHouse and S3: docker compose up -d clickhouse s3, then
// VIZ_INTEGRATION=1 go test ./internal/store
func services(t *testing.T) (context.Context, *Store, *objstore.Store) {
	if os.Getenv("VIZ_INTEGRATION") == "" {
		t.Skip("set VIZ_INTEGRATION=1 to run")
	}
	ctx := t.Context()
	st, err := Open(ctx, FromEnv())
	if err != nil {
		t.Fatal(err)
	}
	obj, err := objstore.Open(objstore.FromEnv())
	if err == nil {
		err = obj.EnsureBucket(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	return ctx, st, obj
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

const mapped = `
measurements:
  folder: detections
  format: CSVWithNames
  time: s
  angle: rad
  length: km
  frame: enu
  columns: {t: when, lon: x, lat: y, alt: h, cov_xx: see, cov_xy: sen, cov_yy: snn, cov_zz: suu, type: class, value: snr, sensor: src}
`

// A recording in someone else's layout loads through mapping.yaml, and the
// three ways of counting (raw rows, totals by minute, hour and six hours) agree.
func TestMappedRecording(t *testing.T) {
	ctx, st, obj := services(t)
	const name, prefix = "integration-test", "tests/integration"
	t.Cleanup(func() { st.Delete(context.WithoutCancel(ctx), name) })
	from := time.Date(2026, 3, 1, 22, 13, 20, 0, time.UTC)
	var csv strings.Builder
	csv.WriteString("when,x,y,h,see,sen,snn,suu,class,snr,src\n")
	type row struct{ t, lon, lat float64 }
	var rows []row
	for i := 0; i < 20000; i++ {
		f := float64(i)
		r := row{float64(from.Unix()) + f*3.7, math.Mod(f*7.3, 360) - 180, math.Mod(f*1.7, 160) - 80}
		rows = append(rows, r)
		kind := [3]string{"ground", "maritime", "air"}[i%3]
		for k, v := range []string{num(r.t), num(r.lon * geo.Deg), num(r.lat * geo.Deg), "0.5", "0.04", "0.01", "0.09", "0.01", kind, "12.5", "S" + num(float64(i%4))} {
			if k > 0 {
				csv.WriteByte(',')
			}
			csv.WriteString(v)
		}
		csv.WriteByte('\n')
	}
	for k, b := range map[string]string{"/mapping.yaml": mapped, "/detections/a.csv": csv.String()} {
		if err := obj.Put(ctx, prefix+k, []byte(b)); err != nil {
			t.Fatal(err)
		}
	}
	// Two copies of the service asked for the same load: one does it.
	other := make(chan error)
	go func() { other <- st.Load(ctx, obj, name, prefix, true, nil) }()
	if a, b := st.Load(ctx, obj, name, prefix, true, nil), <-other; errors.Is(a, ErrLoading) == errors.Is(b, ErrLoading) || a != nil && b != nil {
		t.Fatalf("one of two loads should go ahead: %v, %v", a, b)
	}
	// Loading again must not add the same file twice.
	if err := st.Load(ctx, obj, name, prefix, false, nil); err != nil {
		t.Fatal(err)
	}

	for _, v := range []View{
		{Level: 10, W: 1024, H: 1024},
		{Level: 11, X0: 1500, Y0: 300, W: 1200, H: 900}, // over the date line
		{Level: 14, X0: 8000, Y0: 5000, W: 700, H: 700},
	} {
		for _, w := range []Window{
			{from, from.Add(4 * time.Hour)},
			{from.Add(17*time.Minute + 3*time.Second), from.Add(3*time.Hour + 5*time.Second)},
			{from.Add(17*time.Minute + 3*time.Second), from.Add(19*time.Hour + 5*time.Second)},
			{from.Add(100 * time.Second), from.Add(110 * time.Second)},
		} {
			for _, f := range []Filter{{}, {Kinds: []wire.Kind{wire.Air, wire.Ground}}} {
				want := uint64(0)
				world := float64(v.World())
				for i, r := range rows {
					ms := int64(math.Round(r.t * 1000))
					if ms < w.From.UnixMilli() || ms >= w.To.UnixMilli() || (len(f.Kinds) > 0 && i%3 == 1) {
						continue
					}
					x := math.Mod(math.Floor(geo.MercX(r.lon)*world)-float64(v.X0)+2*world, world)
					y := math.Floor(geo.MercY(r.lat)*world) - float64(v.Y0)
					if x < float64(v.W) && y >= 0 && y < float64(v.H) {
						want++
					}
				}
				got, err := st.Count(ctx, name, v, w, f)
				if err != nil {
					t.Fatal(err)
				}
				// A point on a pixel edge may round either way.
				if d := math.Abs(float64(got) - float64(want)); d > 2 {
					t.Errorf("%+v %v: counted %d, expected %d", v, w, got, want)
				}
			}
		}
	}

	ms, err := st.Measurements(ctx, name, View{Level: 10, W: 1024, H: 1024}, Window{from, from.Add(time.Minute)}, Filter{}, 10, false)
	if err != nil || len(ms) == 0 {
		t.Fatal(ms, err)
	}
	if m := ms[0]; m.Alt != 500 || math.Abs(float64(m.EE)-4e4) > 50 || math.Abs(float64(m.EN)-1e4) > 50 || math.Abs(float64(m.NN)-9e4) > 50 || m.Value != 12.5 {
		t.Errorf("units or axes: %+v", m)
	}
}

func TestWorst(t *testing.T) {
	ctx, st, _ := services(t)
	const name = "test-worst"
	from := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	t.Cleanup(func() { st.Clear(context.Background(), name) })
	st.Clear(ctx, name)
	for i := range 2 {
		at := from.Add(time.Duration(i) * 10 * time.Minute)
		err := st.SaveScores(ctx, name, at, nil, []Match{{"T1", "O1", 5}, {"T2", "O2", float32(100 - i)}},
			[]Fault{{Fault: Missed, ID: "O3"}, {Fault: FalseTrack, ID: "T" + num(float64(3+i))}})
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Worst(ctx, name, 1)
	want := []Fault{{FarOff, "T2", from, 100}, {FalseTrack, "T3", from, 1}, {Missed, "O3", from, 2}}
	if err != nil || len(got) != len(want) {
		t.Fatal(got, err)
	}
	for i, w := range want {
		if g := got[i]; !g.T.Equal(w.T) || g.ID != w.ID || g.Fault != w.Fault || g.Value != w.Value {
			t.Errorf("%+v, want %+v", g, w)
		}
	}
}

// Two runs of a tracker over one simulated recording: each holds only its own
// tracks and takes the rest from the base.
func TestRecordingWithBase(t *testing.T) {
	ctx, st, obj := services(t)
	const name, base, run = "integration-run", "tests/base", "tests/run"
	t.Cleanup(func() { st.Delete(context.WithoutCancel(ctx), name) })
	put := func(key, text string) {
		t.Helper()
		if err := obj.Put(ctx, key, []byte(text)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { obj.Remove(context.WithoutCancel(ctx), key) })
	}
	rows := func(n int, extra string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, `{"t":"2026-03-01 00:00:%02d","lon":%d,"lat":10,"type":"air"%s}`+"\n", i, i, extra)
		}
		return b.String()
	}
	const js = "measurements: {format: JSONEachRow}\ntracks: {format: JSONEachRow}\ntruth: {format: JSONEachRow}\n"
	put(base+"/mapping.yaml", js)
	put(base+"/measurements/a.jsonl", rows(30, ""))
	put(base+"/truth/a.jsonl", rows(20, `,"object":"O1"`))
	put(base+"/tracks/a.jsonl", rows(10, `,"track":"old"`))
	put(run+"/mapping.yaml", js+"base: "+base+"\n")
	put(run+"/sensors/s.json", `[]`)
	check := func(tracks uint64, id string) {
		t.Helper()
		if err := st.Load(ctx, obj, name, run, false, nil); err != nil {
			t.Fatal(err)
		}
		d, err := st.Datasets(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range d {
			if x.Name == name && (x.Measurements != 30 || x.Truth != 20 || x.Tracks != tracks) {
				t.Errorf("%d measurements, %d truth, %d tracks; want 30, 20, %d", x.Measurements, x.Truth, x.Tracks, tracks)
			}
		}
		var got string
		if err := st.Conn.QueryRow(ctx, "SELECT arrayStringConcat(groupUniqArray(track)) FROM tracks WHERE dataset = ?", name).Scan(&got); err != nil || got != id {
			t.Errorf("tracks of %q, want %q (%v)", got, id, err)
		}
	}
	check(10, "old") // no tracks of its own yet
	put(run+"/tracks/b.jsonl", rows(7, `,"track":"new"`))
	check(7, "new")
	check(7, "new") // and again, with nothing new
	put(run+"/tracks/b.jsonl", rows(9, `,"track":"better"`))
	check(9, "better") // the same file, written again
	// The name of a run of the simulator is its own.
	if err := st.SaveRun(ctx, Run{Dataset: name, Stored: time.Now()}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.ForgetRun(context.WithoutCancel(ctx), name) })
	if err := st.Load(ctx, obj, name, run, false, nil); err == nil || !strings.Contains(err.Error(), "run of the simulator") {
		t.Errorf("loaded under the name of a run: %v", err)
	}
}

// The newest reports picked by the database are those found by going through
// all of them, which is what the map does when there are few.
func TestNewest(t *testing.T) {
	ctx, st, _ := services(t)
	const name = "integration-newest"
	clear := func() { st.Conn.Exec(context.WithoutCancel(ctx), "DELETE FROM tracks WHERE dataset = ?", name) }
	clear()
	t.Cleanup(clear)
	from := time.Date(2026, 3, 1, 5, 58, 0, 0, time.UTC) // the window crosses into another block
	// Some reports are issued late, and some tracks stop.
	if err := st.Conn.Exec(ctx, `INSERT INTO tracks (dataset, track, t, issued, kind, lon, lat)
		SELECT ?, 'T' || toString(number % 50), ? + INTERVAL intDiv(number, 50) * 7 SECOND AS at, at + INTERVAL number % 11 SECOND, 'air', number % 90, 10
		FROM numbers(2500) WHERE number % 50 < 40 OR number < 1000`, name, from); err != nil {
		t.Fatal(err)
	}
	for _, after := range []time.Duration{0, 100 * time.Second, 5 * time.Minute, 9 * time.Minute} {
		to := from.Add(after)
		since := to.Add(-3 * time.Minute)
		all, err := st.ReportsBetween(ctx, name, since, to)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]time.Time{}
		for _, r := range all {
			if !r.Issued.After(to) && r.T.After(want[r.ID]) {
				want[r.ID] = r.T
			}
		}
		got, err := st.Newest(ctx, name, since, to)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Errorf("after %v: %d tracks, want %d", after, len(got), len(want))
		}
		for _, r := range got {
			if !r.T.Equal(want[r.ID]) {
				t.Errorf("after %v: %s from %v, want %v", after, r.ID, r.T, want[r.ID])
			}
		}
		if after == 5*time.Minute && len(got) < 40 {
			t.Errorf("only %d tracks to compare", len(got))
		}
	}
}

// The point that ends a track has the time of its last measurement, before that
// of the point that said it was coasting. It is over all the same, and what is
// issued later does not count yet.
func TestTrackNotes(t *testing.T) {
	ctx, st, _ := services(t)
	const name = "integration-notes"
	clear := func() {
		st.Conn.Exec(context.WithoutCancel(ctx), "DELETE FROM track_files WHERE dataset = ?", name)
		st.Conn.Exec(context.WithoutCancel(ctx), "DELETE FROM tracks WHERE dataset = ?", name)
	}
	clear()
	t.Cleanup(clear)
	from := time.Date(2026, 3, 1, 5, 0, 0, 0, time.UTC)
	for _, p := range []struct {
		t, issued int // minutes
		status    string
	}{{10, 10, "confirmed"}, {15, 15, "coasting"}, {10, 40, "dropped"}} {
		at, issued := from.Add(time.Duration(p.t)*time.Minute), from.Add(time.Duration(p.issued)*time.Minute)
		if err := st.Conn.Exec(ctx, "INSERT INTO track_files (dataset, track, t, issued, id, status) VALUES (?, 'T1', ?, ?, ?, ?)", name, at, issued, p.status, p.status); err != nil {
			t.Fatal(err)
		}
		if err := st.Conn.Exec(ctx, "INSERT INTO tracks (dataset, track, t, issued, kind) VALUES (?, ?, ?, ?, 'ground')", name, p.status, at, issued); err != nil {
			t.Fatal(err)
		}
	}
	for minute, want := range map[int]string{12: "confirmed", 30: "coasting", 41: "dropped", 74: "dropped"} {
		to := from.Add(time.Duration(minute) * time.Minute)
		got, err := st.TrackNotes(ctx, name, Window{From: to.Add(-time.Hour), To: to})
		if err != nil || got["T1"].Status != want {
			t.Errorf("after %d min: %q, want %s (%v)", minute, got["T1"].Status, want, err)
		}
	}
	if ts, err := st.TrackStates(ctx, name, from.Add(30*time.Minute), time.Hour); err != nil || len(ts) != 2 {
		t.Errorf("%d tracks were known, want 2 (%v)", len(ts), err)
	}
}

// Many small files are loaded together, also when they do not all hold the same
// columns, and one that cannot be read is named.
func TestManySmallFiles(t *testing.T) {
	ctx, st, obj := services(t)
	const name, prefix = "integration-many", "tests/many"
	t.Cleanup(func() { st.Delete(context.WithoutCancel(ctx), name) })
	put := func(key, text string) {
		t.Helper()
		if err := obj.Put(ctx, prefix+key, []byte(text)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { obj.Remove(context.WithoutCancel(ctx), prefix+key) })
	}
	put("/mapping.yaml", "measurements: {format: CSVWithNames}\n")
	for i := range 130 {
		head, extra := "t,lon,lat,type", ""
		switch i % 3 {
		case 1:
			head, extra = "t,lon,lat,type,value", ",7"
		case 2: // in another order
			put(fmt.Sprintf("/measurements/date=2026-03-01/hour=%02d/%d.csv", i%24, i), fmt.Sprintf("lat,lon,t,type\n10,%d,2026-03-01 00:%02d:01,air\n10,%d,2026-03-01 00:%02d:02,air\n", i, i%60, i, i%60))
			continue
		}
		put(fmt.Sprintf("/measurements/date=2026-03-01/hour=%02d/%d.csv", i%24, i), fmt.Sprintf("%s\n2026-03-01 00:%02d:01,%d,10,air%s\n2026-03-01 00:%02d:02,%d,10,air%s\n", head, i%60, i, extra, i%60, i, extra))
	}
	put("/measurements/site a, b (1).csv", "t,lon,lat\n2026-03-01 00:00:01,5,10\n")
	if err := st.Load(ctx, obj, name, prefix, false, nil); err != nil {
		t.Fatal(err)
	}
	var n, valued, right uint64
	if err := st.Conn.QueryRow(ctx, "SELECT count(), countIf(value = 7), countIf(lat = 10) FROM measurements WHERE dataset = ?", name).Scan(&n, &valued, &right); err != nil {
		t.Fatal(err)
	}
	if n != 261 || valued != 2*43 || right != n {
		t.Errorf("%d rows, %d with a value, %d in the right place; want 261, 86, 261", n, valued, right)
	}
	put("/measurements/wrong.csv", "when,x,y\n1,2,3\n")
	if err := st.Load(ctx, obj, name, prefix, false, nil); err == nil || !strings.Contains(err.Error(), "wrong.csv") {
		t.Errorf("a file without the columns: %v", err)
	}
}
