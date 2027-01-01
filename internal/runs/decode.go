// Package runs follows the runs of the high-fidelity simulator in the S3 bucket
// and brings their files into the database as they appear: measurements, tasks,
// tracks, satellites and the truth. Each run becomes a dataset named after it.
package runs

import (
	"cmp"
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// mostCorners is how many corners of a region the map draws. More would only
// make the database larger.
const mostCorners = 60

func thin(ring [][2]float64) [][2]float64 {
	step := (len(ring) + mostCorners - 1) / mostCorners
	if step < 2 {
		return ring
	}
	var out [][2]float64
	for i := 0; i < len(ring); i += step {
		out = append(out, ring[i])
	}
	return out
}

// middle is the mean of some corners. They may run over the date line.
func middle(ring [][2]float64) (lon, lat float64) {
	if len(ring) == 0 {
		return 0, 0
	}
	at := ring[0][0]
	for _, p := range ring {
		at += math.Remainder(p[0]-at, 360)
		lon, lat = lon+at/float64(len(ring)), lat+p[1]/float64(len(ring))
	}
	return lon, lat
}

func best(gs []feed.Guess) (string, float32) {
	if len(gs) == 0 {
		return "", 0
	}
	return gs[0].Name, float32(gs[0].Prob)
}

// item takes from a decoded file what the map draws. It returns nil for a file
// that is no measurement.
func item(f feed.File, v any) *store.Item {
	m := &store.Item{Feed: f.Feed, ID: f.ID, Key: f.Key, Size: f.Size, Available: f.Available}
	head := func(h feed.Header) { m.Collected, m.Sensor = h.Collected, h.Sensor }
	place := func(p *feed.Position) {
		c := p.ENU()
		m.Located, m.Lon, m.Lat, m.EE, m.EN, m.NN = true, p.Lon, p.Lat, float32(c[0]), float32(c[1]), float32(c[3])
	}
	switch v := v.(type) {
	case *feed.Detection:
		head(v.Header)
		place(&v.Position)
		m.Kind, m.Level, m.Ref, m.Dir, m.Speed = wire.ParseKind(v.Mode), v.Mode, v.Dwell, float32(v.LookBearing), float32(v.RangeRate)
	case *feed.Signal:
		head(v.Header)
		m.Level = v.Level
		m.Class, m.Prob = best(v.Emitters)
		m.Shape.Ring = thin(v.Region)
		m.Lon, m.Lat = middle(v.Region)
		if b := v.Bearing; b != nil {
			m.Shape.Line, m.Shape.Sigma, m.Dir = thin(b.Line), b.Sigma, float32(b.Azimuth)
			if len(b.Line) > 0 {
				at := b.Line[len(b.Line)/2]
				m.Lon, m.Lat = at[0], at[1]
			}
		}
		if v.Position != nil {
			place(v.Position)
		}
	case *feed.Image:
		head(v.Header)
		m.Level, m.Name, m.Dir, m.Ref = v.Kind, v.Target, float32(v.LookBearing), v.Task
		m.Shape.Ring = v.Corners[:]
		m.Lon, m.Lat = middle(v.Corners[:])
	case *feed.Classified:
		head(v.Header)
		place(&v.Position)
		m.Kind, m.Ref, m.Dir, m.Length, m.Width = wire.ParseKind(v.Domain), v.Image, float32(v.Heading), float32(v.Length), float32(v.Width)
		m.Class, m.Prob = best(v.Classes)
	case *feed.Report:
		head(v.Header)
		place(&v.Position)
		m.Kind, m.Level, m.Class, m.Name = wire.ParseKind(v.Domain), v.System, v.Type, cmp.Or(v.Name, v.Callsign, v.Address)
		m.Address = v.Address
		m.Dir, m.Speed, m.Length, m.Width = float32(v.Course), float32(v.Speed), float32(v.Length), float32(v.Beam)
		if v.Heading != nil {
			m.Dir = float32(*v.Heading)
		}
	default:
		return nil
	}
	return m
}

func finite(m *store.Item) bool {
	ok := !m.Collected.IsZero() && math.Abs(m.Lat) <= 90 && math.Abs(m.Lon) <= 540
	return ok && !math.IsNaN(m.Lon+m.Lat+float64(m.EE+m.EN+m.NN))
}
