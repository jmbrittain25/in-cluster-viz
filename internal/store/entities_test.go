package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// point is a point of a track of the tracker, issued 5 s after its time.
func point(track string, t time.Time, sources, withdrawn []string) (feed.TrackPoint, feed.File) {
	p := feed.TrackPoint{Track: wire.Track{ID: track, Issued: t.Add(5 * time.Second).UnixMilli(), Kind: wire.Maritime,
		State: wire.State{T: t.UnixMilli(), Lon: 10 + float64(t.Second())/1000, Lat: 50}}, Sources: sources, Withdrawn: withdrawn}
	id := fmt.Sprintf("%s-%d", track, t.Unix())
	return p, feed.File{Key: "tracks/" + id + ".json", ID: id, Available: time.UnixMilli(p.Issued)}
}

// The detections of a stretch of a track are the sources of its points, less
// those that a later point withdrew or that another track named later. The
// newest point that names a measurement decides, as the tracker had it by then.
func TestOwnedDetections(t *testing.T) {
	ctx, st, _ := services(t)
	const ds = "entities-test-owned"
	t.Cleanup(func() { st.Delete(context.WithoutCancel(ctx), ds) })
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	s := func(d int) time.Time { return t0.Add(time.Duration(d) * time.Second) }
	var ps []feed.TrackPoint
	var fs []feed.File
	add := func(p feed.TrackPoint, f feed.File) { ps, fs = append(ps, p), append(fs, f) }
	add(point("T1", s(0), []string{"m1"}, nil))
	add(point("T1", s(10), []string{"m2"}, nil))
	add(point("T1", s(20), []string{"m3"}, nil))
	add(point("T1", s(30), []string{"m4"}, nil))
	add(point("T2", s(40), []string{"m3"}, nil))            // m3 goes to another track
	add(point("T1", s(50), []string{"m5"}, []string{"m2"})) // m2 was not of T1 after all
	add(point("T1", s(60), nil, []string{"m4"}))
	add(point("T1", s(70), []string{"m4"}, nil)) // and m4 was, after all
	// A withdrawal counts only from the track that named it last.
	add(point("T1", s(80), []string{"m6"}, nil))
	add(point("T2", s(90), []string{"m6"}, nil))
	add(point("T1", s(100), nil, []string{"m6"}))
	// A track of the MHT that changes its mind about one detection and back, as
	// in the note of the mht branch: named, withdrawn, named, withdrawn.
	add(point("T9", s(0), []string{"m9"}, nil))
	add(point("T9", s(10), nil, []string{"m9"}))
	add(point("T9", s(20), []string{"m9"}, nil))
	add(point("T9", s(30), []string{"m10"}, []string{"m9"}))
	if err := st.SaveTrackPoints(ctx, ds, ps, fs); err != nil {
		t.Fatal(err)
	}
	whole := []Stretch{{Track: "T1", From: s(0), To: s(70)}}
	for _, c := range []struct {
		name string
		ps   []Stretch
		by   time.Time
		want []string
	}{
		{"as known now", whole, time.Time{}, []string{"m1", "m4", "m5"}},
		{"before the tracker changed its mind about m2", whole, s(52), []string{"m1", "m2", "m4"}},
		{"before m3 went to T2", whole, s(44), []string{"m1", "m2", "m3", "m4"}},
		{"only the start of the track", []Stretch{{Track: "T1", From: s(0), To: s(15)}}, time.Time{}, []string{"m1"}},
		{"the other track", []Stretch{{Track: "T2", From: s(0), To: s(90)}}, time.Time{}, []string{"m3", "m6"}},
		{"both", append([]Stretch{{Track: "T2", From: s(0), To: s(90)}}, whole...), time.Time{}, []string{"m1", "m3", "m4", "m5", "m6"}},
		{"the first to name m6, before the second did", []Stretch{{Track: "T1", From: s(75), To: s(85)}}, s(86), []string{"m6"}},
		{"a change of mind and back, and again", []Stretch{{Track: "T9", From: s(0), To: s(30)}}, time.Time{}, []string{"m10"}},
		{"while it held it the second time", []Stretch{{Track: "T9", From: s(0), To: s(30)}}, s(27), []string{"m9"}},
		{"while it had given it up", []Stretch{{Track: "T9", From: s(0), To: s(30)}}, s(17), nil},
	} {
		got, err := st.Owned(ctx, ds, c.ps, c.by)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}

	// Places of a stretch are only those within it.
	spots, err := st.Stretches(ctx, ds, []Stretch{{Track: "T1", From: s(10), To: s(30)}, {Track: "T2", From: s(0), To: s(10)}}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(spots["T1"]) != 3 || spots["T1"][0].T != s(10).UnixMilli() || spots["T1"][2].T != s(30).UnixMilli() || len(spots["T2"]) != 0 {
		t.Errorf("stretches gave %v", spots)
	}
}

// record is a made-up version of an entity.
func record(id string, version int, issued time.Time, status string, parts ...feed.EntityPart) feed.EntityRecord {
	r := feed.EntityRecord{Entity: id, Version: version, Issued: issued, Status: status, Domain: "maritime", Parts: parts,
		Classes: []feed.Guess{{Name: "cargo", Prob: 0.8}}}
	if len(parts) > 0 {
		r.FirstSeen, r.LastSeen = parts[0].From, parts[len(parts)-1].To
		r.Path = []feed.EntityPlace{{T: r.FirstSeen.UnixMilli(), Lon: 10, Lat: 50}, {T: r.LastSeen.UnixMilli(), Lon: 10.1, Lat: 50.1}}
	}
	return r
}

func saveRecords(t *testing.T, st *Store, ds string, recs ...feed.EntityRecord) {
	t.Helper()
	var bodies [][]byte
	var files []feed.File
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, b)
		files = append(files, feed.File{Key: feed.Key("fusion/entities", r.Issued, fmt.Sprintf("%s-v%04d", r.Entity, r.Version), "json")})
	}
	if err := st.SaveEntities(t.Context(), ds, recs, bodies, files); err != nil {
		t.Fatal(err)
	}
}

