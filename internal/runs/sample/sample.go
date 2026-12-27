// Package sample writes a small made-up run with files of every feed, to test
// what reads runs. Nothing in it obeys physics; for that there is sim hifi.
package sample

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Start is when the sample begins.
var Start = time.Date(2027, 1, 4, 22, 30, 0, 0, time.UTC)

const Sensor = "MTI-07"

// Run holds what was written, for tests to compare with.
type Run struct {
	Prefix string
	Counts map[string]int
	store  *objstore.Store
	ctx    context.Context
	g      *errgroup.Group
	r      *rand.Rand
	links  []run.LinkRow
	states []run.StateRow
	seq    int
}

type entity struct {
	id, class string
	kind      wire.Kind
	lon, lat  float64
	ve, vn    float64
}

func (e entity) at(dt float64) (lon, lat float64) {
	return geo.Step(e.lon, e.lat, e.ve*dt, e.vn*dt)
}

var classes = [3][2]string{{"tractor_trailer", "ground"}, {"container_ship", "maritime"}, {"airliner", "air"}}

// New makes a writer for a run and writes what every run has at its start.
func New(ctx context.Context, s *objstore.Store, prefix string) (*Run, error) {
	r := &Run{Prefix: prefix, Counts: map[string]int{}, store: s, ctx: ctx, r: rand.New(rand.NewPCG(1, 2)), g: &errgroup.Group{}}
	r.g.SetLimit(48)
	var es []run.Entry
	for _, e := range entities() {
		es = append(es, run.Entry{ID: e.id, Class: e.class, Title: e.class, Kind: e.kind.String(), Persona: "civil", Name: "NAME " + e.id, Length: 100, Width: 20, Height: 10})
	}
	r.json("truth/scenario.yaml", "sample")
	r.json("truth/entities.json", es)
	r.json("truth/sites.json", []map[string]any{{"ID": "P-01", "Name": "Limassol port", "Kind": "port", "Lon": 33.01, "Lat": 34.65, "Radius": 1500}})
	r.json("in/sensors/sensors.json", []wire.Sensor{{Satellite: Sensor, HalfFOVDeg: 45}})
	return r, r.g.Wait()
}

func entities() []entity {
	var out []entity
	for i := range 60 {
		c := classes[i%3]
		a := float64(i) * 2.4
		speed := [3]float64{20, 8, 220}[i%3]
		out = append(out, entity{fmt.Sprintf("E-%05d", i+1), c[0], wire.ParseKind(c[1]), 33 + 0.05*float64(i%10) + 0.01*float64(i/10), 34.2 + 0.05*float64(i%7), speed * math.Sin(a), speed * math.Cos(a)})
	}
	return out
}

func (r *Run) put(key string, b []byte) {
	r.g.Go(func() error { return r.store.Put(r.ctx, r.Prefix+"/"+key, b) })
}

func (r *Run) json(key string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	r.put(key, b)
}

func (r *Run) header(name string, at time.Time, delay time.Duration, sensor string) feed.Header {
	r.seq++
	at = at.Truncate(time.Millisecond)
	return feed.Header{ID: fmt.Sprintf("%s-%06d", name[:3], r.seq), Feed: name, Collected: at, Available: at.Add(delay), Sensor: sensor}
}

func (r *Run) file(h feed.Header, v any, who ...string) {
	r.json("in/"+feed.Key(h.Feed, h.Available, h.ID, "json"), v)
	r.link(h, who...)
}

func (r *Run) link(h feed.Header, who ...string) {
	r.Counts[h.Feed]++
	for _, e := range who {
		r.links = append(r.links, run.LinkRow{ID: h.ID, Feed: h.Feed, Entity: e, Collected: h.Collected.UnixMilli(), Available: h.Available.UnixMilli()})
	}
}

func (r *Run) place(lon, lat, alt, sigma float64) feed.Position {
	lon, lat = geo.Step(lon, lat, r.r.NormFloat64()*sigma, r.r.NormFloat64()*sigma)
	return feed.FromENU(lon, lat, alt, geo.Cov3{sigma * sigma, 0.4 * sigma * sigma, 0, sigma * sigma, 0, sigma * sigma})
}

