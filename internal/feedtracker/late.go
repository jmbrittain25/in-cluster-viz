package feedtracker

import (
	"math"
	"slices"
	"strings"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Files that come minutes to hours after the fact. Each is compared with where
// tracks were at its own time, and may change the past of a track; the state
// now follows from filtering again.

func fromReport(r *feed.Report) measurement {
	k := wire.ParseKind(r.Domain)
	m := measurement{t: seconds(r.Collected), kind: k, is: domainIs(k, 0.97), lon: r.Position.Lon, lat: r.Position.Lat, alt: r.Position.Alt, cov: r.Position.ENU()}
	s, c := math.Sincos(r.Course * geo.Deg)
	// Speed and course are as good as the receiver's: about half a metre a second.
	m.vel[0] = velocity{1, 0, 0, r.Speed * s, 0.7}
	m.vel[1] = velocity{0, 1, 0, r.Speed * c, 0.7}
	m.still = r.Speed < stopped
	if k == wire.Air {
		m.vel[2] = velocity{0, 0, 1, r.Climb, 1.5}
	}
	return m
}

// stopped is the reported speed, in m/s, below which a thing stands still.
const stopped = 0.5

// solid is how close in time radar must have seen a track for a report of its
// address to need no search for a better one.
const solid = 600

// silent is how long, in seconds, a track may be without a report of its address
// until the reports of another may show that it follows that one by now.
const silent = 1800

// report uses a self report. An address belongs to one track. The first reports
// of an address look for a radar track that was there; without one, the address
// has a track of its own, until a radar track turns out to be the same.
func (tr *Tracker) report(r *feed.Report) {
	m := fromReport(r)
	o := m.observation()
	key := r.System + "/" + r.Address
	t := tr.byAddr[key]
	if t == nil || !t.radarNear(m.t, solid) {
		f := tr.fits(&o, 200, func(c *track) bool {
			return c.radar > 0 && !(m.still && c.radarAfter(m.t)) && (c.address == "" || c != t && t != nil && m.t > c.vouched+silent)
		})
		if len(f) > 0 && clearly(f) && f[0].gain > 3 && f[0].t.takes(t) {
			found := f[0].t
			if found.address != "" {
				tr.unname(found) // it left the one it is named after, unnoticed
			}
			if t != nil {
				if t.match(&o).d2 > 2*o.gate() {
					// The address was on the wrong track.
					t.address, t.name, t.system = "", "", ""
				} else {
					found = tr.unite(found, t)
				}
			}
			t = found
			tr.name(t, key, r)
		}
	}
	if t != nil && t.address == key {
		if t.match(&o).d2 > 1.5*o.gate() {
			if t.strikes++; t.strikes < 2 {
				return
			}
			tr.unname(t)
			t = nil
		} else if t.strikes = 0; m.still && t.radarAfter(m.t) {
			// It stood still, yet radar saw the track go on: most likely another
			// thing that set out from the same harbour. If it is the same after
			// all, the next report under way joins the two again.
			tr.unname(t)
			t = nil
		}
	}
	if t == nil {
		t = &track{id: trackID("R", r.ID), born: m.t, belief: newBelief()}
		tr.live = append(tr.live, t)
		tr.name(t, key, r)
	}
	tr.revive(t)
	t.vouched = max(t.vouched, m.t)
	tr.hit(t, m, r.ID)
	tr.check(t)
}

// unname takes the address from a track, which goes on if radar has seen it.
func (tr *Tracker) unname(t *track) {
	delete(tr.byAddr, t.address)
	t.address, t.name, t.system = "", "", ""
	if t.radar == 0 {
		tr.drop(t)
	} else {
		t.dirty = true
	}
}

// name gives a track what a report says about who it is.
func (tr *Tracker) name(t *track, key string, r *feed.Report) {
	t.address, t.system, t.name, t.strikes = key, r.System, r.Name, 0
	if t.name == "" {
		t.name = r.Callsign
	}
	tr.byAddr[key] = t
	l := make([]float64, len(classList))
	for i := range classList {
		c := &classList[i]
		l[i] = typeFits(c, r)
		if r.Length > 0 {
			x := (r.Length - c.Length) / (0.25*c.Length + 2)
			l[i] *= math.Exp(-x*x/2) + 0.01
		}
	}
	t.belief.add(l, 1)
}

// takes says whether the track of an address, or nil for a new address, may be
// joined to this one: what is known of it also fits this one for the time in
// which this one was seen. One report may match by chance, not all. To take the
// place of another name takes two besides the one at hand.
func (t *track) takes(o *track) bool {
	if o == nil {
		return t.address == ""
	}
	n := 0
	for i := range o.past {
		m := &o.past[i].m
		if m.t < t.past[0].m.t || m.t > t.last {
			continue
		}
		if ob := m.observation(); t.match(&ob).d2 > 1.5*ob.gate() {
			return false
		}
		if m.t > t.vouched {
			n++
		}
	}
	return t.address == "" || n >= 2
}

// unite joins two tracks and keeps the books.
func (tr *Tracker) unite(a, b *track) *track {
	keep, other := join(a, b)
	tr.revive(keep)
	tr.drop(other)
	other.confirmed, other.past = false, nil // nothing left for late files
	if keep.address != "" {
		tr.byAddr[keep.address] = keep
	}
	return keep
}

// revive brings a dropped track back.
func (tr *Tracker) revive(t *track) {
	if !t.dead {
		return
	}
	t.dead = false
	tr.gone = slices.DeleteFunc(tr.gone, func(o *track) bool { return o == t })
	if !slices.Contains(tr.live, t) {
		tr.live = append(tr.live, t)
	}
}

// typeFits compares what an entity says it is with a class: 1 if the words
// match, less if only the system fits. A few enter the wrong type or none.
func typeFits(c *class.Class, r *feed.Report) float64 {
	k := wire.ParseKind(r.Domain)
	switch r.System {
	case "AIS":
		k = wire.Maritime
	case "ADS-B": // also from the ground
		k = wire.Air
	}
	s := strings.ToLower(r.Type)
	for _, w := range typeWords[c.ID] {
		if s != "" && strings.Contains(s, w) {
			return 1
		}
	}
	switch {
	case c.Kind != k && c.Also != k:
		return 0.002
	case s == "" || s == "other":
		return 0.5
	}
	return 0.03
}

// typeWords are parts of the ship types of AIS message 5, the emitter categories
// of ADS-B and the words of fleet operators that fit a class.
var typeWords = map[string][]string{
	"car": {"car"}, "pickup": {"pickup", "light goods"}, "box_truck": {"truck"}, "tractor_trailer": {"truck", "trailer"}, "bus": {"bus"},
	"container_ship": {"cargo"}, "bulk_carrier": {"cargo"}, "tanker": {"tanker"}, "ferry": {"passenger"}, "fishing_boat": {"fishing"},
	"patrol_boat": {"law enforcement", "search and rescue"}, "frigate": {"military"}, "fast_boat": {"pleasure", "high speed"},
	"airliner": {"(a3)"}, "widebody": {"(a5)"}, "turboprop": {"(a2)"}, "business_jet": {"(a2)"}, "light_aircraft": {"(a1)"}, "helicopter": {"(a7)"},
	"fighter": {"(a6)"}, "transport": {"(a3)"}, "drone": {"(b6)"}, "seaplane": {"(a2)", "(a1)"},
}

// signal adds what an emitter says about the class. Only signals with a
// position can be given to a track, and they do not move it: they are good to
// kilometres, the tracks to far less.
func (tr *Tracker) signal(s *feed.Signal) {
	if s.Position == nil {
		return
	}
	m := measurement{t: seconds(s.Collected), is: domainIs(wire.Unknown, 1), lon: s.Position.Lon, lat: s.Position.Lat, cov: s.Position.ENU()}
	o := m.observation()
	f := tr.fits(&o, 5*math.Sqrt(m.cov[0]+m.cov[3]), func(*track) bool { return true })
	if len(f) == 0 || !clearly(f) {
		return
	}
	l := make([]float64, len(classList))
	for i := range classList {
		for _, g := range s.Emitters {
			l[i] += g.Prob * carries(g.Name, &classList[i])
		}
		l[i] += 0.05
	}
	f[0].t.belief.add(l, 0.5)
	tr.told(f[0].t, s.ID)
}

// carriers says which classes have an emitter of a kind, and how likely about.
// It is common knowledge: ships of size carry X and S band radars and VHF
// (SOLAS V/19), aircraft transponders, altimeters and airband radios. All other
// classes are taken not to have it.
var carriers = map[string]map[string]float64{
	"marine_navigation_radar_x":     {"container_ship": 1, "bulk_carrier": 1, "tanker": 1, "ferry": 1, "patrol_boat": 1, "frigate": 1, "fishing_boat": 0.3},
	"marine_navigation_radar_s":     {"container_ship": 1, "bulk_carrier": 1, "tanker": 1, "ferry": 1, "frigate": 0.3},
	"small_boat_radar":              {"fishing_boat": 1, "fast_boat": 0.5, "amphibious_vehicle": 0.4, "patrol_boat": 0.3},
	"naval_surveillance_radar":      {"frigate": 1, "patrol_boat": 0.5},
	"tracking_radar":                {"frigate": 1},
	"mobile_air_surveillance_radar": {"radar_vehicle": 1},
	"airborne_weather_radar":        {"airliner": 1, "widebody": 1, "turboprop": 1, "business_jet": 1, "transport": 1, "helicopter": 0.5, "seaplane": 0.5},
	"airborne_pulse_doppler_radar":  {"fighter": 1},
	"radar_altimeter":               {"airliner": 1, "widebody": 1, "turboprop": 1, "business_jet": 1, "transport": 1, "helicopter": 0.8, "seaplane": 0.8, "fighter": 1},
	"transponder_1090":              {"airliner": 1, "widebody": 1, "turboprop": 1, "business_jet": 1, "transport": 1, "helicopter": 0.9, "seaplane": 0.9, "fighter": 0.5, "light_aircraft": 0.9, "drone": 0.5},
	"marine_vhf_voice":              {"container_ship": 1, "bulk_carrier": 1, "tanker": 1, "ferry": 1, "patrol_boat": 1, "frigate": 1, "fishing_boat": 0.9, "fast_boat": 0.5},
	"airband_voice":                 {"airliner": 1, "widebody": 1, "turboprop": 1, "business_jet": 1, "transport": 1, "helicopter": 1, "seaplane": 1, "fighter": 1, "light_aircraft": 1},
	"land_mobile_radio":             {"car": 0.1, "pickup": 0.2, "box_truck": 0.2, "tractor_trailer": 0.2, "bus": 0.4},
	"tactical_vhf_radio":            {"tracked_vehicle": 0.8, "radar_vehicle": 0.8, "amphibious_vehicle": 0.6},
	"drone_datalink":                {"drone": 1},
	"asset_tracking_terminal":       {"box_truck": 0.2, "tractor_trailer": 0.4, "fishing_boat": 0.4},
	"l_band_satellite_terminal":     {"container_ship": 1, "bulk_carrier": 1, "tanker": 1, "ferry": 1, "patrol_boat": 0.7, "frigate": 0.7, "airliner": 0.5, "widebody": 1, "business_jet": 0.6, "transport": 0.6},
	"ku_band_satellite_terminal":    {"container_ship": 0.8, "bulk_carrier": 0.4, "tanker": 0.6, "ferry": 0.7, "frigate": 1, "airliner": 0.4, "widebody": 0.7, "drone": 0.7},
}

// carries says how likely a class has an emitter of a kind; of a kind that is
// not in the table nobody knows.
func carries(emitter string, c *class.Class) float64 {
	if m, ok := carriers[emitter]; ok {
		return m[c.ID]
	}
	return 0.3
}

// told notes a file that changed the class of a track but not its motion.
func (tr *Tracker) told(t *track, id string) {
	t.sources = append(t.sources, id)
	if !t.dead {
		t.dirty = true
		tr.due(t)
	}
}

func classifierFit(c *feed.Classified) []float64 {
	l := make([]float64, len(classList))
	for i := range l {
		l[i] = 0.02
	}
	for _, g := range c.Classes {
		if i, ok := classIndex[g.Name]; ok {
			l[i] += g.Prob
		}
	}
	return l
}

// classified uses one object from an image: it tells the class of a track that
// was there at the time, or else is a still object.
func (tr *Tracker) classified(c *feed.Classified) {
	m := measurement{t: seconds(c.Collected), kind: wire.Unknown, is: domainIs(wire.Unknown, 1), lon: c.Position.Lon, lat: c.Position.Lat, cov: c.Position.ENU()}
	o := m.observation()
	f := tr.fits(&o, 200, func(t *track) bool { return t.radarNear(m.t, 1800) || t.address != "" })
	if len(f) > 0 && clearly(f) && f[0].gain > 3 {
		l := classifierFit(c)
		for i := range l { // an image may show something else, or nothing
			l[i] = c.Confidence*l[i] + (1-c.Confidence)*0.04
		}
		f[0].t.belief.add(l, 0.8)
		tr.told(f[0].t, c.ID)
		return
	}
	tr.still.add(tr, c)
}

// A still is something that stands where an image showed it: a ship at its
// berth, a parked aircraft or vehicle. It has no motion model; more images at
// the same place make it surer.
type still struct {
	id        string
	t         float64
	lon, lat  float64
	cov       geo.Cov3
	kind      wire.Kind
	belief    belief
	doubt     float64 // that nothing is there
	seq, hits int
	sources   []string
}

// stills are kept by place, in cells of about a kilometre.
type stills map[[2]int][]*still

const (
	stillCell    = 0.01
	stillForget  = 36 * 3600 // seconds without a new image
	stillBelieve = 0.2       // doubt at which one is written
)

func cellOf(lon, lat float64) [2]int {
	return [2]int{int(math.Floor(lon / stillCell)), int(math.Floor(lat / stillCell))}
}

func (s stills) count() (n int) {
	for _, l := range s {
		for _, o := range l {
			if o.seq > 0 {
				n++
			}
		}
	}
	return
}

func (s stills) add(tr *Tracker, c *feed.Classified) {
	at, cov := seconds(c.Collected), c.Position.ENU()
	kind := wire.ParseKind(c.Domain)
	cell := cellOf(c.Position.Lon, c.Position.Lat)
	var best *still
	closest := 13.8
	for dx := -1; dx <= 1; dx++ {
		for dy := -1; dy <= 1; dy++ {
			for _, o := range s[[2]int{cell[0] + dx, cell[1] + dy}] {
				e, n := geo.Offset(o.lon, o.lat, c.Position.Lon, c.Position.Lat)
				// Two images also differ by where on the object they put the point.
				slack := 9 + c.Length*c.Length/400
				ee, en, nn := cov[0]+o.cov[0]+slack, cov[1]+o.cov[1], cov[3]+o.cov[3]+slack
				if d := (e*e*nn - 2*e*n*en + n*n*ee) / (ee*nn - en*en); o.kind == kind && o.t != at && d < closest {
					best, closest = o, d
				}
			}
		}
	}
	if best == nil {
		best = &still{id: trackID("S", c.ID), lon: c.Position.Lon, lat: c.Position.Lat, cov: cov, kind: kind, belief: newBelief(), doubt: 1}
		s[cell] = append(s[cell], best)
	} else {
		w := best.cov[0] / (best.cov[0] + cov[0])
		best.lon += w * (c.Position.Lon - best.lon)
		best.lat += w * (c.Position.Lat - best.lat)
		for i := range cov {
			best.cov[i] = (1-w)*(1-w)*best.cov[i] + w*w*cov[i]
		}
	}
	best.t = max(best.t, at)
	best.hits++
	best.doubt *= 1 - min(max(c.Confidence, 0), 0.99)
	best.belief.add(classifierFit(c), 0.8)
	best.sources = append(best.sources, c.ID)
	if best.doubt <= stillBelieve {
		best.write(tr, "confirmed")
	}
}

func (o *still) write(tr *Tracker, status string) {
	g := gauss{lon: o.lon, lat: o.lat}
	c := o.cov
	g.p[0][0], g.p[0][1], g.p[1][0], g.p[1][1], g.p[2][2] = c[0]+1, c[1], c[1], c[3]+1, 100
	for i := 3; i < 6; i++ {
		g.p[i][i] = 0.01
	}
	o.seq++
	p := feed.TrackPoint{Classes: o.belief.guesses(), Status: status, Hits: o.hits, Sources: o.sources}
	p.ID, p.Kind, p.State = o.id, o.kind, g.state(o.t)
	o.sources = nil
	tr.publish(p, o.seq)
}

// forget drops what no image has shown for long.
func (s stills) forget(tr *Tracker) {
	var old []*still
	for cell, l := range s {
		keep := l[:0]
		for _, o := range l {
			if tr.now-o.t > stillForget {
				if o.seq > 0 {
					old = append(old, o)
				}
			} else {
				keep = append(keep, o)
			}
		}
		if clear(l[len(keep):]); len(keep) == 0 {
			delete(s, cell)
		} else {
			s[cell] = keep
		}
	}
	slices.SortFunc(old, func(a, b *still) int { return strings.Compare(a.id, b.id) })
	for _, o := range old {
		o.write(tr, "dropped")
	}
}
