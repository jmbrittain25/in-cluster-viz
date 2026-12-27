package sigint

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

// Station is a place that receives what satellites have stored.
type Station struct {
	Name string  `yaml:"name"`
	Lon  float64 `yaml:"lon"`
	Lat  float64 `yaml:"lat"`
}

type contact struct{ from, to time.Time }

// downlink says when a satellite can next send what it has stored. It follows
// the orbit ahead of time to find when the satellite passes a station.
type downlink struct {
	sat      *space.Satellite
	stations []geo.Vec3
	minEl    float64 // sine
	chance   float64 // that a pass is given to this satellite
	rng      *rand.Rand
	ahead    time.Time // looked this far
	next     []contact
}

const (
	lookStep   = 30 * time.Second
	minContact = 2 * time.Minute
	lookAhead  = 48 * time.Hour
)

func (d *downlink) sees(t time.Time) bool {
	p, _ := d.sat.At(t)
	for _, s := range d.stations {
		v := p.Sub(s)
		if v.Dot(s) > d.minEl*v.Norm()*s.Norm() {
			return true
		}
	}
	return false
}

// after gives the first contact with at least a minute left at t. Calls must not
// go back in time.
func (d *downlink) after(t time.Time) contact {
	for len(d.next) > 0 && d.next[0].to.Before(t.Add(time.Minute)) {
		d.next = d.next[1:]
	}
	if d.ahead.Before(t) {
		d.ahead = t
	}
	for limit := t.Add(lookAhead); len(d.next) == 0; {
		for !d.sees(d.ahead) {
			d.ahead = d.ahead.Add(lookStep)
			if d.ahead.After(limit) { // no station in reach: as if taken off by hand
				return contact{limit, limit.Add(minContact)}
			}
		}
		c := contact{from: d.ahead}
		for d.sees(d.ahead) {
			d.ahead = d.ahead.Add(lookStep)
		}
		c.to = d.ahead
		if c.to.Sub(c.from) >= minContact && d.rng.Float64() < d.chance {
			d.next = append(d.next, c)
		}
	}
	return d.next[0]
}

// deliver draws when a file recorded until end reaches the users: at the next
// contact, in its turn, and after processing. The time that takes is lognormal
// around a median, and now and then a file waits in line.
func (d *downlink) deliver(end time.Time, median time.Duration, rng *rand.Rand) time.Time {
	c := d.after(end)
	from := c.from
	if from.Before(end) {
		from = end
	}
	turn := rng.Float64() * min(c.to.Sub(from).Seconds(), 300)
	work := median.Seconds() * math.Exp(0.6*rng.NormFloat64())
	if rng.Float64() < 0.06 {
		work += rng.ExpFloat64() * 3600
	}
	return from.Add(time.Duration((turn + work) * 1e9)).Truncate(time.Millisecond)
}
