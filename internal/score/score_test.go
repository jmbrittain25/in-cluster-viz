package score

import (
	"context"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

func at(id string, k wire.Kind, lon, lat float64) store.TrackState {
	return store.TrackState{ID: id, Kind: k, FullState: store.FullState{Lon: lon, Lat: lat}}
}

func TestMatch(t *testing.T) {
	truth := []wire.Truth{
		{Object: "near", Kind: wire.Air, Lon: 179.99, Lat: 10},
		{Object: "ship", Kind: wire.Maritime, Lon: 20, Lat: 10},
		{Object: "alone", Kind: wire.Air, Lon: 50, Lat: 50},
	}
	tracks := []store.TrackState{
		at("far", wire.Air, -179.95, 10), // 6.6 km, across the date line
		at("close", wire.Air, -179.99, 10),
		at("wrong type", wire.Air, 20, 10),
		at("too far", wire.Air, 50, 50.5),
	}
	got := match(tracks, truth, gate, nil)
	if len(got) != 1 || tracks[got[0].track].ID != "close" || truth[got[0].truth].Object != "near" {
		t.Fatalf("%+v", got)
	}
}

// Errors drawn from the stated covariance must fall inside 95% of the time.
func TestInside95(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	c := &tally{}
	const n = 20000
	s := store.FullState{Lon: 30, Lat: 60, Alt: 1000, Cov: geo.Cov3{4e4, 5e3, 0, 1e4, 0, 900}}
	for i := 0; i < n; i++ {
		// Cholesky factor of the horizontal block
		a, b, u := r.NormFloat64(), r.NormFloat64(), r.NormFloat64()*30
		e := 200 * a
		north := 25*a + math.Sqrt(1e4-625)*b
		lon, lat := geo.Step(s.Lon, s.Lat, e, north)
		c.add(math.Hypot(e, north), s, &wire.Truth{Lon: lon, Lat: lat, Alt: 1000 + float32(u)})
	}
	if f := float64(c.inside) / n; math.Abs(f-0.95) > 0.007 {
		t.Errorf("%.3f inside", f)
	}
}

// A ship tracker that states no uncertainty in height is judged on the map.
func TestInside95WithoutHeight(t *testing.T) {
	c := geo.Cov3{100, 0, 0, 400, 0, 0}
	for _, x := range []struct {
		d    geo.Vec3
		want bool
	}{{geo.Vec3{24, 0, 9}, true}, {geo.Vec3{25, 0, 0}, false}, {geo.Vec3{0, 48, 0}, true}, {geo.Vec3{0, 50, 0}, false}} {
		if got := inside95(x.d, c); got != x.want {
			t.Errorf("%v: %v", x.d, got)
		}
	}
	if inside95(geo.Vec3{1, 1, 1}, geo.Cov3{}) {
		t.Error("no covariance at all counts as inside")
	}
}

func TestMoments(t *testing.T) {
	from := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	for _, x := range []struct {
		long  time.Duration
		n     int
		least time.Duration
	}{
		{10*time.Minute - time.Second, 8, 2 * time.Minute},
		{time.Hour - time.Second, 22, 10 * time.Minute},
		{72*time.Hour - time.Second, 446, 10 * time.Minute},
	} {
		got := moments(from, from.Add(x.long))
		if first := got[0].Sub(from); len(got) != x.n || first < x.least || first > x.least+11*time.Minute {
			t.Errorf("%v: %d moments, the first after %v; want %d, from %v on", x.long, len(got), first, x.n, x.least)
		}
		// A tracker that reports every so many minutes is seen at every age of its reports.
		for _, every := range []int{2, 3, 5, 10} {
			ages := map[int]bool{}
			for _, at := range got {
				ages[at.Minute()%every] = true
			}
			if len(got) >= every && len(ages) != every {
				t.Errorf("%v: reports every %d minutes are only seen at the ages %v", x.long, every, ages)
			}
		}
	}
}

// Tracks of a run report at any second, and its truth comes on the minute. All
// projections for one minute share a look, and it finds the state just before.
func TestLookAt(t *testing.T) {
	at := time.Date(2027, 1, 4, 3, 10, 0, 0, time.UTC)
	run := &Scorer{Seen: func(context.Context, time.Time) (map[string]time.Time, error) { return nil, nil }}
	for _, s := range []time.Duration{0, 1, 30, 58} {
		if got := run.lookAt(at.Add(s * time.Second)); !got.Equal(at) {
			t.Errorf("%d s past the minute it looks at %v", s, got)
		}
	}
	if got := new(Scorer).lookAt(at.Add(30 * time.Second)); !got.Equal(at.Add(31 * time.Second)) {
		t.Errorf("a recording may have truth at any time, but it looks at %v", got)
	}
}

// A track whose ellipse reaches beyond the distance of a match claims no place.
func TestVague(t *testing.T) {
	for _, x := range []struct {
		c    geo.Cov3
		want bool
	}{{geo.Cov3{4e6, 0, 0, 4e6}, false}, {geo.Cov3{4.5e6, 0, 0, 1}, true}, {geo.Cov3{2.5e6, 2.4e6, 0, 2.5e6}, true}, {geo.Cov3{2.5e6, 0, 0, 2.5e6}, false}} {
		if got := vague(x.c); got != x.want {
			t.Errorf("%v: %v", x.c, got)
		}
	}
}
