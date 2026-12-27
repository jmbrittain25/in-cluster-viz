package world

import (
	"math"
	"math/rand/v2"
	"time"
)

// Weather is a sum of slow waves for the wind and of drifting smooth noise for
// the cloud. All of it is a function of place and time alone, so any sensor can
// ask for any moment in any order.
type weather struct {
	start time.Time
	perm  [512]uint8
	waves [6]struct{ kx, ky, om, ph, amp float64 } // of the pressure field, in hPa
}

func newWeather(seed uint64, start time.Time) *weather {
	r := rand.New(rand.NewPCG(seed, 0x77656174686572))
	w := &weather{start: start}
	for i, v := range r.Perm(256) {
		w.perm[i], w.perm[i+256] = uint8(v), uint8(v)
	}
	// Lows and ridges 900 to 2200 km apart that travel east at 6 to 12 m/s, as
	// winter depressions do over the eastern Mediterranean.
	for i := range w.waves {
		l := 900 + 1300*r.Float64() // km
		a := (r.Float64() - 0.5) * 1.9
		k := 2 * math.Pi / l
		x := &w.waves[i]
		x.kx, x.ky = k*math.Cos(a), k*math.Sin(a)
		x.om = k * (6 + 6*r.Float64()) * 3.6 // per hour
		x.ph, x.amp = r.Float64()*2*math.Pi, l/1500*2.6
	}
	return w
}

func (w *weather) lattice(x, y, z int) float64 {
	h := w.perm[int(w.perm[int(w.perm[x&255])+y&255])+z&255]
	return float64(h)/127.5 - 1
}

// noise is smooth value noise in three dimensions, about -1 to 1.
func (w *weather) noise(x, y, z float64) float64 {
	fx, fy, fz := math.Floor(x), math.Floor(y), math.Floor(z)
	i, j, k := int(fx), int(fy), int(fz)
	x, y, z = x-fx, y-fy, z-fz
	s := func(t float64) float64 { return t * t * (3 - 2*t) }
	u, v, t := s(x), s(y), s(z)
	mix := func(a, b, f float64) float64 { return a + (b-a)*f }
	plane := func(k int) float64 {
		return mix(mix(w.lattice(i, j, k), w.lattice(i+1, j, k), u), mix(w.lattice(i, j+1, k), w.lattice(i+1, j+1, k), u), v)
	}
	return mix(plane(k), plane(k+1), t)
}

// Wind at 10 m from the slope of the pressure field (geostrophic, slowed and
// turned by friction), with gusts of some 60 km size. Cloud follows lows.
func (w *weather) at(lon, lat float64, now time.Time, water bool) Weather {
	h := now.Sub(w.start).Hours()
	x, y := (lon-29.5)*91, (lat-35.5)*111.1 // km
	var p, px, py float64
	for i := range w.waves {
		v := &w.waves[i]
		s, c := math.Sincos(v.kx*x + v.ky*y - v.om*h + v.ph)
		p += v.amp * s
		px += v.amp * v.kx * c // hPa/km
		py += v.amp * v.ky * c
	}
	// Geostrophic wind: 1/(rho f) times the gradient; 1 hPa/km is 0.1 Pa/m.
	f := 2 * 7.292e-5 * math.Sin(lat*math.Pi/180)
	g := 0.1 / (1.25 * f)
	ug, vg := -py*g, px*g
	// Friction: over the sea about 0.75 of it, turned 15 degrees to low pressure.
	k := 0.45
	if water {
		k = 0.75
	}
	const s15, c15 = 0.2588, 0.9659
	e, n := k*(ug*c15-vg*s15), k*(ug*s15+vg*c15)
	gx, gy := (x-28*h)/60, (y-6*h)/60
	e += 1.8 * w.noise(gx, gy, h/2)
	n += 1.8 * w.noise(gx+91, gy+17, h/2)
	speed := math.Hypot(e, n)
	if speed > 19 { // a severe gale is rare here
		e, n = e*19/speed, n*19/speed
		speed = 19
	}

	// Cloud drifts with the systems. Large shapes from the pressure, then cells.
	cx, cy := x-26*h, y-7*h
	a := 0.55*w.noise(cx/310, cy/210, h/14) + 0.28*w.noise(cx/95+40, cy/70, h/6) + 0.17*w.noise(cx/28, cy/24+9, h/2.5)
	d := 1.9*a - 0.055*p + 0.02
	cloud := 1 / (1 + math.Exp(-5.2*d))
	o := Weather{Cloud: cloud, WindE: e, WindN: n}
	if cloud < 0.03 {
		o.Cloud = 0
	}
	// Rain falls from the thickest parts, in cells.
	if r := d - 0.62 + 0.45*w.noise(cx/20+7, cy/18, h*1.2); r > 0 && cloud > 0.8 {
		o.Rain = min(25, 9*r+22*r*r)
	}
	if water {
		o.SeaState = seaState(speed)
	}
	return o
}

// seaState is the Douglas degree for a wind that has blown for some hours over
// some 200 km: the wave height is about 0.017 U^2 up to 12 m/s (between fetch-
// limited JONSWAP and the fully grown 0.0246 U^2 of Pierson and Moskowitz).
func seaState(wind float64) float64 {
	hs := 0.017 * wind * wind
	// Upper limits of the degrees in metres.
	lim := [...]float64{0, 0.1, 0.5, 1.25, 2.5, 4, 6, 9, 14}
	for i := 1; i < len(lim); i++ {
		if hs < lim[i] {
			return float64(i) - 1 + (hs-lim[i-1])/(lim[i]-lim[i-1]) + min(1, hs/0.1)
		}
	}
	return 9
}

// waveHeight turns the degree back into metres of significant wave height.
func waveHeight(state float64) float64 {
	lim := [...]float64{0, 0, 0.1, 0.5, 1.25, 2.5, 4, 6, 9, 14}
	i := min(8, int(state))
	return lim[i] + (lim[i+1]-lim[i])*(state-float64(i))
}
