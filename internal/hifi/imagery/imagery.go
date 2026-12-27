// Package imagery plans and takes optical and SAR images of ports, airfields
// and ground sites. plan.go decides what to take and publishes tasks; scene.go
// copies what is there at the moment of an image; optical.go and sar.go draw it
// when the file is due, hours later.
package imagery

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

// Plane is a few equal satellites, evenly spread along one sun-synchronous orbit.
type Plane struct {
	Prefix     string  `yaml:"prefix"`
	Count      int     `yaml:"count"`
	LocalTime  float64 `yaml:"local_time_h"` // mean solar time when it crosses the equator southwards
	AltitudeKm float64 `yaml:"altitude_km"`
	Anomaly    float64 `yaml:"anomaly_deg"` // of the first satellite
	// MinAngle and MaxAngle limit the angle between the line of sight and the
	// vertical at the target.
	MinAngle   float64 `yaml:"min_incidence_deg"`
	MaxAngle   float64 `yaml:"max_incidence_deg"`
	GSD        float64 `yaml:"gsd_m"`
	Resolution float64 `yaml:"resolution_m"`
	Pixels     int     `yaml:"pixels"`           // a side
	GeoSigma   float64 `yaml:"geolocation_m"`    // on each axis; CE90 is 2.15 times this
	SlewRate   float64 `yaml:"slew_deg_s"`       // turning from one target to the next
	Settle     float64 `yaml:"settle_s"`         // before an image can start
	PassLimit  int     `yaml:"images_per_orbit"` // power and memory allow no more
}

type Config struct {
	Optical []Plane `yaml:"optical"`
	SAR     []Plane `yaml:"sar"`
	// PlanEvery is the time between two plans; each covers Horizon.
	PlanEvery time.Duration `yaml:"plan_every"`
	Horizon   time.Duration `yaml:"horizon"`
	// AdHoc is the number of sudden requests a day.
	AdHoc float64 `yaml:"ad_hoc_per_day"`
	// Delay is the median time from image to delivery at middling priority.
	Delay time.Duration `yaml:"median_delay"`
	// Clouds above this forecast share keep optical images from being planned.
	MaxCloud float64 `yaml:"max_cloud_forecast"`
	// Demand scales how soon a place is wanted again, and so the number of images.
	Demand float64 `yaml:"demand"`
}

// Defaults is a mixed set of commercial-like satellites. Orbits, half-metre
// pixels, agility and location errors are what operators of very-high-resolution
// satellites publish; no single one is copied.
func Defaults() Config {
	return Config{
		Optical: []Plane{
			{Prefix: "EO-A", Count: 2, LocalTime: 10.5, AltitudeKm: 620, Anomaly: 20, MaxAngle: 38, GSD: 0.5, Resolution: 0.6, Pixels: 3072, GeoSigma: 1.7, SlewRate: 2.5, Settle: 5, PassLimit: 14},
			{Prefix: "EO-B", Count: 2, LocalTime: 13.25, AltitudeKm: 500, Anomaly: 75, MaxAngle: 38, GSD: 0.6, Resolution: 0.7, Pixels: 2560, GeoSigma: 2.3, SlewRate: 2, Settle: 6, PassLimit: 10},
		},
		SAR: []Plane{
			{Prefix: "SAR-A", Count: 2, LocalTime: 6, AltitudeKm: 515, Anomaly: 40, MinAngle: 20, MaxAngle: 45, GSD: 0.5, Resolution: 0.8, Pixels: 3072, GeoSigma: 0.7, SlewRate: 1.5, Settle: 4, PassLimit: 8},
			{Prefix: "SAR-B", Count: 2, LocalTime: 22.5, AltitudeKm: 560, Anomaly: 110, MinAngle: 20, MaxAngle: 45, GSD: 0.6, Resolution: 1, Pixels: 2560, GeoSigma: 0.9, SlewRate: 1.5, Settle: 4, PassLimit: 8},
		},
		PlanEvery: 3 * time.Hour, Horizon: 27 * time.Hour, AdHoc: 5, Delay: 8 * time.Hour, MaxCloud: 0.6, Demand: 1,
	}
}