// Minute writes the files of one minute of simulated time, with one detection
// of each entity every few seconds, and then the clock.
func (r *Run) Minute(m, detections int, state string) error {
	at := Start.Add(time.Duration(m) * time.Minute)
	es := entities()
	sat := feed.Platform{Pos: geo.ToECEF(34, 36, 700e3), Vel: geo.Vec3{7000, 0, 0}}
	for i := range detections {
		e := es[i%len(es)]
		t := at.Add(time.Duration(i) * time.Minute / time.Duration(detections+1))
		lon, lat := e.at(t.Sub(Start).Seconds())
		h := r.header(feed.MTI, t, 0, Sensor)
		// What is due within the minute, so that the clock below is right.
		p := make([]float32, 160)
		for k := range p {
			p[k] = float32(-18 + 3*r.r.NormFloat64())
			if k > 50 && k < 110 {
				p[k] += float32(20 + 8*math.Sin(float64(k)))
			}
		}
		r.file(h, feed.Detection{Header: h, Mode: e.kind.String(), Dwell: fmt.Sprintf("d-%d", m), Position: r.place(lon, lat, 0, 30), Platform: sat, Range: 1.1e6, RangeSigma: 5, CrossSigma: 90,
			RangeRate: e.ve, RateSigma: 0.3, SNR: 17, RCS: 32.5, RCSSigma: 1.2, Grazing: 38, LookBearing: 45, Frequency: 9.6e9, Polarization: "HH", DwellSeconds: 0.2, FalseAlarmPFA: 1e-6,
			HRR: feed.HRR{Bandwidth: 5e8, Resolution: 0.4, BinSpacing: 0.3, Window: "taylor", RefBin: 80, Noise: -18, Profile: p}}, e.id)
	}
	for _, e := range es {
		lon, lat := e.at(at.Sub(Start).Seconds())
		r.states = append(r.states, run.StateRow{Object: e.id, Kind: e.kind.String(), T: at.UnixMilli(), Lon: lon, Lat: lat, VE: float32(e.ve), VN: float32(e.vn), Class: e.class, Phase: "underway"})
	}
	late := time.Duration(1+m%3) * 7 * time.Minute
	e := es[m%len(es)]
	lon, lat := e.at(at.Sub(Start).Seconds())
	region := [][2]float64{{30, 32}, {37, 32}, {37, 38}, {30, 38}}
	h := r.header(feed.Signals, at.Add(-late), late, "SIG-02")
	s := feed.Signal{Header: h, Level: [3]string{"detection", "bearing", "geolocation"}[m%3], Collectors: []string{"SIG-02"}, Platform: sat, End: h.Collected.Add(12 * time.Second), Region: region,
		Params:   feed.SignalParams{Frequency: 9410, FrequencySigma: 0.4, Bandwidth: 2, PRI: 1000, PRISigma: 2, PRIType: "stagger", PulseWidth: 0.8, ScanType: "circular", ScanPeriod: 2.5, Power: -92, SNR: 14, Pulses: 320},
		Emitters: []feed.Guess{{Name: "marine_navigation_radar", Prob: 0.7}, {Name: "coastal_surveillance_radar", Prob: 0.3}}}
	if m%3 == 1 {
		s.Bearing = &feed.Bearing{Azimuth: 200, Sigma: 1.5, Line: [][2]float64{{34, 36}, {33.4, 34.5}, {32.8, 33}}}
	} else if m%3 == 2 {
		p := r.place(lon, lat, 0, 4000)
		s.Position, s.Method = &p, "tdoa"
	}
	r.file(h, s, e.id)
	h = r.header(feed.SelfReports, at.Add(-late), late, "AIS")
	hdg := 47.0
	r.file(h, feed.Report{Header: h, System: "AIS", Address: "212000001", Name: "NAME " + e.id, Type: "cargo", Domain: e.kind.String(), Position: r.place(lon, lat, 0, 10), Speed: 8, Course: 45, Heading: &hdg, Status: "under way using engine", Length: 180, Beam: 28}, e.id)
	if m%5 == 0 {
		if err := r.picture(at.Add(-2*time.Hour), at, es[:6]); err != nil {
			return err
		}
		tk := wire.Task{ID: fmt.Sprintf("T-%d", m), Name: "Limassol port", Polygon: [][2]float64{{32.98, 34.6}, {33.05, 34.6}, {33.05, 34.7}, {32.98, 34.7}}, Start: at.Add(time.Hour), End: at.Add(time.Hour + time.Minute), Satellite: "IMG-01", Priority: 2, Status: "planned", Version: 1, Updated: at}
		r.json("in/"+feed.Key(feed.Tasks, at, fmt.Sprintf("%s-v1", tk.ID), "json"), tk)
	}
	for i, e := range es[:20] {
		lon, lat := e.at(at.Sub(Start).Seconds())
		p := feed.TrackPoint{Track: wire.Track{ID: fmt.Sprintf("T%03d", i+1), Issued: at.UnixMilli(), Kind: e.kind, State: wire.State{T: at.UnixMilli(), Lon: lon, Lat: lat}}, Classes: []feed.Guess{{Name: e.class, Prob: 0.8}}, Name: "NAME " + e.id, Status: "confirmed", Hits: m + 1}
		for _, k := range []int{0, 6, 11, 15, 18, 20} {
			p.Cov[k] = 400
		}
		p.Sources = []string{fmt.Sprintf("mti-%06d", max(1, r.seq-i))}
		r.json("out/"+feed.Key(feed.Tracks, at, p.ID, "json"), p)
		r.Counts[feed.Tracks]++
	}
	// The promise of the publisher: all of a minute before the next.
	if err := r.g.Wait(); err != nil {
		return err
	}
	return r.Clock(at.Add(time.Minute), state)
}

