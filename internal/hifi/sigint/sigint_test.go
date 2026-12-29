package sigint

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var start = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

func newEnv(t testing.TB, scale float64) hifi.Env {
	c := world.Defaults()
	c.Seed, c.Start, c.Scale = 1, start, scale
	w, err := world.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return hifi.Env{Seed: 1, Start: start, End: start.Add(72 * time.Hour), World: w}
}

// The same seed gives the same files; none is available before it is collected.
func TestRepeats(t *testing.T) {
	run := func() (out []string) {
		env := newEnv(t, 0.3)
		s, err := New(env, Defaults())
		if err != nil {
			t.Fatal(err)
		}
		for range 3600 {
			s.Step(context.Background(), func(it hifi.Item) {
				if it.Header.Available.Before(it.Header.Collected) {
					t.Error("available before it is collected")
				}
				b, err := it.Data()
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, string(b))
			})
			env.World.Step()
		}
		return
	}
	a, b := run(), run()
	if len(a) == 0 || !slices.Equal(a, b) {
		t.Errorf("%d and %d files, not the same", len(a), len(b))
	}
}

// What comes out, held against the truth at the moment of collection.
func TestAgainstTruth(t *testing.T) {
	env := newEnv(t, 1)
	s, err := New(env, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]int{}
	for i, e := range env.World.Entities() {
		byID[e.ID] = i
	}
	type tally struct{ n, in, nees float64 }
	fixes := map[bool]*tally{false: {}, true: {}} // by whether it flies
	var bear tally
	right, guesses, delays := 0.0, 0.0, []float64{}
	var spent time.Duration
	const hours = 3
	for range hours * 3600 {
		t0 := time.Now()
		var got []hifi.Item
		if err := s.Step(context.Background(), func(it hifi.Item) { got = append(got, it) }); err != nil {
			t.Fatal(err)
		}
		spent += time.Since(t0)
		for _, it := range got {
			b, _ := it.Data()
			v, err := feed.Decode(feed.Signals, b)
			if err != nil {
				t.Fatal(err)
			}
			f := v.(*feed.Signal)
			delays = append(delays, f.Available.Sub(f.Collected).Minutes())
			if len(f.Region) < 3 {
				t.Fatal("no region")
			}
			if it.Note == "spurious" {
				continue
			}
			i := byID[it.Entities[0]]
			st := env.World.States()[i]
			if env.World.Entities()[i].Class.ID == "car" && env.World.Entities()[i].Persona == world.Civil {
				t.Fatal("a car was heard")
			}
			if el, _, _ := space.Elevation(st.Pos, f.Platform.Pos); el < 7.9 {
				t.Fatalf("heard at %.1f degrees elevation", el)
			}
			if len(f.Emitters) > 0 {
				guesses++
				if f.Emitters[0].Name == strings.Fields(it.Note)[0] {
					right++
				}
			}
			switch f.Level {
			case geolocation:
				c := f.Position.ENU()
				e, n := geo.Offset(st.Lon, st.Lat, f.Position.Lon, f.Position.Lat)
				x := (c[3]*e*e - 2*c[1]*e*n + c[0]*n*n) / (c[0]*c[3] - c[1]*c[1])
				y := fixes[st.Domain == wire.Air]
				y.n, y.nees = y.n+1, y.nees+x
				if x < 5.991 {
					y.in++
				}
			case bearing:
				lon, lat, _ := geo.FromECEF(f.Platform.Pos)
				d := math.Mod(f.Bearing.Azimuth-geo.Bearing(lon, lat, st.Lon, st.Lat)/geo.Deg+900, 360) - 180
				bear.n, bear.nees = bear.n+1, bear.nees+d*d/f.Bearing.Sigma/f.Bearing.Sigma
			}
		}
		env.World.Step()
	}
	slices.Sort(delays)
	at := func(p float64) float64 { return delays[int(p*float64(len(delays)-1))] }
	t.Logf("%d files, %.2f a second; %v a step; delay in minutes: least %.0f, median %.0f, 95%% %.0f, most %.0f", len(delays), float64(len(delays))/hours/3600, spent/hours/3600, at(0), at(0.5), at(0.95), at(1))
	t.Logf("first guess right %.1f%%; bearings %.0f, mean square error/sigma %.2f", 100*right/guesses, bear.n, bear.nees/bear.n)
	for air, y := range fixes {
		t.Logf("flying %v: %.0f positions, %.1f%% within the 95%% ellipse, NEES %.2f", air, y.n, 100*y.in/y.n, y.nees/y.n)
	}
	if y := fixes[false]; y.n < 100 || y.in/y.n < 0.93 || y.in/y.n > 0.985 {
		t.Error("surface emitters: the ellipses are not honest")
	}
	if y := fixes[true]; y.n < 100 || y.in/y.n < 0.88 {
		t.Error("flying emitters: the ellipses are not honest")
	}
	if at(0.5) < 10 || at(1) > 24*60 {
		t.Error("the delay should be minutes to hours")
	}
	if m := bear.nees / bear.n; m < 0.6 || m > 1.8 { // the few passes share their boresight errors
		t.Error("bearing errors do not fit their sigma")
	}
}