// Kinds of image, as in feed.Image.
const (
	optical = "optical"
	sar     = "sar"
)

// sat is a satellite with its camera or radar.
type sat struct {
	*space.Satellite
	Plane
	kind string
}

type System struct {
	env    hifi.Env
	cfg    Config
	shot   func(hifi.Shot, hifi.Emit)
	sats   []*sat
	plan   *planner
	rnd    *rand.Rand // of delays and location errors
	images int
	render chan struct{} // holds one entry for every image being drawn
	ahead  []pending     // images whose drawing has not begun, in no order
}

// pending is an image that waits for its delivery.
type pending struct {
	due  time.Time
	draw func() ([]byte, error) // works once and keeps the result
}

// headStart is how long before its delivery an image may be drawn, so that the
// simulation need not wait for it.
const headStart = 20 * time.Minute

// New makes the system. shot, if not nil, is called for every image taken, on
// the goroutine that calls Step and with the same emit.
func New(env hifi.Env, cfg Config, shot func(hifi.Shot, hifi.Emit)) (*System, error) {
	if cfg.PlanEvery < time.Minute || cfg.Horizon < cfg.PlanEvery || cfg.Delay <= 0 || cfg.Demand <= 0 {
		return nil, fmt.Errorf("plan_every, horizon, median_delay and demand must be sensible, not %v, %v, %v and %v", cfg.PlanEvery, cfg.Horizon, cfg.Delay, cfg.Demand)
	}
	s := &System{env: env, cfg: cfg, shot: shot, rnd: env.Rand("imagery images"), render: make(chan struct{}, 2)}
	number := 71000
	for _, k := range []struct {
		kind   string
		planes []Plane
	}{{optical, cfg.Optical}, {sar, cfg.SAR}} {
		for _, p := range k.planes {
			if p.Pixels < 256 || p.Pixels > 4096 || p.GSD < 0.2 || p.MaxAngle <= p.MinAngle || p.MaxAngle > 60 {
				return nil, fmt.Errorf("%s: pixels must be 256 to 4096, gsd_m at least 0.2 and max_incidence_deg above the minimum and at most 60", p.Prefix)
			}
			sats, err := p.make(env.Start, number)
			if err != nil {
				return nil, err
			}
			number += 20
			for _, o := range sats {
				s.sats = append(s.sats, &sat{o, p, k.kind})
			}
		}
	}
	go shared() // takes a moment; ready long before the first image
	s.plan = newPlanner(env, cfg, s.sats, env.World.Sites())
	return s, nil
}

// make puts the satellites of a plane into orbit.
func (p Plane) make(start time.Time, number int) ([]*space.Satellite, error) {
	// The orbit turns with the mean sun at this inclination (Vallado, Fundamentals
	// of Astrodynamics, eq. 11-13 with J2 only).
	a := (geo.A + p.AltitudeKm*1000) / 12352e3
	incl := math.Acos(-math.Pow(a, 3.5)) / geo.Deg
	// The mean sun's right ascension, and from it the ascending node, which is
	// half a day away from the descending one.
	d := float64(start.Unix())/86400 + 2440587.5 - 2451545.0
	raan := 280.46 + 0.9856474*d + p.LocalTime*15
	// Seen from the orbit, the sight line leaves the vertical by less than at the target.
	half := math.Asin(math.Sin(p.MaxAngle*geo.Deg)*geo.A/(geo.A+p.AltitudeKm*1000)) / geo.Deg
	return space.Shell{Prefix: p.Prefix, Total: p.Count, Planes: 1, Inclination: incl, AltitudeKm: p.AltitudeKm,
		HalfFOV: half, RAAN: math.Mod(math.Mod(raan, 360)+360, 360), Anomaly: p.Anomaly}.Make(start, number)
}

