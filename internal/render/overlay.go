package render

import (
	"cmp"
	"math"
	"slices"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Task is one task as it was planned at the selected time.
type Task struct {
	wire.Task
	Phase Phase
}

type Phase int

const (
	Past Phase = iota
	Active
	Upcoming
)

// Object is a true object at the selected time.
type Object struct {
	ID       string
	Kind     wire.Kind
	Lon, Lat float64
	Alt      float32
	VE, VN   float32
	Name     string // if it has one
}

// Scene is everything one overlay shows. Nil parts are not drawn.
type Scene struct {
	At          time.Time
	Back, Ahead time.Duration
	Scale       float64 // sigmas of the chosen confidence level

	Tasks      []Task
	Satellites []*orbit.History
	Footprints bool
	Paths      bool

	Tracks        []store.Track
	TrackEllipses bool
	Projections   bool
	Trails        []store.Trail
	Actual        []store.Trail // what really came after the selected time

	Truth       []Object
	TruthTrails []store.Trail

	Ellipses []store.Measurement

	Icons  bool // draw track and satellite icons
	Labels bool

	// For runs of the simulator.
	Items     []store.Item
	ByArrival bool // items fade with the time since they arrived
	Pictures  []Picture
	Sites     []Site // from the truth

	SelKind, SelID string
	Link           *Link // selected track to its true object

	// The fusion's own tracks, beside the tracker's, and their past.
	Fused       []store.Track
	FusedTrails []store.Trail
	// Focus, if set, is the entity of the fusion that the map is about.
	Focus *Focus
	// Bright draws items at full strength up to the selected time, and faint after.
	Bright bool

	Warnings []Warning // what a consistency check doubts
}

type Link struct{ Lon1, Lat1, Lon2, Lat2 float64 }

// Warning marks a thing that a consistency check doubts, beside its symbol, or
// the place of a finding that no symbol carries.
type Warning struct {
	Lon, Lat float64
	On       Mark
	Selected bool // the finding that is selected, marked with a ring
}

// Mark is what a warning is beside.
type Mark int

const (
	OnPlace Mark = iota
	OnTrack
	OnItem
)

// frame maps longitude and latitude to canvas pixels, repeating the world if
// the view is wider than it.
type frame struct {
	c     *raster.Canvas
	v     store.View
	world float64
	zoom  float64
	near  geo.Box // the view and a little around it

	labels []label                // to write at the end
	taken  []rect                 // where marks stand that labels should keep clear of
	marked map[string][]time.Time // when each track's projected states are marked
}

// around is the view with room for the width of a line or a small mark.
func around(v store.View) geo.Box {
	const pad = 16
	return store.View{Level: v.Level, X0: v.X0 - pad, Y0: v.Y0 - pad, W: v.W + 2*pad, H: v.H + 2*pad}.Box()
}

func (f *frame) xy(lon, lat float64) (x, y float64) {
	return geo.MercX(lon)*f.world - float64(f.v.X0), geo.MercY(lat)*f.world - float64(f.v.Y0)
}

// at calls fn for every place on the canvas where a point shows.
func (f *frame) at(lon, lat, pad float64, fn func(x, y float64)) {
	x, y := f.xy(lon, lat)
	if y < -pad || y > float64(f.c.H)+pad {
		return
	}
	x = math.Mod(x+pad, f.world)
	if x < 0 {
		x += f.world
	}
	for x -= pad; x < float64(f.c.W)+pad; x += f.world {
		fn(x, y)
	}
}

// path converts points to pixels without jumping at the date line.
func (f *frame) path(n int, at func(i int) (lon, lat float64)) []raster.Point {
	out := make([]raster.Point, n)
	for i := range out {
		lon, lat := at(i)
		x, y := f.xy(lon, lat)
		if i > 0 {
			x += math.Round((out[i-1].X-x)/f.world) * f.world
		}
		out[i] = raster.Point{X: x, Y: y}
	}
	return out
}

// copies draws a shape once for each repeat of the world it shows in.
func (f *frame) copies(pts []raster.Point, fn func([]raster.Point)) {
	if len(pts) == 0 {
		return
	}
	x0, x1, y0, y1 := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	for _, p := range pts {
		x0, x1 = math.Min(x0, p.X), math.Max(x1, p.X)
		y0, y1 = math.Min(y0, p.Y), math.Max(y1, p.Y)
	}
	const pad = 4
	if y1 < -pad || y0 > float64(f.c.H)+pad {
		return
	}
	for k := math.Ceil((-pad - x1) / f.world); x0+k*f.world < float64(f.c.W)+pad; k++ {
		s := make([]raster.Point, len(pts))
		for i, p := range pts {
			s[i] = raster.Point{X: p.X + k*f.world, Y: p.Y}
		}
		fn(s)
	}
}

func (f *frame) line(pts []raster.Point, s raster.Stroke) {
	f.copies(pts, func(p []raster.Point) { f.c.Line(p, s) })
}

// metres returns pixels per metre at a latitude.
func (f *frame) metres(lat float64) float64 {
	return f.world / (2 * math.Pi * geo.A * math.Max(0.05, math.Cos(lat*geo.Deg)))
}

// ellipse traces a confidence ellipse. Large ones follow the Earth's surface.
func (f *frame) ellipse(lon, lat float64, ee, en, nn, scale float64, s raster.Stroke, minPx float64) {
	a, b, ang := geo.Ellipse(ee, en, nn)
	a, b = a*scale, b*scale
	px := f.metres(lat)
	if a*px < minPx || a == 0 {
		return
	}
	n := max(12, min(90, int(math.Sqrt(a*px)*5)))
	if a < 50e3 {
		f.at(lon, lat, a*px+2, func(x, y float64) {
			f.c.Line(raster.EllipsePoints(x, y, a*px, math.Max(b*px, 0.3), ang, n), s)
		})
		return
	}
	n = max(n, 48)
	k, c := math.Sincos(ang)
	pts := f.path(n+1, func(i int) (float64, float64) {
		st, ct := math.Sincos(2 * math.Pi * float64(i) / float64(n))
		e, v := a*ct*c-b*st*k, a*ct*k+b*st*c
		lo, la, _ := geo.GreatCircle(lon, lat, math.Atan2(e, v), math.Hypot(e, v))
		return lo, la
	})
	f.line(pts, s)
}

// area shades and outlines a ground polygon, each unless its strength is zero.
// A ring that winds round a pole is closed along the edge of the map.
func (f *frame) area(ring [][2]float64, shade float64, s raster.Stroke) (centre raster.Point, w float64) {
	n := len(ring)
	pts := f.path(n+1, func(i int) (float64, float64) { return ring[i%n][0], ring[i%n][1] })
	poly := pts
	if d := pts[n].X - pts[0].X; math.Abs(d) > f.world/2 {
		edge := -float64(f.v.Y0)
		mean := 0.0
		for _, p := range ring {
			mean += p[1]
		}
		if mean < 0 {
			edge += f.world
		}
		// Three turns side by side cover any view.
		var row []raster.Point
		for k := -1.0; k <= 1; k++ {
			for _, p := range pts {
				row = append(row, raster.Point{X: p.X + k*d, Y: p.Y})
			}
		}
		poly = append(row, raster.Point{X: row[len(row)-1].X, Y: edge}, raster.Point{X: row[0].X, Y: edge})
		if shade > 0 {
			f.c.Shade([][]raster.Point{poly}, shade)
		}
		if s.Alpha > 0 {
			f.line(pts, s)
		}
		return raster.Point{}, 0
	}
	x0, x1, y0, y1 := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	for _, p := range pts {
		x0, x1 = math.Min(x0, p.X), math.Max(x1, p.X)
		y0, y1 = math.Min(y0, p.Y), math.Max(y1, p.Y)
	}
	f.copies(poly, func(p []raster.Point) {
		if shade > 0 {
			f.c.Shade([][]raster.Point{p}, shade)
		}
		if s.Alpha > 0 {
			f.c.Line(p, s)
		}
	})
	return raster.Point{X: (x0 + x1) / 2, Y: (y0 + y1) / 2}, x1 - x0
}

// Overlay draws a scene over a transparent (or already painted) canvas.
func Overlay(c *raster.Canvas, v store.View, s *Scene) {
	f := &frame{c: c, v: v, world: float64(v.World()), zoom: float64(v.Level) - 8, near: around(v)}
	f.pictures(s)
	f.tasks(s)
	f.satellites(s)
	f.sites(s)
	if s.Focus != nil {
		f.items(s.without(s.Focus.Tied))
	} else {
		f.items(s)
	}
	f.fusedTrails(s)
	for _, t := range s.TruthTrails {
		sel := s.SelKind == "truth" && s.SelID == t.ID
		f.trail(&t, s, Truth, 1, sel)
	}
	for i := range s.Trails {
		t := &s.Trails[i]
		f.trail(t, s, KindColor[t.Kind], 1.2, s.SelKind == "track" && s.SelID == t.ID)
	}
	for i := range s.Ellipses {
		m := &s.Ellipses[i]
		f.ellipse(float64(m.Lon), float64(m.Lat), float64(m.EE), float64(m.EN), float64(m.NN), s.Scale,
			raster.Stroke{Width: 1, Color: KindColor[wire.ParseKind(m.Kind)], Alpha: 0.45}, 2)
	}
	f.truth(s)
	if s.Icons {
		f.fusedIcons(s)
	}
	f.tracks(s)
	if s.Icons {
		f.satelliteIcons(s)
	}
	f.warnings(s)
	if s.Focus != nil {
		f.focus(s)
	}
	f.write()
}

// without is the scene without some items.
func (s *Scene) without(ids map[string]bool) *Scene {
	o := *s
	o.Items = nil
	for _, m := range s.Items {
		if !ids[m.ID] {
			o.Items = append(o.Items, m)
		}
	}
	return &o
}

// The strongest that overlapping areas get, so that the map shows through.
const (
	taskLimit      = 0.32
	footprintLimit = 0.16
)

func (f *frame) tasks(s *Scene) {
	inView := 0
	for _, t := range s.Tasks {
		if len(t.Polygon) < 3 {
			continue
		}
		switch t.Phase {
		case Past:
			f.area(t.Polygon, 0.05/taskLimit, raster.Stroke{})
		case Active:
			f.area(t.Polygon, 0.16/taskLimit, raster.Stroke{})
		}
		box := geo.NoBox()
		for _, p := range t.Polygon {
			box.Add(p[0], p[1])
		}
		if f.near.MayShow(box) {
			inView++
		}
	}
	f.c.Tint(TaskColor, taskLimit)
	// Outlines get lighter as they get crowded: from 100 tasks to 500.
	crowd := max(0, min(1, float64(inView-100)/400))
	for _, t := range s.Tasks {
		if len(t.Polygon) < 3 {
			continue
		}
		sel := s.SelKind == "task" && s.SelID == t.ID
		st := raster.Stroke{Width: 1.3 - 0.3*crowd, Color: TaskColor, Alpha: 0.9 - 0.35*crowd}
		rank := byActive
		switch t.Phase {
		case Past:
			st.Alpha, st.Width = 0.3, 1
		case Upcoming:
			st.Alpha, st.Dash = 0.7-0.25*crowd, []float64{5, 4}
			rank = byUpcoming
		}
		if sel {
			st.Color, st.Alpha, st.Width, rank = Selected, 1, 2, bySelected
		}
		p, w := f.area(t.Polygon, 0, st)
		if (s.Labels && t.Phase != Past && w > 8*float64(len(t.Name))) || sel {
			for x := p.X - f.world; x < float64(f.c.W)+100; x += f.world {
				f.label(label{text: t.Name, x: x, y: p.Y + 4, size: 12, col: TaskColor, centre: true, rank: rank})
			}
		}
	}
}

// label is a name to write where there is room. Lower ranks go first.
type label struct {
	text   string
	x, y   float64
	size   float64
	col    raster.RGB
	centre bool
	rank   int
}

const (
	bySelected = iota
	byTrack
	bySatellite
	byActive
	byUpcoming
	byItem
)

func first(selected bool, otherwise int) int {
	if selected {
		return bySelected
	}
	return otherwise
}

func (f *frame) label(l label) {
	if l.x > -100 && l.x < float64(f.c.W)+100 && l.y > -10 && l.y < float64(f.c.H)+10 {
		f.labels = append(f.labels, l)
	}
}

type rect struct{ x0, y0, x1, y1 float64 }

// write draws the labels over everything else and leaves out those that would
// cover one already written, or a warning. It returns how many it wrote.
func (f *frame) write() int {
	slices.SortStableFunc(f.labels, func(a, b label) int { return a.rank - b.rank })
	taken, written := f.taken, 0
	for _, l := range f.labels {
		w := raster.Measure(l.text, l.size)
		r := rect{l.x - 2, l.y - l.size, l.x + w + 2, l.y + 3}
		if l.centre {
			r.x0, r.x1 = r.x0-w/2, r.x1-w/2
		}
		if l.rank != bySelected && slices.ContainsFunc(taken, func(o rect) bool {
			return r.x0 < o.x1 && o.x0 < r.x1 && r.y0 < o.y1 && o.y0 < r.y1
		}) {
			continue
		}
		taken = append(taken, r)
		written++
		f.c.Text(l.text, l.x, l.y, l.size, l.col, Halo, 0.95, l.centre)
	}
	return written
}

// WarningOffset is how many pixels left of and above a thing its warning is
// drawn, at a zoom. A click on the warning is one on the thing.
func WarningOffset(on Mark, zoom float64) float64 {
	switch on {
	case OnTrack:
		return iconSize(zoom) + 5
	case OnItem:
		return 7 // within the reach of a click
	}
	return 0
}

// warnings draws an amber triangle with an exclamation mark for each warning,
// to the upper left of what it is about.
func (f *frame) warnings(s *Scene) {
	for _, w := range s.Warnings {
		off := WarningOffset(w.On, f.zoom)
		f.at(w.Lon, w.Lat, 30, func(x, y float64) {
			if w.Selected {
				f.c.Line(raster.EllipsePoints(x, y, 14, 14, 0, 36), raster.Stroke{Width: 1.8, Color: Selected, Alpha: 1})
			}
			x, y = x-off, y-off
			tri := []raster.Point{{X: x, Y: y - 7}, {X: x + 7, Y: y + 5.5}, {X: x - 7, Y: y + 5.5}, {X: x, Y: y - 7}}
			f.c.Line(tri, raster.Stroke{Width: 3, Color: Halo, Alpha: 0.9})
			f.c.Polygon([][]raster.Point{tri[:3]}, Warn, 1)
			f.c.Line([]raster.Point{{X: x, Y: y - 2.6}, {X: x, Y: y + 1.4}}, raster.Stroke{Width: 1.7, Color: Halo, Alpha: 1})
			f.c.Disc(x, y+3.6, 1, Halo, 1)
			f.taken = append(f.taken, rect{x - 7, y - 7, x + 7, y + 6})
		})
	}
}

func (f *frame) groundTrack(e *orbit.Elements, from, to time.Time) []raster.Point {
	step := 30 * time.Second
	if f.zoom < 4 {
		step = time.Minute
	}
	type ll struct{ lon, lat float64 }
	pts := make([]ll, 0, int(to.Sub(from)/step)+2)
	for t := from; ; {
		next := step
		if lon, lat, _, err := e.Geodetic(t); err == nil {
			pts = append(pts, ll{lon, lat})
			if math.Abs(lat) > 60 { // the map stretches turns near the poles
				next = 15 * time.Second
			}
		}
		if !t.Before(to) {
			break
		}
		if t = t.Add(next); t.After(to) {
			t = to
		}
	}
	return f.path(len(pts), func(i int) (float64, float64) { return pts[i].lon, pts[i].lat })
}

func (f *frame) satellites(s *Scene) {
	defer f.c.Tint(Satellite, footprintLimit)
	for _, h := range s.Satellites {
		e := h.KnownAt(s.At)
		if e == nil {
			continue
		}
		sel := s.SelKind == "satellite" && s.SelID == h.Sat
		if !s.Footprints && !s.Paths && !sel {
			continue
		}
		lon, lat, alt, err := e.Geodetic(s.At)
		if err != nil {
			continue
		}
		if s.Paths || sel {
			// Paths stop at one orbit, or a map of them would be solid colour.
			lim := e.Period()
			w, al := 1.0, 0.5
			if sel {
				lim, w, al = 24*time.Hour, 1.6, 1
			}
			for b := 3; b >= 0; b-- {
				back := min(s.Back, lim)
				from := s.At.Add(-back * time.Duration(b+1) / 4)
				if back > 0 {
					f.line(f.groundTrack(e, from, s.At.Add(-back*time.Duration(b)/4)), raster.Stroke{Width: w, Color: Satellite, Alpha: al * Fade[b]})
				}
			}
			if ahead := min(s.Ahead, lim); ahead > 0 {
				f.line(f.groundTrack(e, s.At, s.At.Add(ahead)), raster.Stroke{Width: w, Color: Satellite, Alpha: al * 0.8, Dash: []float64{4, 5}})
			}
		}
		if h.HalfFOV > 0 && (s.Footprints || sel) {
			ring := orbit.Circle(lon, lat, geo.FootprintAngle(alt, h.HalfFOV), 72)
			st := raster.Stroke{Width: 1, Color: Satellite, Alpha: 0.32}
			fill := 0.045
			if sel {
				st.Color, st.Alpha, st.Width, fill = Selected, 0.95, 1.6, 0.12
			}
			f.area(ring[:72], fill/footprintLimit, st)
			if ahead := min(s.Ahead, e.Period()); sel && ahead > 0 {
				for i := 1; i <= 4; i++ { // where the sensor will be looking
					t := s.At.Add(ahead * time.Duration(i) / 4)
					if lo, la, al, err := e.Geodetic(t); err == nil {
						f.area(orbit.Circle(lo, la, geo.FootprintAngle(al, h.HalfFOV), 72)[:72], 0,
							raster.Stroke{Width: 1, Color: Satellite, Alpha: 0.6, Dash: []float64{4, 5}})
					}
				}
			}
		}
	}
}

func (f *frame) satelliteIcons(s *Scene) {
	for _, h := range s.Satellites {
		e := h.KnownAt(s.At)
		if e == nil {
			continue
		}
		lon, lat, _, err := e.Geodetic(s.At)
		if err != nil {
			continue
		}
		sel := s.SelKind == "satellite" && s.SelID == h.Sat
		f.at(lon, lat, 40, func(x, y float64) {
			col := Satellite
			if sel {
				col = Selected
			}
			// A body with two solar panels.
			for _, b := range [][4]float64{{-1.8, -1.8, 1.8, 1.8}, {-6.5, -1.2, -2.8, 1.2}, {2.8, -1.2, 6.5, 1.2}} {
				g := 1.0
				f.c.Polygon(box(x+b[0]-g, y+b[1]-g, x+b[2]+g, y+b[3]+g), Halo, 0.8)
			}
			for _, b := range [][4]float64{{-1.8, -1.8, 1.8, 1.8}, {-6.5, -1.2, -2.8, 1.2}, {2.8, -1.2, 6.5, 1.2}} {
				f.c.Polygon(box(x+b[0], y+b[1], x+b[2], y+b[3]), col, 1)
			}
			if (s.Labels && f.zoom >= 3.5) || sel {
				f.label(label{text: h.Sat, x: x + 9, y: y + 4, size: 11, col: col, rank: first(sel, bySatellite)})
			}
		})
	}
}

func box(x0, y0, x1, y1 float64) [][]raster.Point {
	return [][]raster.Point{{{X: x0, Y: y0}, {X: x1, Y: y0}, {X: x1, Y: y1}, {X: x0, Y: y1}}}
}

// trail draws a path that fades with age, in four steps.
func (f *frame) trail(t *store.Trail, s *Scene, col raster.RGB, width float64, sel bool) {
	if len(t.Lon) < 2 {
		return
	}
	box := geo.NoBox()
	for i := range t.Lon {
		box.Add(t.Lon[i], t.Lat[i])
	}
	if !f.near.MayShow(box) {
		return
	}
	pts := f.path(len(t.Lon), func(i int) (float64, float64) { return t.Lon[i], t.Lat[i] })
	al := 0.75
	if sel {
		width, al = width+0.8, 1
	}
	end, span := s.At.UnixMilli(), max(1, s.Back.Milliseconds())
	band := func(i int) int { return int(min(3, max(0, (end-t.T[i])*4/span))) }
	for i := 0; i < len(pts)-1; {
		b := band(i + 1)
		j := i + 1
		for j < len(pts)-1 && band(j+1) == b {
			j++
		}
		f.line(thin(pts[i:j+1]), raster.Stroke{Width: width, Color: col, Alpha: al * Fade[b]})
		i = j
	}
}

// thin drops points too close together to change a line on screen.
func thin(pts []raster.Point) []raster.Point {
	out := make([]raster.Point, 1, len(pts))
	out[0] = pts[0]
	for i, p := range pts[1:] {
		q := out[len(out)-1]
		if dx, dy := p.X-q.X, p.Y-q.Y; dx*dx+dy*dy > 2.5 || i == len(pts)-2 {
			out = append(out, p)
		}
	}
	return out
}

// iconSize is half the size of a track's symbol.
func iconSize(zoom float64) float64 {
	switch {
	case zoom >= 8:
		return 6
	case zoom >= 5:
		return 4.6
	case zoom >= 3:
		return 2.4
	}
	return 1.9
}

func (f *frame) tracks(s *Scene) {
	size := iconSize(f.zoom)
	inView := 0
	W, H := float64(f.c.W), float64(f.c.H)
	for i := range s.Tracks {
		f.at(s.Tracks[i].Lon, s.Tracks[i].Lat, 0, func(x, y float64) {
			if x < W {
				inView++
			}
		})
	}
	labels := s.Labels && inView <= 60
	crowded := inView > 200
	until := s.At.Add(s.Ahead)
	for i := range s.Tracks {
		t := &s.Tracks[i]
		sel := s.SelKind == "track" && s.SelID == t.ID
		col := KindColor[t.Kind]
		if s.TrackEllipses || sel {
			st := raster.Stroke{Width: 1.3, Color: col, Alpha: 0.95}
			if sel {
				st.Color = Selected
			}
			f.ellipse(t.Lon, t.Lat, float64(t.EE), float64(t.EN), float64(t.NN), s.Scale, st, 2)
		}
		if (s.Projections || sel) && s.Ahead > 0 && len(t.Projected) > 0 {
			f.projection(t, s, until, col, sel, crowded)
		}
	}
	f.actual(s)
	if !s.Icons {
		return
	}
	for i := range s.Tracks {
		t := &s.Tracks[i]
		sel := s.SelKind == "track" && s.SelID == t.ID
		col := KindColor[t.Kind]
		f.at(t.Lon, t.Lat, 60, func(x, y float64) {
			z := size
			if sel {
				z = math.Max(size, 5) + 1
				f.c.Line(raster.EllipsePoints(x, y, z+6, z+6, 0, 36), raster.Stroke{Width: 1.6, Color: Selected, Alpha: 1})
			}
			icon(f.c, x, y, z, t.Kind, math.Atan2(float64(t.VE), float64(t.VN)), col)
			if (labels && x > 0 && x < W && y > 0 && y < H) || sel {
				f.label(label{text: t.Title(), x: x + z + 5, y: y + 4, size: 11, col: Ink, rank: first(sel, byTrack)})
			}
		})
	}
}

// actual draws where tracks really went after the selected time, in a paler
// line than the past. Its dots are at the times of the hollow projected ones.
func (f *frame) actual(s *Scene) {
	for i := range s.Actual {
		t := &s.Actual[i]
		c := KindColor[t.Kind]
		pale := func(v uint8) uint8 { return uint8((int(v) + 2*255) / 3) }
		col := raster.RGB{R: pale(c.R), G: pale(c.G), B: pale(c.B)}
		st := raster.Stroke{Width: 1, Color: col, Alpha: 0.75}
		if s.SelKind == "track" && s.SelID == t.ID {
			st.Width, st.Alpha = 1.7, 1
		}
		f.line(f.path(len(t.Lon), func(i int) (float64, float64) { return t.Lon[i], t.Lat[i] }), st)
		for _, at := range f.marked[t.ID] {
			ms := at.UnixMilli()
			j, _ := slices.BinarySearch(t.T, ms)
			if j == 0 || j == len(t.T) {
				continue // not seen by then, or not any more
			}
			part := float64(ms-t.T[j-1]) / float64(t.T[j]-t.T[j-1])
			lon := t.Lon[j-1] + math.Remainder(t.Lon[j]-t.Lon[j-1], 360)*part
			lat := t.Lat[j-1] + (t.Lat[j]-t.Lat[j-1])*part
			f.at(lon, lat, 5, func(x, y float64) { f.c.Disc(x, y, 2.4, col, 1) })
		}
	}
}

// projection draws where a track is expected to go. In a crowded view only the
// last state gets a mark, and the lines are lighter.
func (f *frame) projection(t *store.Track, s *Scene, until time.Time, col raster.RGB, sel, crowded bool) {
	if !sel && !s.TrackEllipses {
		box := geo.NoBox()
		box.Add(t.Lon, t.Lat)
		for _, p := range t.Projected {
			box.Add(p.Lon, p.Lat)
		}
		if !f.near.MayShow(box) {
			return
		}
	}
	n := len(t.Projected) + 1
	lons, lats := append(make([]float64, 0, n), t.Lon), append(make([]float64, 0, n), t.Lat)
	prev := store.Projection{T: s.At, Lon: t.Lon, Lat: t.Lat, EE: t.EE, EN: t.EN, NN: t.NN}
	marks := make([]store.Projection, 0, n)
	for _, p := range t.Projected {
		if !p.T.After(s.At) {
			continue
		}
		if p.T.After(until) {
			q := prev.Toward(p, until)
			lons, lats = append(lons, q.Lon), append(lats, q.Lat)
			if s.TrackEllipses || sel {
				marks = append(marks, q)
			}
			break
		}
		lons, lats = append(lons, p.Lon), append(lats, p.Lat)
		marks = append(marks, p)
		prev = p
	}
	pts := f.path(len(lons), func(i int) (float64, float64) { return lons[i], lats[i] })
	length := 0.0
	for i := 1; i < len(pts); i++ {
		length += math.Hypot(pts[i].X-pts[i-1].X, pts[i].Y-pts[i-1].Y)
	}
	if length < 3 {
		return
	}
	st := raster.Stroke{Width: 1.1, Color: col, Alpha: 0.85, Dash: []float64{4, 3}}
	if sel {
		st.Width, st.Alpha = 1.7, 1
	} else if crowded {
		st.Alpha = 0.6
	}
	f.line(pts, st)
	lx, ly := f.xy(t.Lon, t.Lat)
	for i, p := range marks {
		// Mark states only where there is room to tell them apart.
		if x, y := f.xy(p.Lon, p.Lat); (f.zoom >= 5 || sel) && (!crowded || sel || i == len(marks)-1) && math.Hypot(x-lx, y-ly) > 14 {
			lx, ly = x, y
			if len(s.Actual) > 0 {
				if f.marked == nil {
					f.marked = map[string][]time.Time{}
				}
				f.marked[t.ID] = append(f.marked[t.ID], p.T)
			}
			f.at(p.Lon, p.Lat, 5, func(x, y float64) {
				f.c.Ring(x, y, 2.4, 1.1, col, 0.95)
			})
		}
		// One ellipse, where the look-ahead ends, says how sure the projection
		// is. A selected track shows every step on the way there.
		if (s.TrackEllipses && i == len(marks)-1) || sel {
			f.ellipse(p.Lon, p.Lat, float64(p.EE), float64(p.EN), float64(p.NN), s.Scale,
				raster.Stroke{Width: 1, Color: col, Alpha: 0.5, Dash: []float64{3, 3}}, 3)
		}
	}
}

// icon draws a track: a dart for aircraft, a diamond for ships, a square for
// ground objects.
func icon(c *raster.Canvas, x, y, z float64, k wire.Kind, heading float64, col raster.RGB) {
	shape := func(z float64) []raster.Point {
		switch k {
		case wire.Air:
			s, k := math.Sincos(heading)
			r := func(e, n float64) raster.Point { return raster.Point{X: x + (e*k+n*s)*z, Y: y + (e*s-n*k)*z} }
			return []raster.Point{r(0, 1.45), r(0.95, -1), r(0, -0.5), r(-0.95, -1)}
		case wire.Maritime:
			return []raster.Point{{X: x, Y: y - z*1.25}, {X: x + z*0.95, Y: y}, {X: x, Y: y + z*1.25}, {X: x - z*0.95, Y: y}}
		case wire.Ground:
			return box(x-z*0.8, y-z*0.8, x+z*0.8, y+z*0.8)[0]
		}
		return raster.EllipsePoints(x, y, z, z, 0, 12)
	}
	c.Polygon([][]raster.Point{shape(z + 1.4)}, Halo, 0.85)
	c.Polygon([][]raster.Point{shape(z)}, col, 1)
}

// crowdOfTruth is how many crosses of the truth show at full size on a map that
// is not close.
const crowdOfTruth = 300

// seen counts the objects that show on the canvas.
func (f *frame) seen(objects []Object) int {
	n := 0
	for _, o := range objects {
		f.at(o.Lon, o.Lat, 0, func(float64, float64) { n++ })
	}
	return n
}

func (f *frame) truth(s *Scene) {
	if s.Link != nil {
		l := s.Link
		f.line(f.path(2, func(i int) (float64, float64) {
			if i == 0 {
				return l.Lon1, l.Lat1
			}
			return l.Lon2, l.Lat2
		}), raster.Stroke{Width: 1.6, Color: Truth, Alpha: 1})
	}
	r, width, alpha := 3.4, 1.4, 1.0 // the arms reach out from under the track's icon
	if f.zoom >= 8 {
		r = 9
	} else if f.zoom >= 5 {
		r = 6.5
	}
	// Hundreds of crosses would hide what they are there to be compared with.
	if f.zoom < 8 && f.seen(s.Truth) > crowdOfTruth {
		r, width, alpha = min(r, 4.8), 1.1, 0.75
	}
	for _, o := range s.Truth {
		sel := s.SelKind == "truth" && s.SelID == o.ID
		f.at(o.Lon, o.Lat, 10, func(x, y float64) {
			st, r := raster.Stroke{Width: width, Color: Truth, Alpha: alpha}, r
			if sel {
				st.Color, st.Alpha, st.Width, r = Selected, 1, 1.6, max(r, 7)
				f.label(label{text: cmp.Or(o.Name, o.ID), x: x + 9, y: y + 4, size: 11, col: Ink, rank: bySelected})
			}
			f.c.Line([]raster.Point{{X: x - r, Y: y - r}, {X: x + r, Y: y + r}}, st)
			f.c.Line([]raster.Point{{X: x - r, Y: y + r}, {X: x + r, Y: y - r}}, st)
		})
	}
}
