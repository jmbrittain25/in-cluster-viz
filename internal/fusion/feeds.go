package fusion

import (
	"math"
	"strings"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// stated says which classes write such a type in their own reports. It is what
// the standards of AIS and ADS-B say, not what the simulator does inside.
var stated = map[string][]string{
	"Cargo": {"container_ship", "bulk_carrier"}, "Tanker": {"tanker"}, "Passenger": {"ferry"}, "Fishing": {"fishing_boat"},
	"Law enforcement": {"patrol_boat"}, "Military operations": {"frigate", "patrol_boat"}, "Pleasure craft": {"fast_boat"},
	"Large (A3)": {"airliner", "transport"}, "Heavy (A5)": {"widebody"}, "Small (A2)": {"turboprop", "business_jet", "seaplane"},
	"Light (A1)": {"light_aircraft"}, "High performance (A6)": {"fighter"}, "Rotorcraft (A7)": {"helicopter"}, "Unmanned (B6)": {"drone"},
}

// ReportEvidence is what a self report says about class and size. Few lie, but
// some do: the word of an entity never rules anything out.
func ReportEvidence(r *feed.Report) Evidence {
	e := NewEvidence()
	dom := wire.ParseKind(r.Domain)
	if ids, ok := stated[r.Type]; ok {
		var g []feed.Guess
		for _, id := range ids {
			g = append(g, feed.Guess{Name: id, Prob: 1 / float64(len(ids))})
		}
		e.Add(GuessEvidence(g, 0.1), 1)
	} else if id := classNamed(r.Type); id != "" {
		e.Add(GuessEvidence([]feed.Guess{{Name: id, Prob: 1}}, 0.1), 1)
	}
	if dom != wire.Unknown {
		for i, c := range Cells {
			k := &Classes[c.Class]
			if k.Kind != dom && k.Also != dom && k.ID != Other {
				e[i] += math.Log(0.02)
			}
		}
	}
	if r.Length > 0 {
		e.Add(SizeEvidence(r.Length, 0.05*r.Length+1, 0.1), 1)
	}
	return e
}

// classNamed finds a class by title or name in free text, as fleets write it.
func classNamed(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	for i := range class.All {
		c := &class.All[i]
		if s == strings.ToLower(c.Title) || s == c.ID || s == strings.ReplaceAll(c.ID, "_", " ") {
			return c.ID
		}
	}
	return ""
}

// ReportState turns a self report into a state.
func ReportState(r *feed.Report) Kin {
	c := r.Position.ENU()
	s, k := math.Sincos(r.Course * geo.Deg)
	o := Kin{T: seconds(r.Collected), Lon: r.Position.Lon, Lat: r.Position.Lat, VE: r.Speed * s, VN: r.Speed * k}
	o.P[0][0], o.P[0][1], o.P[1][0], o.P[1][1] = c[0]+25, c[1], c[1], c[3]+25
	v := sq(0.4 + 0.02*r.Speed)
	o.P[2][2], o.P[3][3] = v, v
	return o
}

// Sighting is an object that the classifier found in an image.
type Sighting struct {
	ID       string
	Image    string
	Domain   wire.Kind // by kind of object
	Position Kin
	Length   float64
	Width    float64
	Heading  float64
}

const parkedSpeed = 4 // m/s, one sigma of what a thing in an image may do

// NewSighting reads a classification and what it says about class and size.
func NewSighting(c *feed.Classified) (*Sighting, Evidence) {
	v := c.Position.ENU()
	s := &Sighting{ID: c.ID, Image: c.Image, Domain: wire.ParseKind(c.Domain), Length: c.Length, Width: c.Width, Heading: c.Heading}
	s.Position = Kin{T: seconds(c.Collected), Lon: c.Position.Lon, Lat: c.Position.Lat}
	p := &s.Position.P
	p[0][0], p[0][1], p[1][0], p[1][1] = v[0]+9, v[1], v[1], v[3]+9
	p[2][2], p[3][3] = parkedSpeed*parkedSpeed, parkedSpeed*parkedSpeed
	e := GuessEvidence(c.Classes, 0.1)
	e.Add(SizeEvidence(c.Length, 0.12*c.Length+1.5, 0.1), 1)
	return s, e
}