func (s *System) Name() string { return "imagery" }

func (s *System) Satellites() []*space.Satellite {
	o := make([]*space.Satellite, len(s.sats))
	for i, x := range s.sats {
		o[i] = x.Satellite
	}
	return o
}

// Step plans when a plan is due and takes the images of this second.
func (s *System) Step(ctx context.Context, emit hifi.Emit) error {
	now := s.env.World.Now()
	for _, t := range s.plan.step(now) {
		emit(taskItem(t, now))
	}
	for _, t := range s.plan.due(now) {
		s.take(t, emit)
	}
	// Draw ahead only while there is room. A run that catches up with where it was
	// passes over most images without needing them.
	s.ahead = slices.DeleteFunc(s.ahead, func(p pending) bool {
		if now.Before(p.due.Add(-headStart)) {
			return false
		}
		if now.Before(p.due) && len(s.render) == cap(s.render) {
			return false
		}
		if now.Before(p.due) {
			go p.draw()
		}
		return true
	})
	return ctx.Err()
}

// take makes one image of what is there now.
func (s *System) take(t *task, emit hifi.Emit) {
	s.images++
	id := fmt.Sprintf("img-%05d", s.images)
	shift := [2]float64{s.rnd.NormFloat64() * t.sat.GeoSigma, s.rnd.NormFloat64() * t.sat.GeoSigma}
	available := t.at.Add(s.delay(t.prio)).Truncate(time.Millisecond)
	sc := newScene(s.env, t, shift, s.rnd.Uint64())
	im := sc.describe(feed.Header{ID: id, Feed: feed.Imagery, Collected: t.at, Available: available, Sensor: t.sat.Name}, t)
	objects, clutter := sc.objects()
	var seen []string
	for _, o := range objects {
		if o.Visible > 0 {
			seen = append(seen, o.Entity)
		}
	}
	draw := sync.OnceValues(func() ([]byte, error) {
		// Drawing takes seconds and tens of megabytes: few at a time.
		s.render <- struct{}{}
		defer func() { <-s.render }()
		return sc.file(im)
	})
	s.ahead = append(s.ahead, pending{available, draw})
	emit(hifi.Item{Header: im.Header, Ext: "tif", Entities: seen, Data: draw})
	if s.shot != nil {
		s.shot(hifi.Shot{Image: im, Key: feed.Key(feed.Imagery, available, id, "tif"), Objects: objects, Clutter: clutter,
			ToGround: sc.toGround, Shift: shift}, emit)
	}
}

// delay is the time from an image to its delivery: waiting for a ground station,
// then the queue and the processing, where urgent images go first. Over all
// images about one in ten takes under 3 hours and one in a hundred two days.
func (s *System) delay(priority int) time.Duration {
	station := 0.2 + 1.3*s.rnd.Float64()                                        // hours: the next pass over a station
	factor := []float64{0.45, 0.8, 1.05, 1.35, 1.6}[max(1, min(5, priority))-1] // of the queue
	queue := (s.cfg.Delay.Hours() - 0.9) * factor * math.Exp(0.78*s.rnd.NormFloat64())
	return time.Duration(min(station+queue, 60) * float64(time.Hour))
}

func taskItem(t *task, now time.Time) hifi.Item {
	w := t.wire
	return hifi.Item{Header: feed.Header{ID: fmt.Sprintf("%s-v%d", w.ID, w.Version), Feed: feed.Tasks, Collected: now, Available: now, Sensor: t.sat.Name},
		Ext: "json", Data: func() ([]byte, error) { return json.Marshal(w) }}
}

// sorted returns a sorted copy.
func sorted[T cmp.Ordered](v []T) []T {
	o := slices.Clone(v)
	slices.Sort(o)
	return o
}