func ids(es []Entity) string {
	var out []string
	for _, e := range es {
		out = append(out, fmt.Sprintf("%s.%d", e.Entity, e.Version))
	}
	return strings.Join(out, " ")
}

// Entities are found by their ID, name, address and the tracks they hold, as
// believed at a moment: by the newest version issued by then.
func TestFindEntities(t *testing.T) {
	ctx, st, _ := services(t)
	const ds = "entities-test-find"
	t.Cleanup(func() { st.Delete(context.WithoutCancel(ctx), ds) })
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	m := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	part := func(track string, from, to int) feed.EntityPart {
		return feed.EntityPart{Track: track, From: m(from), To: m(to), Hits: 3, Prob: 1}
	}
	a1 := record("F000001", 1, m(5), feed.EntityOpen, part("T0000001", 0, 4))
	a1.Name, a1.Address = "Northern Star", "AIS:237000001"
	a2 := record("F000001", 2, m(20), feed.EntityOpen, part("T0000001", 0, 4), part("T0000009", 6, 19))
	a2.Name, a2.Address = a1.Name, a1.Address
	a2.MergedFrom = []string{"F000002"}
	b1 := record("F000002", 1, m(10), feed.EntityOpen, part("T0000009", 6, 9))
	b2 := record("F000002", 2, m(20), feed.EntityMerged, part("T0000009", 6, 19))
	b2.Into = "F000001"
	saveRecords(t, st, ds, a1, a2, b1, b2)
	// The same again, as a watcher that starts over might: still one of each.
	saveRecords(t, st, ds, b2)

	for _, c := range []struct {
		text string
		at   time.Time
		want string
	}{
		{"F000001", time.Time{}, "F000001.2"},
		{"f000002", time.Time{}, "F000002.2"},
		{"northern", m(6), "F000001.1"},
		{"237000001", time.Time{}, "F000001.2"},
		// The track is in both; the merged one comes last.
		{"T0000009", time.Time{}, "F000001.2 F000002.2"},
		{"T0000009", m(12), "F000002.1"},
		{"T0000001", m(1), ""}, // nothing was believed yet
	} {
		got, err := st.FindEntities(ctx, ds, c.text, c.at, 10)
		if err != nil {
			t.Fatal(err)
		}
		if ids(got) != c.want {
			t.Errorf("%q at %v: %q, want %q", c.text, c.at.Format("15:04"), ids(got), c.want)
		}
	}
	of, err := st.EntitiesOfTrack(ctx, ds, "T0000009", m(25))
	if err != nil || ids(of) != "F000001.2 F000002.2" {
		t.Errorf("entities of a track: %q, %v", ids(of), err)
	}
	vs, err := st.EntityVersions(ctx, ds, "F000002")
	if err != nil || ids(vs) != "F000002.1 F000002.2" || vs[1].Into != "F000001" || vs[1].Status != feed.EntityMerged {
		t.Errorf("versions: %q %+v, %v", ids(vs), vs, err)
	}
	at, err := st.EntitiesAt(ctx, ds, []string{"F000001", "F000002"}, m(15))
	if err != nil || ids(at) != "F000001.1 F000002.1" {
		t.Errorf("as believed at 10:15: %q, %v", ids(at), err)
	}
	n, v, err := st.CountEntities(ctx, ds)
	if err != nil || n != 2 || v != 4 {
		t.Errorf("counted %d entities and %d versions, %v", n, v, err)
	}
	body, err := st.EntityBody(ctx, ds, "F000001", 2)
	var back feed.EntityRecord
	if err == nil {
		err = json.Unmarshal(body, &back)
	}
	if err != nil || len(back.Parts) != 2 || back.MergedFrom[0] != "F000002" {
		t.Errorf("body: %+v, %v", back, err)
	}
	if got := vs[0].Parts; len(got) != 1 || got[0] != "T0000009#0" {
		t.Errorf("parts of the summary: %v", got)
	}
}

