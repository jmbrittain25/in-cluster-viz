package fusion

import (
	"math"
	"slices"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Record is one version of what the memory holds of an entity. Every match in it
// can be taken back: the next version then simply lacks it.
type Record struct {
	Entity  string    `json:"entity"`
	Version int       `json:"version"`
	Issued  time.Time `json:"issued"`
	Status  string    `json:"status"`         // open, or merged if it turned out to be another one
	Into    string    `json:"into,omitempty"` // the entity that most of it went to

	Domain    string       `json:"domain"`
	Classes   []feed.Guess `json:"classes"`
	Length    float64      `json:"length_m"`
	Sigma     float64      `json:"length_sigma_m"`
	Name      string       `json:"name,omitempty"`
	Address   string       `json:"address,omitempty"`
	AddressP  float64      `json:"address_probability,omitempty"`
	FirstSeen time.Time    `json:"first_seen"`
	LastSeen  time.Time    `json:"last_seen"`

	Parts    []Part     `json:"parts"`
	Emitters []Print    `json:"emitters,omitempty"`
	Images   []string   `json:"images,omitempty"`
	Reports  int        `json:"reports"`
	Loose    []string   `json:"detections_without_track,omitempty"`
	Sides    []Side     `json:"radar_looks,omitempty"` // by side, over all passes
	Path     []PathItem `json:"path"`                  // smoothed with all that is known by now
}

// Part is one stretch of one of the tracker's tracks.
type Part struct {
	Track string    `json:"track"`
	Part  int       `json:"part"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	Hits  int       `json:"detections"`
	Prob  float64   `json:"probability"` // that it follows the part before it in this list
}

// PathItem is one place of the history.
type PathItem struct {
	T     int64   `json:"t"`
	Lon   float64 `json:"lon"`
	Lat   float64 `json:"lat"`
	Speed float64 `json:"speed_mps"`
	Sigma float64 `json:"sigma_m"` // of the place, per axis
}

func clock(t float64) time.Time { return time.UnixMilli(int64(math.Round(t * 1000))).UTC() }

func round(x float64, n int) float64 {
	p := math.Pow10(n)
	return math.Round(x*p) / p
}

// Changed lists the entities that took in or lost something since the last call,
// and those that are gone.
func (g *Graph) Changed() (changed []*Entity, gone []Gone) {
	if g.told == nil {
		g.told = map[*Entity]told{}
	}
	for _, e := range g.sorted() {
		t := told{version: g.told[e].version}
		t.sum, t.build = e.fingerprint()
		if was, ok := g.told[e]; ok && was.sum == t.sum {
			continue
		}
		if len(e.Nodes) > 0 {
			t.node = e.Nodes[0]
		}
		if e.Stream != nil {
			t.stream = e.Stream
		}
		g.told[e] = t
		changed = append(changed, e)
	}
	for e, t := range g.told {
		if g.Entities[e] {
			continue
		}
		into := ""
		if t.node != nil && !t.node.gone {
			into = t.node.ent.ID
		} else if t.stream != nil {
			into = t.stream.ent.ID
		}
		gone = append(gone, Gone{e.ID, into, t.version})
		delete(g.told, e)
	}
	slices.SortFunc(gone, func(a, b Gone) int {
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	return
}

// Gone is an entity that turned out to be another one.
type Gone struct {
	ID, Into string
	Version  int
}

type told struct {
	sum, build uint64
	version    int
	node       *Node
	stream     *Stream
}

// fingerprint changes when an entity does: sum with every hit, build only with
// what belongs to it.
func (e *Entity) fingerprint() (sum, build uint64) {
	const k = 1099511628211
	build = 14695981039346656037
	text := func(s string) {
		for i := range len(s) {
			build = (build ^ uint64(s[i])) * k
		}
		build = (build ^ 255) * k
	}
	n := uint64(0)
	for _, x := range e.Nodes {
		text(x.ID)
		n += uint64(x.Size + 1000*len(x.Loose) + 100000*len(x.Prints))
	}
	if s := e.Stream; s != nil {
		text(s.ID)
		n += uint64(1000*len(s.Reports) + len(s.Loose) + 100000*len(s.Prints))
	}
	return build*k ^ n, build
}

// Record writes down what is known of an entity. trail is that of the entity.
func (g *Graph) Record(e *Entity, trail *Piece) *Record {
	b := g.Beliefs(e)
	from, to := e.Span()
	t := g.told[e]
	t.version++
	g.told[e] = t
	r := &Record{Entity: e.ID, Version: t.version, Issued: clock(g.Now), Status: "open", Domain: e.Domain().String(), Classes: b.Guesses(),
		Length: round(b.Length, 1), Sigma: round(b.Sigma, 1), FirstSeen: clock(from), LastSeen: clock(to), Parts: []Part{}}
	for i := range r.Classes {
		r.Classes[i].Prob = round(r.Classes[i].Prob, 4)
	}
	sides := map[[2]int]*Side{}
	for _, n := range e.Nodes {
		if n.Image != nil {
			r.Images = append(r.Images, n.ID)
		}
		if p := n.Piece; p != nil {
			c, known := n.Chance()
			if !known {
				c = 1
			}
			r.Parts = append(r.Parts, Part{p.Track, p.Part, clock(n.A.T), clock(n.B.T), len(p.Hits), round(c, 2)})
			for _, s := range p.Sides {
				k := [2]int{int(s.Az / 15), int(s.El / 15)}
				o := sides[k]
				if o == nil {
					o = &Side{}
					sides[k] = o
				}
				w := float64(s.N) / float64(s.N+o.N)
				o.Az, o.El, o.RCS, o.N = o.Az+w*(s.Az-o.Az), o.El+w*(s.El-o.El), o.RCS+w*(s.RCS-o.RCS), o.N+s.N
			}
		}
		r.Emitters = append(r.Emitters, n.Prints...)
	}
	for _, s := range sides {
		r.Sides = append(r.Sides, Side{round(s.Az, 1), round(s.El, 1), s.N, round(s.RCS, 1)})
	}
	slices.SortFunc(r.Sides, func(a, b Side) int {
		if a.Az+1000*a.El < b.Az+1000*b.El {
			return -1
		}
		return 1
	})
	if s := e.Stream; s != nil {
		r.Address, r.Reports = s.ID, len(s.Reports)
		if s.last != nil {
			r.Name = s.last.Name
		}
		r.AddressP = round(s.chance(), 2)
		r.Emitters = append(r.Emitters, s.Prints...)
	}
	for _, h := range e.Loose() {
		r.Loose = append(r.Loose, h.ID)
	}
	if trail != nil {
		r.Path = thin(trail.Path)
	}
	return r
}

// thin leaves out what lies between points along a straight way.
func thin(p []Kin) []PathItem {
	o := []PathItem{}
	var last *Kin
	for i := range p {
		k := &p[i]
		if last != nil && i < len(p)-1 {
			dt := k.T - last.T
			turn := math.Abs(math.Remainder(k.Course()-last.Course(), 2*math.Pi))
			if dt < 20 || dt < 600 && turn < 10*geo.Deg && math.Abs(k.Speed()-last.Speed()) < 0.2*last.Speed()+1 {
				continue
			}
		}
		last = k
		o = append(o, PathItem{int64(k.T * 1000), round(k.Lon, 6), round(k.Lat, 6), round(k.Speed(), 2), round(math.Sqrt((k.P[0][0]+k.P[1][1])/2), 1)})
	}
	return o
}

// chance is how often the last walk found the stream with the entity it has.
func (s *Stream) chance() float64 {
	n := 0
	for _, c := range s.counts {
		n += c
	}
	if n == 0 {
		return 1
	}
	return float64(s.counts[s.ent]) / float64(n)
}

// Point is the newest state of an entity in the format of track files.
func (g *Graph) Point(e *Entity, trail *Piece, status string) feed.TrackPoint {
	k := *trail.End()
	b := g.Beliefs(e)
	p := feed.TrackPoint{Classes: b.Guesses(), Status: status}
	p.ID, p.Issued, p.Kind = e.ID, int64(g.Now*1000), e.Domain()
	if s := e.Stream; s != nil {
		p.Names = []string{s.ID}
		if s.last != nil {
			p.Name = s.last.Name
		}
	}
	alt, sd := 0.0, 10.0
	for i := len(trail.Hits) - 1; i >= 0; i-- {
		if h := trail.Hits[i]; h.AltSD > 0 {
			alt, sd = h.Alt, h.AltSD
			break
		}
	}
	for _, n := range e.Nodes {
		p.Hits += n.Size
	}
	p.State = k.state(alt, sd)
	ahead := []float64{5, 10, 20, 30}
	if p.Kind == wire.Air {
		ahead = []float64{2, 5, 10, 15}
	}
	for _, m := range ahead {
		x := k.Predict(k.T+m*60, between(p.Kind, m*60))
		p.Projected = append(p.Projected, x.state(alt, sd+m*20))
	}
	return p
}

// state writes a Kin as the map wants it.
func (k *Kin) state(alt, sd float64) wire.State {
	r := geo.Transpose(geo.ENU(k.Lon, k.Lat)) // from local axes to Earth-fixed ones
	var c [6][6]float64
	at := [4]int{0, 1, 3, 4} // east, north and their speeds among six
	for i := range 4 {
		for j := range 4 {
			c[at[i]][at[j]] = k.P[i][j]
		}
	}
	c[2][2], c[5][5] = sd*sd, 1
	var o [6][6]float64
	for a := range 2 {
		for b := range 2 {
			for i := range 3 {
				for j := range 3 {
					for x := range 3 {
						for y := range 3 {
							o[3*a+i][3*b+j] += r[i][x] * c[3*a+x][3*b+y] * r[j][y]
						}
					}
				}
			}
		}
	}
	s := wire.State{T: int64(k.T * 1000), Lon: k.Lon, Lat: k.Lat, Alt: float32(alt)}
	v := geo.Vec3{k.VE, k.VN, 0}.Mul(&r)
	s.Vel = [3]float32{float32(v[0]), float32(v[1]), float32(v[2])}
	n := 0
	for i := range 6 {
		for j := i; j < 6; j++ {
			s.Cov[n] = float32(o[i][j])
			n++
		}
	}
	return s
}
