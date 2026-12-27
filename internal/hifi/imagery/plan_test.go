package imagery

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

func testEnv(t testing.TB, days int) hifi.Env {
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	c := world.Defaults()
	c.Seed, c.Start, c.Scale = 1, start, 0.05
	w, err := world.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return hifi.Env{Seed: 1, Start: start, End: start.Add(time.Duration(days) * 24 * time.Hour), World: w}
}

func manySites() (o []world.Site) {
	r := rand.New(rand.NewPCG(1, 1))
	for i := range 75 {
		s := world.Site{Num: i, ID: fmt.Sprintf("S-%02d", i), Name: fmt.Sprint("Site ", i), Kind: []world.SiteKind{world.Port, world.Airfield, world.Ground}[i%3],
			Lon: 23 + 13*r.Float64(), Lat: 31 + 9*r.Float64(), Radius: 1500}
		for range 20 {
			s.Slots = append(s.Slots, world.Slot{Kind: "stand", E: 1500 * (r.Float64() - 0.5), N: 900 * (r.Float64() - 0.5), MaxLength: 40})
		}
		o = append(o, s)
	}
	return
}

// Three days of planning: enough images, each when the satellite really sees the
// place within its limits, by daylight for a camera, with time to turn between two.
func TestPlan(t *testing.T) {
	env := testEnv(t, 3)
	cfg := Defaults()
	s, err := New(env, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := newPlanner(env, cfg, s.sats, manySites())
	published := map[string]int{}
	var taken []*task
	status := map[string]int{}
	var longest time.Duration
	for now := env.Start; now.Before(env.End); now = now.Add(time.Second) {
		if now.Sub(env.Start)%space.OrbitEvery == 0 {
			for _, x := range s.sats {
				if err := x.Renew(now); err != nil {
					t.Fatal(err)
				}
			}
		}
		began := time.Now()
		for _, k := range p.step(now) {
			w := k.wire
			if w.Version != published[w.ID]+1 {
				t.Fatalf("%s goes from version %d to %d", w.ID, published[w.ID], w.Version)
			}
			published[w.ID] = w.Version
			status[w.Status]++
			if w.Version > 1 && w.Status == "planned" {
				status["changed"]++
			}
			if k.adHoc {
				status["ad hoc"]++
			}
		}
		longest = max(longest, time.Since(began))
		for _, k := range p.due(now) {
			taken = append(taken, k)
			if k.at.Before(k.wire.Start) || k.at.After(k.wire.End) || k.wire.Status != "planned" {
				t.Errorf("%s is taken at %v, planned %v to %v, %s", k.wire.ID, k.at, k.wire.Start, k.wire.End, k.wire.Status)
			}
			st := k.need.site
			pos, vel := k.sat.At(k.at)
			l := lookAt(geo.ToECEF(st.Lon, st.Lat, 0), pos, vel)
			inc := 90 - l.elevation/geo.Deg
			if inc > k.sat.MaxAngle+0.1 || inc < k.sat.MinAngle-0.1 {
				t.Errorf("%s: incidence %.1f with %s", k.wire.ID, inc, k.sat.Name)
			}
			sun, _ := space.Sun(st.Lon, st.Lat, k.at)
			if k.sat.kind == optical && sun < 11.5 {
				t.Errorf("%s: a camera with the sun at %.1f", k.wire.ID, sun)
			}
			if k.sat.kind == sar {
				// The radar looks to the side: the line of sight is square to the path.
				los := geo.ToECEF(st.Lon, st.Lat, 0).Sub(pos)
				if c := math.Abs(los.Dot(vel)) / los.Norm() / vel.Norm(); c > 0.12 {
					t.Errorf("%s: squint %.1f degrees", k.wire.ID, math.Asin(c)/geo.Deg)
				}
			}
		}
	}
	bySat := map[string][]*task{}
	kinds := map[string]int{}
	for _, k := range taken {
		bySat[k.sat.Name] = append(bySat[k.sat.Name], k)
		kinds[k.sat.kind]++
	}
	for n, ks := range bySat {
		for i := range ks[1:] {
			if gap := ks[i+1].at.Sub(ks[i].at).Seconds(); gap < 7 {
				t.Errorf("%s takes two images within %.1f s", n, gap)
			}
		}
	}
	t.Log(len(taken), "images", kinds, status, "of", len(published), "tasks; longest plan", longest)
	if len(taken) < 150 || len(taken) > 330 || kinds[optical] < 40 || kinds[sar] < 40 || status["cancelled"] < 5 || status["changed"] < 1 {
		t.Error("the plan is not what it should be")
	}
}

func TestDelay(t *testing.T) {
	s, err := New(testEnv(t, 1), Defaults(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var h []float64
	for i := range 20000 {
		h = append(h, s.delay([]int{1, 2, 3, 3, 4, 5}[i%6]).Hours())
	}
	slices.Sort(h)
	q := func(p float64) float64 { return h[int(p*float64(len(h)))] }
	t.Logf("10%% %.1f h, median %.1f h, 99%% %.1f h", q(0.1), q(0.5), q(0.99))
	if q(0.1) < 2 || q(0.1) > 4 || q(0.5) < 7 || q(0.5) > 9 || q(0.99) < 36 || q(0.99) > 60 {
		t.Error("delays are not hours to days")
	}
}