// The files of an entity are the detections of its stretches, the self
// reports of its address while it was seen, and the files it names.
func TestItemsOfEntity(t *testing.T) {
	ctx, st, _ := services(t)
	const ds = "entities-test-items"
	t.Cleanup(func() { st.Delete(context.WithoutCancel(ctx), ds) })
	t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	s := func(d int) time.Time { return t0.Add(time.Duration(d) * time.Second) }
	var ps []feed.TrackPoint
	var fs []feed.File
	for i, src := range [][]string{{"d1"}, {"d2"}, {"d3"}} {
		p, f := point("T1", s(10*i), src, nil)
		ps, fs = append(ps, p), append(fs, f)
	}
	if err := st.SaveTrackPoints(ctx, ds, ps, fs); err != nil {
		t.Fatal(err)
	}
	item := func(fd, id string, at int) Item {
		return Item{Feed: fd, ID: id, Collected: s(at), Available: s(at + 2), Located: true, Lon: 10, Lat: 50, Key: id}
	}
	r1, r2, r3 := item(feed.SelfReports, "r1", 5), item(feed.SelfReports, "r2", 500), item(feed.SelfReports, "r3", 8)
	r1.Level, r1.Address, r2.Level, r2.Address, r3.Level, r3.Address = "AIS", "237000001", "AIS", "237000001", "ADS-B", "237000001"
	all := []Item{item(feed.MTI, "d1", 0), item(feed.MTI, "d2", 10), item(feed.MTI, "d3", 20), item(feed.MTI, "d4", 25),
		r1, r2, r3, item(feed.Signals, "s1", 15), item(feed.Signals, "s2", 16)}
	if err := st.InsertItems(ctx, ds, all); err != nil {
		t.Fatal(err)
	}
	f := EntityFiles{Stretches: []Stretch{{Track: "T1", From: s(0), To: s(10)}}, System: "AIS", Address: "237000001",
		From: s(0), To: s(20), IDs: []string{"s1"}}
	got, err := st.ItemsOfEntity(ctx, ds, f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range got {
		names = append(names, m.ID)
	}
	if want := "d1 r1 d2 s1"; strings.Join(names, " ") != want {
		t.Errorf("files %q, want %q", strings.Join(names, " "), want)
	}
	// As known at a moment: only what had come.
	f.By = s(8)
	got, err = st.ItemsOfEntity(ctx, ds, f)
	if err != nil || len(got) != 2 || got[0].ID != "d1" || got[1].ID != "r1" {
		t.Errorf("by 10:00:08: %+v, %v", got, err)
	}
}
