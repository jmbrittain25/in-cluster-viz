// Package orbit turns TLE and OMM element sets into Earth-fixed satellite
// positions and ground footprints.
package orbit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/akhenakh/sgp4"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// Elements is one element set for one satellite, stored as an OMM.
type Elements struct {
	Sat      string
	Epoch    time.Time
	Received time.Time
	OMM      sgp4.OMM
	tle      *sgp4.TLE
}

// FromOMM checks an OMM and prepares it for propagation. received may be zero,
// in which case the epoch is used.
func FromOMM(o sgp4.OMM, received time.Time) (*Elements, error) {
	tle, err := o.ToTLE()
	if err != nil {
		return nil, err
	}
	if _, err := tle.Initialize(); err != nil {
		return nil, err
	}
	name := o.ObjectName
	if name == "" {
		name = fmt.Sprint(o.NoradCatID)
	}
	e := &Elements{Sat: name, Epoch: tle.EpochTime(), Received: received, OMM: o, tle: tle}
	if received.IsZero() {
		e.Received = e.Epoch
	}
	return e, nil
}

// Parse reads TLE text, OMM JSON (one object or an array) or OMM CSV.
func Parse(data []byte) ([]sgp4.OMM, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if isTLE(string(trimmed)) {
		return parseTLEs(string(trimmed))
	}
	return sgp4.ParseOMMsReader(bytes.NewReader(trimmed))
}

func isTLE(s string) bool {
	lines := strings.SplitN(s, "\n", 4)
	for i := 0; i+1 < len(lines) && i < 2; i++ {
		if strings.HasPrefix(lines[i], "1 ") && strings.HasPrefix(lines[i+1], "2 ") {
			return true
		}
	}
	return false
}

func parseTLEs(s string) ([]sgp4.OMM, error) {
	var out []sgp4.OMM
	name, l1 := "", ""
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, "\r ")
		switch {
		case l == "":
		case strings.HasPrefix(l, "1 ") && len(l) >= 60:
			l1 = l
		case strings.HasPrefix(l, "2 ") && l1 != "":
			tle, err := sgp4.ParseTLE(l1 + "\n" + l)
			if err != nil {
				return nil, fmt.Errorf("TLE %q: %w", name, err)
			}
			o := tle.ToOMM()
			if name != "" {
				o.ObjectName = name
			}
			out = append(out, o)
			name, l1 = "", ""
		default:
			name = strings.TrimSpace(strings.TrimPrefix(l, "0 "))
		}
	}
	return out, nil
}

func (e *Elements) JSON() string { b, _ := json.Marshal(e.OMM); return string(b) }

// GMST returns Greenwich mean sidereal time in radians (IAU 1982). UT1 is taken
// as UTC, an error of at most 0.9 s or about 400 m on the ground.
func GMST(t time.Time) float64 {
	jd := float64(t.UnixNano())/86400e9 + 2440587.5
	d := (jd - 2451545.0) / 36525
	s := 67310.54841 + (876600*3600+8640184.812866)*d + 0.093104*d*d - 6.2e-6*d*d*d
	g := math.Mod(s*2*math.Pi/86400, 2*math.Pi)
	if g < 0 {
		g += 2 * math.Pi
	}
	return g
}

// ECEF returns the satellite position in Earth-fixed metres.
func (e *Elements) ECEF(t time.Time) (geo.Vec3, error) {
	p, err := e.tle.FindPosition(t.Sub(e.Epoch).Minutes())
	if err != nil {
		return geo.Vec3{}, err
	}
	s, c := math.Sincos(GMST(t))
	x, y, z := p.Position.X*1000, p.Position.Y*1000, p.Position.Z*1000
	return geo.Vec3{c*x + s*y, -s*x + c*y, z}, nil
}

// Geodetic returns longitude, latitude (degrees) and altitude (metres).
func (e *Elements) Geodetic(t time.Time) (lon, lat, alt float64, err error) {
	p, err := e.ECEF(t)
	if err != nil {
		return 0, 0, 0, err
	}
	lon, lat, alt = geo.FromECEF(p)
	return
}

// Period of one orbit.
func (e *Elements) Period() time.Duration {
	return time.Duration(86400e9 / e.OMM.MeanMotion)
}

// History holds every element set received for one satellite.
type History struct {
	Sat     string
	HalfFOV float64
	Sets    []*Elements // sorted by Received
	newest  []*Elements // of each set and those before it, the one with the latest epoch
}

func (h *History) Add(e *Elements) {
	i := sort.Search(len(h.Sets), func(i int) bool { return h.Sets[i].Received.After(e.Received) })
	h.Sets = slices.Insert(h.Sets, i, e)
	h.newest = h.newest[:i]
	for _, s := range h.Sets[i:] {
		if n := len(h.newest); n > 0 && h.newest[n-1].Epoch.After(s.Epoch) {
			s = h.newest[n-1] // an old set that was sent again
		}
		h.newest = append(h.newest, s)
	}
}

// before is how far a first element set may be followed back in time.
const before = 3 * 24 * time.Hour

// KnownAt returns the newest set of those received by t. Where a satellite was
// before the first one came is still best told by that one. It returns nil if
// that was too long before.
func (h *History) KnownAt(t time.Time) *Elements {
	i := sort.Search(len(h.Sets), func(i int) bool { return h.Sets[i].Received.After(t) })
	switch {
	case i > 0:
		return h.newest[i-1]
	case len(h.Sets) > 0 && h.Sets[0].Epoch.Sub(t) < before:
		return h.Sets[0]
	}
	return nil
}

// Circle returns n points of the ground circle with the given Earth-centre
// half angle, in order, as unwrapped longitudes and latitudes.
func Circle(lon, lat, angle float64, n int) [][2]float64 {
	out := make([][2]float64, 0, n+1)
	prev := lon
	for i := 0; i <= n; i++ {
		lo, la, _ := geo.GreatCircle(lon, lat, 2*math.Pi*float64(i)/float64(n), angle*6371008.8)
		lo = prev + geo.WrapLon(lo-prev)
		prev = lo
		out = append(out, [2]float64{lo, la})
	}
	return out
}
