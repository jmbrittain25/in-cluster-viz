package render

import (
	"image"
	"math"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// Marks of the feeds. What knows its domain wears the domain's colour and tells
// its feed by shape: a dot for radar, a hollow arrowhead for a self report, a
// hollow box for a classified object. Signals and images know no domain and have
// a colour of their own, and a shape as well.
var (
	Signal  = raster.Hex(0xa9e86a) // a star with four points
	Imagery = raster.Hex(0xe8e2d0) // a footprint with marked corners
)

// Picture is a raw image, or a part of it, to lay on the map.
type Picture struct {
	Gray       *image.Gray
	UL, UR, LL [2]float64 // lon, lat of its corners
}

// Site is a place that entities visit, from the truth.
type Site struct {
	ID, Name, Kind string
	Lon, Lat       float64
	Radius         float64
}

// ClassTitle puts a class ID in words.
func ClassTitle(id string) string {
	if c := class.Get(id); c != nil {
		return c.Title
	}
	return id
}

// band is how old an item is, in quarters of the look-back.
func (s *Scene) band(m *store.Item) int {
	if s.Bright {
		if m.Collected.After(s.At) {
			return 3
		}
		return 0
	}
	t := m.Collected
	if s.ByArrival {
		t = m.Available
	}
	return int(max(0, min(3, s.At.Sub(t)*4/max(s.Back, time.Second))))
}

func (f *frame) pictures(s *Scene) {
	for _, p := range s.Pictures {
		at := func(c [2]float64) raster.Point { x, y := f.xy(c[0], c[1]); return raster.Point{X: x, Y: y} }
		f.c.Drape(p.Gray, at(p.UL), at(p.UR), at(p.LL), 0.95)
	}
}

func (f *frame) sites(s *Scene) {
	for _, p := range s.Sites {
		r := p.Radius * f.metres(p.Lat)
		f.at(p.Lon, p.Lat, r+40, func(x, y float64) {
			st := raster.Stroke{Width: 1, Color: Truth, Alpha: 0.75, Dash: []float64{2, 3}}
			f.c.Line(raster.EllipsePoints(x, y, max(r, 5), max(r, 5), 0, 48), st)
			if s.Labels && f.zoom >= 8 {
				f.label(label{text: p.Name, x: x, y: y - max(r, 5) - 5, size: 11, col: Ink, centre: true, rank: byItem})
			}
		})
	}
}

// items draws what the feeds of a run measured: areas and lines first, then the
// marks from old to new.
func (f *frame) items(s *Scene) {
	n := map[string]int{} // in view, by feed and level
	for i := range s.Items {
		n[s.Items[i].Feed]++
		if s.Items[i].Feed == feed.Signals {
			n[s.Items[i].Level]++
		}
	}
	sel := func(m *store.Item) bool { return s.SelKind == "item" && s.SelID == m.ID }
	for i := len(s.Items) - 1; i >= 0; i-- { // newest last
		m := &s.Items[i]
		fade := Fade[s.band(m)]
		switch m.Feed {
		case feed.Imagery:
			f.footprint(m, s, fade, sel(m))
		case feed.Signals:
			f.signalArea(m, fade, sel(m), n)
		}
		if m.Located && (s.TrackEllipses || sel(m) || m.Level == "geolocation" && n[m.Level] <= 150) {
			st := raster.Stroke{Width: 1, Color: KindColor[m.Kind], Alpha: 0.55 * fade}
			if m.Feed == feed.Signals {
				st.Color, st.Alpha = Signal, 0.8*fade
			}
			if sel(m) {
				st.Color, st.Alpha, st.Width = Selected, 1, 1.5
			}
			f.ellipse(m.Lon, m.Lat, float64(m.EE), float64(m.EN), float64(m.NN), s.Scale, st, 3)
		}
	}
	size := 1.25
	switch {
	case f.zoom >= 11:
		size = 3
	case f.zoom >= 8:
		size = 2.3
	case f.zoom >= 6:
		size = 1.7
	}
	named := map[string]*store.Item{} // the newest self report of each name has it written beside it
	for i := range s.Items {
		if m := &s.Items[i]; m.Feed == feed.SelfReports && named[m.Name] == nil {
			named[m.Name] = m
		}
	}
	ticks := f.zoom >= 9 && n[feed.MTI] <= 1500
	for i := len(s.Items) - 1; i >= 0; i-- {
		m := &s.Items[i]
		fade := Fade[s.band(m)]
		col := KindColor[m.Kind]
		if m.Feed == feed.Imagery {
			continue
		}
		if len(m.Shape.Line) > 1 && !m.Located {
			continue // the line says it all: a star would look like an emitter
		}
		f.at(m.Lon, m.Lat, 60, func(x, y float64) {
			if sel(m) {
				f.c.Line(raster.EllipsePoints(x, y, 13, 13, 0, 36), raster.Stroke{Width: 1.8, Color: Selected, Alpha: 1})
				fade = 1
			}
			text := ""
			switch m.Feed {
			case feed.MTI:
				if ticks {
					f.rangeRate(x, y, m, col, fade)
				}
				if fade == 1 && size > 2 {
					f.c.Disc(x, y, size+1, Halo, 0.7)
				}
				f.c.Disc(x, y, size, col, fade)
			case feed.SelfReports:
				f.arrowhead(x, y, m, col, fade)
				if n[m.Feed] <= 400 && f.zoom >= 8 && named[m.Name] == m {
					text = m.Name
				}
			case feed.Classification:
				f.found(x, y, m, col, fade)
				if n[m.Feed] <= 120 && f.zoom >= 13 {
					text = ClassTitle(m.Class)
				}
			case feed.Signals:
				f.star(x, y, m.Level == "geolocation", fade)
			}
			if text != "" && s.Labels || sel(m) && text != "" {
				f.label(label{text: text, x: x + 11, y: y + 4, size: 11, col: Ink, rank: first(sel(m), byItem)})
			}
		})
	}
}

// rangeRate draws which way along the line of sight a detection moves, longer
// for more speed. It says nothing about motion across that line.
func (f *frame) rangeRate(x, y float64, m *store.Item, col raster.RGB, fade float64) {
	v := math.Abs(float64(m.Speed))
	if v < 0.5 {
		return
	}
	to := float64(m.Dir) * geo.Deg // the radar
	if m.Speed > 0 {
		to += math.Pi
	}
	l := 5 + 4*math.Log2(1+v/4)
	s, c := math.Sincos(to)
	f.c.Line([]raster.Point{{X: x, Y: y}, {X: x + s*l, Y: y - c*l}}, raster.Stroke{Width: 1.2, Color: col, Alpha: 0.9 * fade})
}

func turned(x, y, heading float64, pts ...[2]float64) []raster.Point { // right and ahead
	s, c := math.Sincos(heading * geo.Deg)
	out := make([]raster.Point, len(pts)+1)
	for i, p := range pts {
		out[i] = raster.Point{X: x + p[0]*c + p[1]*s, Y: y + p[0]*s - p[1]*c}
	}
	out[len(pts)] = out[0]
	return out
}

// arrowhead marks a self report: a slim hollow triangle to where it is headed.
func (f *frame) arrowhead(x, y float64, m *store.Item, col raster.RGB, fade float64) {
	z := 3.4
	if f.zoom >= 8 {
		z = 6
	} else if f.zoom >= 6 {
		z = 4.4
	}
	p := turned(x, y, float64(m.Dir), [2]float64{0, z * 1.4}, [2]float64{z * 0.75, -z}, [2]float64{-z * 0.75, -z})
	f.c.Polygon([][]raster.Point{p[:3]}, Halo, 0.75*fade)
	f.c.Line(p, raster.Stroke{Width: 1.3, Color: col, Alpha: fade})
}

// found marks an object that the classifier saw: a box along its long axis, at
// its true size once that is large enough.
func (f *frame) found(x, y float64, m *store.Item, col raster.RGB, fade float64) {
	px := f.metres(m.Lat)
	l, w := max(5, float64(m.Length)*px/2), max(2.8, float64(m.Width)*px/2)
	p := turned(x, y, float64(m.Dir), [2]float64{-w, l}, [2]float64{w, l}, [2]float64{w, -l}, [2]float64{-w, -l})
	f.c.Line(p, raster.Stroke{Width: 3.2, Color: Halo, Alpha: 0.6 * fade})
	f.c.Line(p, raster.Stroke{Width: 1.4, Color: col, Alpha: fade})
}

// star marks an emitter: filled where it was located, and hollow where the mark
// only says that something was heard.
func (f *frame) star(x, y float64, located bool, fade float64) {
	r := 5.5
	if f.zoom >= 7 {
		r = 8
	}
	if !located {
		r *= 0.8
	}
	pts := make([]raster.Point, 9)
	for i := range pts {
		d := r
		if i%2 == 1 {
			d = r * 0.33
		}
		s, c := math.Sincos(float64(i) * math.Pi / 4)
		pts[i] = raster.Point{X: x + d*s, Y: y - d*c}
	}
	f.c.Line(pts, raster.Stroke{Width: 3, Color: Halo, Alpha: 0.7 * fade})
	if located {
		f.c.Polygon([][]raster.Point{pts[:8]}, Signal, fade)
		return
	}
	f.c.Line(pts, raster.Stroke{Width: 1.1, Color: Signal, Alpha: fade})
}

// fewLines is how many bearings show at full strength.
const fewLines = 24

// signalArea draws the region in which something was heard, or the line on which
// it lies with a fan of one sigma to both sides. When many would cover the map,
// only lines are left.
func (f *frame) signalArea(m *store.Item, fade float64, sel bool, n map[string]int) {
	st := raster.Stroke{Width: 1.1, Color: Signal, Alpha: 0.75 * fade}
	if sel {
		st.Width, st.Alpha = 1.8, 1
	}
	if (sel || m.Level == "detection" && n[m.Level] <= 3) && len(m.Shape.Ring) > 2 {
		r := st
		r.Dash = []float64{6, 4}
		shade := 0.0
		if sel {
			shade = 0.5
		}
		f.area(m.Shape.Ring, shade, r)
		f.c.Tint(Signal, 0.12)
	}
	l := m.Shape.Line
	if len(l) < 2 || m.Located && !sel {
		return
	}
	if (sel || n[m.Level] <= 25) && m.Shape.Sigma > 0 {
		// The fan opens from below the satellite. Four steps of it, each fainter.
		o := l[0]
		side := func(sign float64, part float64) [2]float64 {
			i := min(len(l)-1, int(part*float64(len(l)-1)+0.5))
			lo, la, _ := geo.GreatCircle(o[0], o[1], geo.Bearing(o[0], o[1], l[i][0], l[i][1])+sign*m.Shape.Sigma*geo.Deg, geo.Distance(o[0], o[1], l[i][0], l[i][1]))
			return [2]float64{lo, la}
		}
		for i := range 4 {
			a, b := float64(i)/4, float64(i+1)/4
			f.area([][2]float64{side(-1, a), side(-1, b), side(1, b), side(1, a)}, 0.75-0.18*float64(i), raster.Stroke{})
		}
		f.c.Tint(Signal, 0.3*fade)
	}
	// Lines of bearings are long, across all that a satellite sees: the more
	// there are, the fainter each is, so that together they do not hide the rest.
	if many := n[m.Level]; !sel && many > fewLines {
		st.Alpha *= math.Max(0.1, fewLines/float64(many))
		if many > 6*fewLines {
			st.Width = 0.8
		}
	}
	f.line(f.path(len(l), func(i int) (float64, float64) { return l[i][0], l[i][1] }), st)
}

// footprint outlines an image that was taken: thin sides with strong corners,
// unlike the filled and dashed areas of tasks. One too small to see is a mark.
func (f *frame) footprint(m *store.Item, s *Scene, fade float64, sel bool) {
	ring := m.Shape.Ring
	if len(ring) != 4 {
		return
	}
	pts := f.path(5, func(i int) (float64, float64) { return ring[i%4][0], ring[i%4][1] })
	wide := max(math.Hypot(pts[1].X-pts[0].X, pts[1].Y-pts[0].Y), math.Hypot(pts[2].X-pts[1].X, pts[2].Y-pts[1].Y))
	col, w := Imagery, 1.0
	if sel {
		col, w, fade = Selected, 1.6, 1
	}
	if wide < 12 {
		f.at(m.Lon, m.Lat, 10, func(x, y float64) {
			f.c.Polygon(box(x-6, y-5, x+6, y+5), Halo, 0.7*fade)
			b := box(x-5, y-4, x+5, y+4)[0]
			f.c.Line(append(b, b[0]), raster.Stroke{Width: 1.3 * w, Color: col, Alpha: fade})
			f.c.Disc(x, y, 1.6, col, fade)
		})
		return
	}
	f.copies(pts, func(p []raster.Point) {
		f.c.Line(p, raster.Stroke{Width: w, Color: col, Alpha: 0.6 * fade})
		for i := range 4 {
			a, b, c := p[(i+3)%4], p[i], p[i+1]
			leg := func(to raster.Point) raster.Point {
				d := math.Hypot(to.X-b.X, to.Y-b.Y)
				k := min(0.25, 14/max(d, 1))
				return raster.Point{X: b.X + (to.X-b.X)*k, Y: b.Y + (to.Y-b.Y)*k}
			}
			f.c.Line([]raster.Point{leg(a), b, leg(c)}, raster.Stroke{Width: w + 1.6, Color: col, Alpha: fade})
		}
		if s.Labels && wide > 90 || sel {
			top := p[0]
			for _, q := range p {
				if q.Y < top.Y {
					top = q
				}
			}
			f.label(label{text: m.Name + ", " + m.Collected.Format("2 Jan 15:04"), x: (p[0].X + p[2].X) / 2, y: top.Y - 6, size: 11, col: col, centre: true, rank: first(sel, byItem)})
		}
	})
}