// Silent owners are never heard, and a radar truck only while it stands.
func TestUse(t *testing.T) {
	env := newEnv(t, 0.01)
	run := func(c string, p world.Persona, silent bool, phase string, v float64) (on int) {
		e := Emitter{ID: "x", Kind: map[string]string{"ship": MarineX, "radar": AirSurveillance}[c], Modes: make([]Mode, 3), Silent: silent}
		u := unit{Emitter: e, persona: p, kind: wire.Ground, rng: env.Rand(c + phase)}
		s := world.State{Domain: map[string]wire.Kind{"ship": wire.Maritime, "radar": wire.Ground}[c], Phase: phase, VE: v, Site: -1}
		for i := range 40 * 86400 {
			if u.step(int64(i), &s); u.on {
				on++
			}
		}
		return on * 100 / (40 * 86400)
	}
	for _, c := range []struct {
		class  string
		p      world.Persona
		silent bool
		phase  string
		v      float64
		lo, hi int
	}{
		{"ship", world.Civil, false, "underway", 8, 93, 99},
		{"ship", world.Civil, false, "berthed", 0, 0, 8},
		{"ship", world.Covert, false, "underway", 8, 5, 15},
		{"ship", world.Covert, true, "underway", 8, 0, 0},
		{"radar", world.Military, false, "driving", 12, 0, 0},
		{"radar", world.Military, false, "parked", 0, 0, 0},
		{"ship", world.Civil, false, "away", 8, 0, 0},
		{"radar", world.Military, false, "halted", 0, 35, 55},
	} {
		if got := run(c.class, c.p, c.silent, c.phase, c.v); got < c.lo || got > c.hi {
			t.Errorf("%s %s %s: on %d%% of the time, want %d to %d", c.p, c.class, c.phase, got, c.lo, c.hi)
		}
	}
}

// IDs must not tell which entity a signal comes from.
func TestIDsHideEntities(t *testing.T) {
	env := newEnv(t, 1)
	s, err := New(env, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	up, pairs := 0, 0
	var last hifi.Item
	for range 2400 {
		s.Step(context.Background(), func(it hifi.Item) {
			if len(it.Entities) == 0 {
				return
			}
			if len(last.Entities) > 0 && it.Header.Sensor == last.Header.Sensor && it.Header.Collected.Equal(last.Header.Collected) {
				pairs++
				if it.Entities[0] > last.Entities[0] {
					up++
				}
			}
			last = it
		})
		env.World.Step()
	}
	if share := float64(up) / float64(pairs); pairs < 50 || share < 0.3 || share > 0.7 {
		t.Errorf("in %.2f of %d pairs the entity number rises with the ID", share, pairs)
	}
}
