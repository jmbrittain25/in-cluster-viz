package server

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// What changed with each version is told in words, with links to the other
// entities that it names.
func TestEntityChanges(t *testing.T) {
	at := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	v := func(n int, status string, tracks ...string) store.Entity {
		e := store.Entity{Entity: "F000001", Version: n, Issued: at.Add(time.Duration(n) * time.Minute), Status: status, Tracks: tracks, Class: "cargo", Prob: .8}
		for _, t := range tracks {
			e.Parts = append(e.Parts, t+"#0")
		}
		return e
	}
	first := v(1, feed.EntityOpen, "T1")
	more := v(2, feed.EntityOpen, "T1")
	joined := v(3, feed.EntityOpen, "T1", "T2")
	merged := v(4, feed.EntityMerged, "T1", "T2")
	merged.Into = "F000009"
	undone := v(5, feed.EntityOpen, "T1", "T2")
	undone.SplitFrom = "F000009" // as the fusion says it too
	dormant := v(6, feed.EntityDormant, "T1", "T2")
	again := v(7, feed.EntityOpen, "T1", "T2", "T3")
	again.MergedFrom, again.Address, again.Warnings = []string{"F000004"}, "AIS:237000001", []string{"false_position"}
	split := v(8, feed.EntityOpen, "T1", "T3")
	split.SplitOff, split.Address = []string{"F000005"}, again.Address
	child := v(1, feed.EntityOpen, "T2")
	child.SplitFrom = "F000001"

	for _, c := range []struct {
		a, b    *store.Entity
		want    string
		links   []string
		notable bool
	}{
		{nil, &first, "First seen, in T1", nil, true},
		{nil, &child, "First seen, in T2 · Split off from F000001", []string{"F000001"}, true},
		{&first, &more, "More detections or reports", nil, false},
		{&more, &joined, "Joined track T2", nil, true},
		{&joined, &merged, "Merged into F000009", []string{"F000009"}, true},
		{&merged, &undone, "Its merge with F000009 was undone", []string{"F000009"}, true},
		{&undone, &dormant, "Dormant: not seen for longer than it may be", nil, true},
		{&dormant, &again, "Seen again · Took in F000004 · Joined track T3 · Matched to AIS:237000001 · Doubted: false position", []string{"F000004"}, true},
		{&again, &split, "Split off F000005 · Let go of track T2", []string{"F000005"}, true},
		{&more, &child, "Split off from F000001 · Joined track T2 · Let go of track T1", []string{"F000001"}, true},
	} {
		got, links, notable := changes(c.a, c.b)
		if strings.Join(got, " · ") != c.want || !slices.Equal(links, c.links) || notable != c.notable {
			t.Errorf("v%d: %q %v %v, want %q %v %v", c.b.Version, strings.Join(got, " · "), links, notable, c.want, c.links, c.notable)
		}
	}

	// Versions that only took in more are one row, unless one of them is shown.
	vs := []store.Entity{first, more, v(3, feed.EntityOpen, "T1"), v(4, feed.EntityOpen, "T1"), v(5, feed.EntityOpen, "T1", "T2"), v(6, feed.EntityOpen, "T1", "T2")}
	rows := history(vs, 5, at.Add(5*time.Minute+30*time.Second), false)
	var got []string
	for _, r := range rows {
		w := "v" + strconv.Itoa(r.Version)
		if r.Last != r.Version {
			w += "-" + strconv.Itoa(r.Last)
		}
		if r.Shown {
			w += "*"
		}
		if r.Later {
			w += "+"
		}
		got = append(got, w)
	}
	if want := "v1 v2-4 v5 v6*+"; strings.Join(got, " ") != want {
		t.Errorf("history rows %q, want %q", strings.Join(got, " "), want)
	}
}

// The place of an entity at a moment lies between the places of its path, and
// it has none long before or after it was seen.
func TestPlaceAt(t *testing.T) {
	at := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return at.Add(d).UnixMilli() }
	path := []feed.EntityPlace{{T: ms(0), Lon: 179.9, Lat: 10}, {T: ms(time.Minute), Lon: -179.9, Lat: 11}, {T: ms(3 * time.Minute), Lon: -179.7, Lat: 11}}
	for _, c := range []struct {
		d        time.Duration
		lon, lat float64
		ok       bool
	}{
		{30 * time.Second, 180, 10.5, true}, // across the date line, not around the world
		{2 * time.Minute, -179.8, 11, true},
		{-5 * time.Minute, 179.9, 10, true},
		{-11 * time.Minute, 0, 0, false},
		{14 * time.Minute, 0, 0, false},
	} {
		lon, lat, ok := placeAt(path, at.Add(c.d))
		if ok != c.ok || abs(lon-c.lon) > 1e-9 || abs(lat-c.lat) > 1e-9 {
			t.Errorf("at %v: %v %v %v, want %v %v %v", c.d, lon, lat, ok, c.lon, c.lat, c.ok)
		}
	}
	if s := between(at, at.Add(3*time.Hour)); s != "1 May 10:00:00 to 13:00:00" {
		t.Errorf("same day: %q", s)
	}
	if s := between(at, at.Add(30*time.Hour)); s != "1 May 10:00 to 2 May 16:00" {
		t.Errorf("two days: %q", s)
	}
}

func abs(f float64) float64 { return max(f, -f) }
