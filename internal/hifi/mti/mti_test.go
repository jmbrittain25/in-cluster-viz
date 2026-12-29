package mti

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var start = time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)

func newSystem(t testing.TB, scale float64, change func(*Config)) (*System, *world.World) {
	t.Helper()
	wc := world.Defaults()
	wc.Seed, wc.Start, wc.Scale = 1, start, scale
	w, err := world.New(wc)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	if change != nil {
		change(&cfg)
	}
	s, err := New(hifi.Env{Seed: 1, Start: start, End: start.Add(72 * time.Hour), World: w}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, w
}

// collect runs for some seconds and hands over every file with the truth.
func collect(t testing.TB, s *System, w *world.World, seconds int, use func(it hifi.Item, d *feed.Detection, truth []world.State)) {
	t.Helper()
	for range seconds {
		now := w.Now()
		err := s.Step(context.Background(), func(it hifi.Item) {
			b, err := it.Data()
			if err != nil {
				t.Fatal(err)
			}
			d := new(feed.Detection)
			if err := json.Unmarshal(b, d); err != nil {
				t.Fatalf("%v in %s", err, b)
			}
			if !d.Available.After(d.Collected) || d.Available.Before(now) || d.Available.Sub(d.Collected) > 31*time.Second {
				t.Errorf("collected %v, available %v", d.Collected, d.Available)
			}
			if d.Header != it.Header {
				t.Errorf("header in the file %+v differs from %+v", d.Header, it.Header)
			}
			var truth []world.State
			for i := range w.Entities() {
				for _, id := range it.Entities {
					if w.Entities()[i].ID == id {
						truth = append(truth, w.States()[i].After(d.Collected.Sub(now).Seconds()))
					}
				}
			}
			use(it, d, truth)
		})
		if err != nil {
			t.Fatal(err)
		}
		w.Step()
	}
}

func solve(c geo.Cov3, e geo.Vec3) float64 {
	inv := invert([3][3]float64{{c[0], c[1], c[2]}, {c[1], c[3], c[4]}, {c[2], c[4], c[5]}})
	return e.Dot(e.Mul(&inv))
}

// Positions, ranges and range rates are as wrong as the files say they are.
func TestErrorsMatchTheirCovariance(t *testing.T) {
	s, w := newSystem(t, 1, nil)
	type sums struct{ n, pos, rng, rate, far float64 }
	var by [3]sums
	collect(t, s, w, 900, func(it hifi.Item, d *feed.Detection, truth []world.State) {
		if it.Note != "" || len(truth) != 1 {
			return
		}
		x, k := truth[0], ground
		for i, m := range modeNames {
			if d.Mode == m {
				k = i
			}
		}
		if k != air && x.Domain == wire.Air {
			return // put on the ground by mistake; see the write-up
		}
		at := geo.ToECEF(d.Position.Lon, d.Position.Lat, d.Position.Alt)
		nees := solve(geo.Cov3(d.Position.Cov), at.Sub(x.Pos))
		sight := x.Pos.Sub(d.Platform.Pos)
		rng := sight.Norm()
		// The rate as the change of the distance to a radar that stands still.
		later := x.After(0.01)
		rate := (later.Pos.Sub(d.Platform.Pos).Norm() - rng) / 0.01
		b := &by[k]
		b.n++
		if nees > 16.27 { // one in a thousand; a cliff or a lake in the mountains can do this too
			b.far++
		} else {
			b.pos += nees
		}
		b.rng += math.Pow((d.Range-rng)/d.RangeSigma, 2)
		b.rate += math.Pow((d.RangeRate-rate)/d.RateSigma, 2)
	})
	for k, b := range by {
		t.Logf("%s: %.0f detections, NEES %.2f, range %.2f, rate %.2f, beyond 99.9%% %.4f", modeNames[k], b.n, b.pos/b.n, b.rng/b.n, b.rate/b.n, b.far/b.n)
		if b.n < 200 || math.Abs(b.pos/b.n-3) > 0.6 || b.far/b.n > 0.02 || b.rate/b.n < 0.7 || b.rate/b.n > 1.3 {
			t.Errorf("%s: errors do not match their covariance", modeNames[k])
		}
	}
}

// What stands still is not detected, except for parts that turn.
func TestStandingIsNotDetected(t *testing.T) {
	s, w := newSystem(t, 1, nil)
	files := 0
	collect(t, s, w, 300, func(it hifi.Item, d *feed.Detection, truth []world.State) {
		files++
		for _, x := range truth {
			if it.Note != "rotating_part" && !moves(&x) {
				t.Errorf("%s: a detection of something %s", it.Header.ID, x.Phase)
			}
		}
	})
	if files == 0 {
		t.Fatal("nothing was detected")
	}
	// Nor would the detector pass a ship at rest if it were looked at.
	c := contact{gain: 10, dist: 1500e3, extent: 200, members: []member{{rcs: 1e5}}}
	d := &Dwell{Mode: maritime, Grazing: 30, dist: 1500e3, truth: frame{speed: 7000}, uHalf: 0.01, wHalf: 0.01, Beams: 8, Rows: 1}
	if s.decide(d, s.modes[maritime], &c); len(s.batch) > 0 {
		t.Error("a ship at rest was detected")
	}
}

func TestSameSeedSameFiles(t *testing.T) {
	run := func() uint64 {
		s, w := newSystem(t, 0.3, nil)
		h := fnv.New64a()
		for range 120 {
			s.Step(context.Background(), func(it hifi.Item) {
				b, _ := it.Data()
				h.Write(b)
				again, _ := it.Data()
				if string(b) != string(again) {
					t.Fatal("the same item gave two different files")
				}
			})
			w.Step()
		}
		return h.Sum64()
	}
	if a, b := run(), run(); a != b {
		t.Error("two runs with one seed differ")
	}
}

func BenchmarkStep(b *testing.B) {
	s, w := newSystem(b, 1, nil)
	n := 0
	for b.Loop() {
		s.Step(context.Background(), func(hifi.Item) { n++ })
		b.StopTimer()
		w.Step()
		b.StartTimer()
	}
	b.ReportMetric(float64(n)/float64(b.N), "files/op")
}

// IDs must not tell which entity a detection comes from.
func TestIDsHideEntities(t *testing.T) {
	s, w := newSystem(t, 1, nil)
	last, lastDwell := "", ""
	up, pairs := 0, 0
	collect(t, s, w, 120, func(it hifi.Item, d *feed.Detection, _ []world.State) {
		if len(it.Entities) == 0 {
			return
		}
		if d.Dwell == lastDwell {
			pairs++
			if it.Entities[0] > last {
				up++
			}
		}
		last, lastDwell = it.Entities[0], d.Dwell
	})
	if share := float64(up) / float64(pairs); pairs < 100 || share < 0.3 || share > 0.7 {
		t.Errorf("in %.2f of %d pairs within a dwell the entity number rises with the ID", share, pairs)
	}
}

// The ground mode has the finest bins and still shows the whole of a ship.
func TestGroundModeShowsWholeShips(t *testing.T) {
	s, w := newSystem(t, 1, nil)
	seen, long, off := 0, 0, 0.0
	collect(t, s, w, 600, func(it hifi.Item, d *feed.Detection, truth []world.State) {
		if d.Mode != "ground" || len(truth) != 1 || w.Entities()[truth[0].Num].Length < 150 {
			return
		}
		first, last := -1, 0
		for i, v := range d.HRR.Profile {
			if float64(v) > d.HRR.Noise+10 {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
		seen++
		at := truth[0]
		off += math.Pow((d.Range-geo.ToECEF(at.Lon, at.Lat, at.Alt).Sub(d.Platform.Pos).Norm())/d.RangeSigma, 2)
		if float64(last-first)*d.HRR.BinSpacing > 90 {
			long++
		}
	})
	if seen < 10 || long < seen/4 {
		t.Errorf("%d of %d ships are longer than 90 m in their profile", long, seen)
	}
	// Seen in pieces, the middle of a piece would be taken for that of the ship.
	if rms := math.Sqrt(off / float64(seen)); rms > 1.5 {
		t.Errorf("their range is off by %.1f of the stated deviations", rms)
	}
}
