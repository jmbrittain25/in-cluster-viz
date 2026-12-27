package world

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// worst keeps the largest value of a quantity for each class, with where it was.
type worst map[string]struct {
	v     float64
	where string
}

func (m worst) note(key string, v float64, w *World, s *State) {
	if o, ok := m[key]; !ok || v > o.v || math.IsNaN(v) {
		o.v = v
		o.where = fmt.Sprintf("%s %s %s %.4f,%.4f site %d v %.1f", w.entities[s.Num].ID, w.Now().Format("02T15:04:05"), s.Phase, s.Lon, s.Lat, s.Site, s.Speed())
		m[key] = o
	}
}

// audit steps the world and compares each second with the one before.
func audit(w *World, seconds int) (worst, map[string]int) {
	m, bad := worst{}, map[string]int{}
	old := slices.Clone(w.states)
	for n := range seconds {
		w.Step()
		for i := range w.states {
			a, b := &old[i], &w.states[i]
			c := w.entities[i].Class.ID
			if a.Phase == "away" || b.Phase == "away" {
				*a = *b
				continue
			}
			if *a == *b && n%600 != 0 {
				continue
			}
			de, dn := geo.Offset(a.Lon, a.Lat, b.Lon, b.Lat)
			// Moved as the speeds of both ends say?
			m.note(c+" jump m", math.Hypot(de-(a.VE+b.VE)/2, dn-(a.VN+b.VN)/2), w, b)
			m.note(c+" jump up m", math.Abs(b.Alt-a.Alt-(a.VU+b.VU)/2), w, b)
			va, vb := a.Speed(), b.Speed()
			m.note(c+" speed", vb, w, b)
			m.note(c+" accel along", math.Abs(vb-va), w, b)
			turn := math.Abs(wrap(b.Heading-a.Heading)) / geo.Deg
			m.note(c+" turn deg/s", turn, w, b)
			if va > 0.5 && vb > 0.5 {
				t := math.Abs(wrap(math.Atan2(b.VE, b.VN) - math.Atan2(a.VE, a.VN)))
				m.note(c+" side accel", t*(va+vb)/2, w, b)
			}
			m.note(c+" roll deg", math.Abs(b.Roll)/geo.Deg, w, b)
			m.note(c+" roll deg/s", math.Abs(b.Roll-a.Roll)/geo.Deg, w, b)
			m.note(c+" pitch deg", math.Abs(b.Pitch)/geo.Deg, w, b)
			m.note(c+" pitch deg/s", math.Abs(b.Pitch-a.Pitch)/geo.Deg, w, b)
			m.note(c+" up", b.VU, w, b)
			m.note(c+" down", -b.VU, w, b)
			m.note(c+" up accel", math.Abs(b.VU-a.VU), w, b)
			if (n+i)%30 == 0 {
				h := ground().relief(b.Lon, b.Lat)
				wet := IsWater(b.Lon, b.Lat)
				if b.Phase == "ramp" || b.Phase == "swimming" {
					// The water's edge is known to 5 m at ports and 90 m elsewhere.
					if want := b.Domain == wire.Maritime; waterWithin(b.Lon, b.Lat, 60, want) {
						wet = want
					}
				}
				switch b.Domain {
				case wire.Air:
					if b.Alt < h-5 {
						bad[c+" in the ground"]++
						m.note(c+" depth", h-b.Alt, w, b)
					}
				case wire.Maritime:
					if !wet {
						bad[c+" ship on land "+b.Phase]++
						m.note(c+" on land", 1, w, b)
					}
				case wire.Ground:
					if wet && !nearBridge(b.Lon, b.Lat) {
						bad[c+" car on water "+b.Phase]++
						m.note(c+" on water", 1, w, b)
					}
					m.note(c+" off ground m", math.Abs(b.Alt-h), w, b)
				}
			}
			*a = *b
		}
	}
	return m, bad
}

// waterWithin reports whether there is water (or land) within d metres.
func waterWithin(lon, lat, d float64, want bool) bool {
	for r := 0.0; r <= d; r += d / 4 {
		for a := 0.0; a < 2*math.Pi; a += math.Pi / 8 {
			if x, y := geo.Step(lon, lat, r*math.Sin(a), r*math.Cos(a)); IsWater(x, y) == want {
				return true
			}
		}
	}
	return false
}

// nearBridge reports whether a place is on or beside a road bridge.
func nearBridge(lon, lat float64) bool {
	n := loadPlaces().roads
	kx, ky := geo.Offset(lon, lat, lon+1, lat+1)
	for a, arcs := range n.arcs {
		for _, e := range arcs {
			if !e.bridge {
				continue
			}
			x, y := (n.lon[a]-lon)*kx, (n.lat[a]-lat)*ky
			u, v := (n.lon[e.to]-n.lon[a])*kx, (n.lat[e.to]-n.lat[a])*ky
			t := max(0, min(1, -(x*u+y*v)/(u*u+v*v)))
			if math.Hypot(x+t*u, y+t*v) < 30 {
				return true
			}
		}
	}
	return false
}

// TestReport prints the table of extremes for the write-up: HOURS=6 go test -run Report -v
func TestReport(t *testing.T) {
	h, _ := strconv.Atoi(os.Getenv("HOURS"))
	if h == 0 {
		t.Skip("set HOURS")
	}
	m, bad := audit(world(t), h*3600)
	for _, k := range slices.SortedFunc(maps.Keys(m), cmp.Compare[string]) {
		t.Logf("%-34s %9.3f  %s", k, m[k].v, m[k].where)
	}
	t.Log(bad)
}