// Clock writes clock.json.
func (r *Run) Clock(now time.Time, state string) error {
	return feed.WriteClock(r.ctx, r.store, r.Prefix, feed.Clock{Run: r.Prefix, Start: Start, End: Start.Add(3 * time.Hour), Now: now, Published: now, Speed: 60, Achieved: 60, State: state, Wall: time.Now()})
}

// Truth writes the states and links so far.
func (r *Run) Truth(until time.Time) error {
	name := until.Format("20060102T150405") + ".parquet"
	st, ln := objstore.NewFile[run.StateRow](), objstore.NewFile[run.LinkRow]()
	for _, f := range []func() error{func() error { return st.Write(r.states) }, func() error { return ln.Write(r.links) },
		func() error { return st.Save(r.ctx, r.store, r.Prefix+"/truth/states/"+name) }, func() error { return ln.Save(r.ctx, r.store, r.Prefix+"/truth/links/"+name) }} {
		if err := f(); err != nil {
			return err
		}
	}
	r.states, r.links = nil, nil
	return nil
}

func (r *Run) picture(taken, due time.Time, es []entity) error {
	const w, ht = 1200, 900
	h := r.header(feed.Imagery, taken, due.Sub(taken), "IMG-01")
	m := feed.Image{Header: h, Kind: [2]string{"optical", "sar"}[r.seq%2], Task: "T-0", Target: "Limassol port", Width: w, Height: ht, GSD: 3, Resolution: 3.5, OffNadir: 20, Grazing: 67, LookBearing: 100, SunElevation: 31, SunAzimuth: 160, Cloud: 0.1, Bits: 11, GeoSigma: 6,
		Corners: [4][2]float64{{32.99, 34.66}, {33.029, 34.66}, {33.029, 34.636}, {32.99, 34.636}}}
	pix := make([]uint16, w*ht)
	for i := range pix {
		x, y := i%w, i/w
		pix[i] = uint16(300 + 120*math.Sin(float64(x)/90) + 40*r.r.Float64())
		if (x/80+y/60)%7 == 0 {
			pix[i] += 700
		}
	}
	t, err := TIFF(pix, w, ht, m)
	if err != nil {
		return err
	}
	key := feed.Key(h.Feed, h.Available, h.ID, "tif")
	r.put("in/"+key, t)
	var who []string
	for i, e := range es {
		who = append(who, e.id)
		c := r.header(feed.Classification, taken, due.Sub(taken)+time.Second, "ATR-1")
		x, y := 100+float64(i)*170, 200+float64(i)*80
		r.file(c, feed.Classified{Header: c, Image: h.ID, ImageKey: key, Position: r.place(32.99+x/w*0.039, 34.66-y/ht*0.024, 0, 8), Box: [4]float64{x - 30, y - 12, x + 30, y + 12}, Heading: 90, Length: 180, Width: 30, Domain: e.kind.String(),
			Classes: []feed.Guess{{Name: e.class, Prob: 0.62}, {Name: "bulk_carrier", Prob: 0.3}, {Name: "ferry", Prob: 0.08}}, Confidence: 0.9}, e.id)
	}
	r.link(h, who...)
	return nil
}

// TIFF makes a plain 16-bit grey TIFF whose description comes last.
func TIFF(pix []uint16, w, h int, m any) ([]byte, error) {
	d, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	d = append(d, 0)
	var b bytes.Buffer
	le := binary.LittleEndian
	put := func(v any) { binary.Write(&b, le, v) }
	data := 8
	dir := data + 2*len(pix)
	tags := [][3]uint32{{256, 4, uint32(w)}, {257, 4, uint32(h)}, {258, 3, 16}, {259, 3, 1}, {262, 3, 1}, {270, 2, 0}, {273, 4, uint32(data)}, {277, 3, 1}, {278, 4, uint32(h)}, {279, 4, uint32(2 * len(pix))}}
	b.WriteString("II")
	put(uint16(42))
	put(uint32(dir))
	put(pix)
	put(uint16(len(tags)))
	for _, t := range tags {
		n := uint32(1)
		if t[0] == 270 {
			n, t[2] = uint32(len(d)), uint32(dir+2+12*len(tags)+4)
		}
		put(uint16(t[0]))
		put(uint16(t[1]))
		put(n)
		put(t[2])
	}
	put(uint32(0))
	b.Write(d)
	return b.Bytes(), nil
}
