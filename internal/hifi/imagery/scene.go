package imagery

import (
	"encoding/json"
	"math"
	"math/rand/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery/geotiff"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// scene is all that an image shows, copied at the moment it was taken. Drawing
// it later reads nothing that changes.
type scene struct {
	frame
	kind    string
	sat     *sat // only its fixed settings are read
	site    *world.Site
	look    look
	sunEl   float64 // radians
	sunAz   float64
	weather world.Weather
	seed    uint64
	shift   [2]float64
	things  []actor
	clouds  cloudField
	cloudy  float64 // share of the image under cloud
}

// actor is an entity in the scene.
type actor struct {
	*world.Entity
	world.State
	e, n  float64 // local metres
	above float64 // height over the ground
	speed float64
}

func newScene(env hifi.Env, t *task, shift [2]float64, seed uint64) *scene {
	st := t.need.site
	lon, lat := st.Lon+t.aim[0]/111e3/math.Cos(st.Lat*geo.Deg), st.Lat+t.aim[1]/111e3
	pos, vel := t.sat.At(t.at)
	l := lookAt(geo.ToECEF(lon, lat, st.Alt), pos, vel)
	s := &scene{frame: t.frame(l), kind: t.sat.kind, sat: t.sat, site: st, look: l, weather: env.World.Weather(st.Lon, st.Lat, t.at), seed: seed, shift: shift}
	el, az := space.Sun(st.Lon, st.Lat, t.at)
	s.sunEl, s.sunAz = el*geo.Deg, az*geo.Deg
	if s.kind == optical {
		s.clouds = newClouds(s)
		s.cloudy = s.clouds.share(&s.frame)
	}
	dt := t.at.Sub(env.World.Now()).Seconds()
	half := float64(s.n) * s.gsd / 2
	entities, states := env.World.Entities(), env.World.States()
	box := (half*1.5 + 500) / 111e3
	for i := range states {
		q := &states[i]
		if math.Abs(q.Lat-lat) > box || math.Abs(q.Lon-lon) > 1.6*box {
			continue
		}
		a := actor{Entity: &entities[i], State: q.After(dt)}
		a.e, a.n = s.local(a.Lon, a.Lat)
		a.above, a.speed = max(0, a.Alt-st.Alt), a.Speed()
		if a.above < 12 { // on the ground, or on its wheels
			a.above = 0
		}
		if a.above > 1500 {
			continue // too far out of focus and out of place to draw
		}
		s.things = append(s.things, a)
	}
	return s
}

func (s *scene) toGround(px, py float64) (lon, lat float64) { return s.lonlat(s.ground(px, py)) }

func (s *scene) describe(h feed.Header, t *task) feed.Image {
	im := feed.Image{Header: h, Kind: s.kind, Task: t.wire.ID, Target: PlaceName(s.site), Width: s.n, Height: s.n, Corners: s.corners(s.shift),
		GSD: s.gsd, Resolution: s.sat.Resolution, Platform: feed.Platform{Pos: s.look.pos, Vel: s.look.vel},
		OffNadir: round(s.look.offNadir, 3), Grazing: round(s.look.elevation/geo.Deg, 3), LookBearing: round(math.Mod(s.look.bearing/geo.Deg+360, 360), 3),
		SunElevation: round(s.sunEl/geo.Deg, 3), SunAzimuth: round(s.sunAz/geo.Deg, 3), Cloud: round(s.cloudy, 3), Bits: 11, GeoSigma: s.sat.GeoSigma}
	if s.kind == sar {
		im.Bits, im.Cloud, im.Polarization, im.Frequency = 16, 0, "HH", sarFrequency
	}
	return im
}

func round(v float64, digits int) float64 {
	k := math.Pow(10, float64(digits))
	return math.Round(v*k) / k
}

// lean is how far, in local metres, the image of something at height h lies
// from the place below it: away from a camera, towards a radar.
func (s *scene) lean(h float64) (e, n float64) {
	sn, cs := math.Sincos(s.look.bearing)
	k := -h / math.Tan(s.look.elevation)
	if s.kind == sar {
		k = h * math.Tan(s.look.elevation)
	}
	return k * sn, k * cs
}

// file draws the image and packs it.
func (s *scene) file(im feed.Image) ([]byte, error) {
	desc, err := json.Marshal(im)
	if err != nil {
		return nil, err
	}
	var pix []uint16
	if s.kind == sar {
		pix = s.drawSAR()
	} else {
		pix = s.drawOptical()
	}
	return geotiff.Encode(&geotiff.Image{Width: s.n, Height: s.n, Pix: pix, Bits: im.Bits, Affine: s.affine(s.shift), Description: desc})
}

// middle is the height, above what it stands on, of what looks like the middle
// of an entity from above.
func (a *actor) middle() float64 {
	switch a.Class.ID {
	case "container_ship", "bulk_carrier", "tanker", "ferry":
		return a.Height * 0.4
	case "airliner", "widebody", "business_jet", "turboprop", "transport", "seaplane", "fighter":
		return a.Length * 0.12
	}
	return a.Height * 0.4
}

// objects lists what is really in the image, for the classifier.
func (s *scene) objects() (objects, clutter []hifi.Object) {
	l := newLayout(s.site, &s.frame)
	size := float64(s.n)
	place := func(o *hifi.Object, e, n, h float64) bool {
		le, ln := s.lean(h)
		o.X, o.Y = s.pixel(e+le, n+ln)
		o.Lon, o.Lat = s.lonlat(e, n)
		m := o.Length / 2 / s.gsd
		if o.X < -m || o.Y < -m || o.X > size+m || o.Y > size+m {
			return false
		}
		// The share within the image, along the longer side.
		sn, cs := math.Sincos(o.Heading * geo.Deg)
		in := 0
		const steps = 11
		for i := range steps {
			d := (float64(i)/(steps-1) - 0.5) * o.Length
			x, y := s.pixel(e+le+d*sn, n+ln+d*cs)
			if x >= 0 && y >= 0 && x < size && y < size {
				in++
			}
		}
		o.Visible = float64(in) / steps
		return true
	}
	for i := range s.things {
		a := &s.things[i]
		o := hifi.Object{Entity: a.ID, Class: a.Class.ID, Heading: a.Heading / geo.Deg, Length: a.Length, Width: a.Width, Moving: a.speed, Alt: a.Alt}
		e, n := a.e, a.n
		if s.kind == sar {
			de, dn := s.displaced(a)
			e, n = e+de, n+dn
		}
		if !place(&o, e, n, a.above+a.middle()) {
			continue
		}
		o.Lon, o.Lat = a.Lon, a.Lat
		s.judge(&o, a, l)
		objects = append(objects, o)
	}
	for _, t := range l.things {
		o := hifi.Object{Class: t.kind, Heading: t.heading / geo.Deg, Length: t.length, Width: t.width, Alt: s.site.Alt}
		if t.length > 120 || !place(&o, t.e, t.n, t.h/2) {
			continue
		}
		s.judge(&o, nil, l)
		clutter = append(clutter, o)
	}
	return objects, clutter
}

// judge says how much of an object can be seen and how well it stands out.
func (s *scene) judge(o *hifi.Object, a *actor, l *layout) {
	e, n := s.local(o.Lon, o.Lat)
	if s.kind == sar {
		s.judgeSAR(o, a, l, e, n)
		return
	}
	under, shade := s.clouds.at(e, n)
	o.Visible *= 1 - float64(under)
	light := math.Sin(s.sunEl)*(1-float64(shade)) + skylight
	top := 1.0
	if a != nil {
		top = a.middle()
	}
	if l.blocked(e, n, top, s.sunAz, s.sunEl) {
		light = skylight
		o.Visible *= 0.7
	}
	if a == nil || a.above == 0 {
		if l.blocked(e, n, top, s.look.bearing, s.look.elevation) {
			o.Visible *= 0.3
		}
	}
	// Its brightness against the ground: the mean of a few colours, for the
	// true one is mixed; and against the noise and unrest of the ground.
	diff := 0.18
	if a != nil {
		b := newBody(0, 0, 0, 0, target)
		drawEntity(b, a.Entity, a.speed)
		sum := 0.0
		for i := range b.parts {
			sum += math.Abs(float64(b.parts[i].alb) - 0.2)
		}
		diff = 0.05 + sum/float64(len(b.parts))
	}
	unrest := 0.012 + 0.02*light
	o.Contrast = diff * light / unrest
}

// blocked tells whether something tall stands in the line from a place at
// height top towards a direction.
func (l *layout) blocked(e, n, top, bearing, elevation float64) bool {
	if l.tall == nil {
		for i := range l.parts {
			if p := &l.parts[i]; p.top() > 2 && p.mat != tree {
				l.tall = append(l.tall, outlineOf(&world.Shape{Poly: p.poly, Height: p.top()}))
			}
		}
	}
	sn, cs := math.Sincos(bearing)
	t := math.Tan(elevation)
	for _, p := range l.tall {
		// How far from the place it is still tall enough.
		far := (p.Height - top) / t
		if far <= 2 || p.lo[0] > e+far || p.hi[0] < e-far || p.lo[1] > n+far || p.hi[1] < n-far {
			continue
		}
		for d := 2.0; d < far; d += 4 {
			if p.holds(e+d*sn, n+d*cs) {
				return true
			}
		}
	}
	return false
}

func (s *scene) rand(use uint64) *rand.Rand { return rand.New(rand.NewPCG(s.seed, use)) }
