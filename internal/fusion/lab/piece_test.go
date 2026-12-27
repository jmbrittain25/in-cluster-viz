package lab

import (
	"math"
	"os"
	"sort"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// At gives the true place at a time, between the minutes.
func (r *Recording) At(b *Being, t float64) (lon, lat float64, ok bool) {
	x := (t - float64(r.Start.Unix())) / 60
	i := int(x)
	if x < 0 || i+1 >= len(b.States) {
		return 0, 0, false
	}
	// Cubic through both places and speeds.
	f := x - float64(i)
	a, c := &b.States[i], &b.States[i+1]
	de, dn := geo.Offset(a.Lon, a.Lat, c.Lon, c.Lat)
	h := func(d, v0, v1 float64) float64 {
		return d*(3*f*f-2*f*f*f) + 60*v0*(f-2*f*f+f*f*f) + 60*v1*(f*f*f-f*f)
	}
	lon, lat = geo.Step(a.Lon, a.Lat, h(de, float64(a.VE), float64(c.VE)), h(dn, float64(a.VN), float64(c.VN)))
	return lon, lat, true
}

// TestPieces checks pieces, their smoothing and their evidence against the truth.
func TestPieces(t *testing.T) {
	path := os.Getenv("LAB_RECORDING")
	if path == "" {
		t.Skip("LAB_RECORDING is not set")
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := map[string]string{}
	cut := fusion.NewCutter(fusion.DefaultCut)
	for i := range r.Items {
		if d := r.Items[i].Detection; d != nil {
			cut.Detect(d)
			if len(r.Items[i].Entities) > 0 {
				owner[d.ID] = r.Items[i].Entities[0]
			}
		}
	}
	seen := map[*fusion.Piece]bool{}
	var pieces []*fusion.Piece
	pts := r.Kinematic(nil)
	for i := range pts {
		for _, p := range cut.Track(&pts[i].TrackPoint) {
			if !seen[p] {
				seen[p] = true
				pieces = append(pieces, p)
			}
		}
	}
	a := time.Now()
	var g errgroup.Group
	g.SetLimit(4)
	for _, p := range pieces {
		g.Go(func() error { p.Finish(fusion.Physics(), fusion.DefaultTune); return nil })
	}
	g.Wait()
	t.Logf("%d tracks points, %d pieces, evidence in %v", len(pts), len(pieces), time.Since(a))
	id := map[string]string{}
	for _, p := range pieces {
		for _, h := range p.Hits {
			id[h.ID] = p.ID
		}
	}
	t.Log("pieces", ScoreIdentity(r.Pairs(id)))
	type acc struct{ raw, smooth, chi []float64 }
	errs := map[string]*acc{}
	ll, top, n := map[string]float64{}, map[string]float64{}, map[string]float64{}
	for _, p := range pieces {
		count := map[string]int{}
		for _, h := range p.Hits {
			count[owner[h.ID]]++
		}
		e, best := "", 0
		for k, v := range count {
			if v > best {
				e, best = k, v
			}
		}
		if e == "" || float64(best) < 0.9*float64(len(p.Hits)) {
			continue
		}
		b := r.Beings[e]
		for i, h := range p.Hits {
			lon, lat, ok := r.At(b, h.Obs.T)
			if !ok || owner[h.ID] != e {
				continue
			}
			k := p.Kind.String()
			if errs[k] == nil {
				errs[k] = &acc{}
			}
			de, dn := geo.Offset(lon, lat, h.Obs.Lon, h.Obs.Lat)
			errs[k].raw = append(errs[k].raw, math.Hypot(de, dn))
			s := &p.Path[i]
			de, dn = geo.Offset(lon, lat, s.Lon, s.Lat)
			errs[k].smooth = append(errs[k].smooth, math.Hypot(de, dn))
			c := de*de/s.P[0][0] + dn*dn/s.P[1][1]
			errs[k].chi = append(errs[k].chi, c)
		}
		g := p.Ev.Beliefs(fusion.Prior())
		for _, k := range []string{b.Class, "ALL", "ALL n>=" + map[bool]string{true: "10", false: "1"}[len(p.Hits) >= 10]} {
			n[k]++
			ll[k] += math.Log(g.Of(b.Class) + 1e-12)
			if g.Guesses()[0].Name == b.Class {
				top[k]++
			}
		}
	}
	for k, e := range errs {
		q := func(v []float64, x float64) float64 { sort.Float64s(v); return v[int(x*float64(len(v)))] }
		t.Logf("%-9s raw median %.0f p90 %.0f   smooth median %.0f p90 %.0f m  chi2 median %.2f (1.39) p90 %.2f (4.6)", k, q(e.raw, .5), q(e.raw, .9), q(e.smooth, .5), q(e.smooth, .9), q(e.chi, .5), q(e.chi, .9))
	}
	var ks []string
	for k := range n {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	for _, k := range ks {
		t.Logf("%-20s pieces %5.0f  right class %.2f  log score %.2f", k, n[k], top[k]/n[k], ll[k]/n[k])
	}
}
