package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// hit is one thing found under the pointer.
type hit struct {
	Kind  string  `json:"kind"` // track, satellite, truth, task, measurement or item
	ID    string  `json:"id"`
	Title string  `json:"title"`
	Note  string  `json:"note"`
	Lon   float64 `json:"lon"`
	Lat   float64 `json:"lat"`
	Feed  string  `json:"feed,omitempty"` // of an item
	dist  float64
	Data  any `json:"data,omitempty"`
}

// pick lists what is under a click: the browser only has pictures.
func (s *Server) pick(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	lon, e1 := strconv.ParseFloat(r.URL.Query().Get("lon"), 64)
	lat, e2 := strconv.ParseFloat(r.URL.Query().Get("lat"), 64)
	z, e3 := strconv.Atoi(r.URL.Query().Get("z"))
	if e1 != nil || e2 != nil || e3 != nil || z < 0 || z > 19 || !(math.Abs(lat) <= 90) || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return badRequest("lon, lat and z are needed")
	}
	lon = geo.WrapLon(lon)
	world := float64(int64(256) << z)
	px, py := geo.MercX(lon)*world, geo.MercY(lat)*world
	far := func(lo, la float64) float64 {
		dx := math.Abs(geo.MercX(geo.WrapLon(lo))*world - px)
		return math.Hypot(math.Min(dx, world-dx), geo.MercY(la)*world-py)
	}
	out := []hit{}
	const reach = 10
	if q.layers["tracks"] {
		ts, err := s.d.tracksAt(r.Context(), q.set, q.at, false)
		if err != nil {
			return err
		}
		for i := range ts {
			t := &ts[i]
			if d := far(t.Lon, t.Lat); d < reach && kindWanted(q.filter.Kinds, t.Kind) {
				out = append(out, hit{Kind: "track", ID: t.ID, Title: t.Title(), Note: trackNote(t), Lon: t.Lon, Lat: t.Lat, dist: d})
			}
		}
	}
	if q.layers["truth"] {
		ts, err := s.d.truthAt(r.Context(), q.set, q.at, q.filter.Kinds)
		if err != nil {
			return err
		}
		names := &about{}
		if q.set.Run {
			if names, err = s.about(r.Context(), q.set); err != nil {
				return err
			}
		}
		for _, t := range ts {
			if d := far(t.Lon, t.Lat); d < reach {
				h := hit{Kind: "truth", ID: t.ID, Title: t.ID, Note: "true " + t.Kind.String() + " object", Lon: t.Lon, Lat: t.Lat, dist: d + 1}
				if e, ok := names.entities[t.ID]; ok {
					h.Title, h.Note = e.Name, "truth: "+lower(e.Title)+" "+t.ID
				}
				out = append(out, h)
			}
		}
	}
	p, err := s.d.plan(r.Context(), q.set)
	if err != nil {
		return err
	}
	if q.layers["satellites"] || q.layers["footprints"] {
		for _, h := range p.sats {
			if e := h.KnownAt(q.at); e != nil {
				if lo, la, _, err := e.Geodetic(q.at); err == nil {
					if d := far(lo, la); d < reach+2 {
						out = append(out, hit{Kind: "satellite", ID: h.Sat, Title: h.Sat, Note: "satellite", Lon: lo, Lat: la, dist: d})
					}
				}
			}
		}
	}
	var around []hit
	if q.set.Run {
		near, images, err := s.itemHits(r.Context(), q, store.View{Level: uint(z + 8), W: 1, H: 1}, lon, lat, reach)
		if err != nil {
			return err
		}
		out, around = append(out, near[:min(len(near), 40)]...), images
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].dist < out[j].dist })
	if q.set.Run {
		out = append(out[:min(len(out), 24)], around[:min(len(around), 6)]...)
	} else if len(out) > 12 {
		out = out[:12]
	}
	if q.layers["measurements"] && !q.set.Run {
		half := render.PointSize(z-1) + 2
		v := store.View{Level: uint(z + 8), X0: int64(px) - int64(half), Y0: int64(py) - int64(half), W: 2*half + 1, H: 2*half + 1}
		ms, err := s.st.Measurements(r.Context(), q.set.Name, v, q.window(), q.filter, 8, true)
		if err != nil {
			return err
		}
		for _, m := range ms {
			out = append(out, hit{Kind: "measurement", ID: m.Sensor + " " + m.T.Format("15:04:05"), Title: m.T.Format("15:04:05.0") + " UTC",
				Note: m.Kind + " measurement by " + m.Sensor, Lon: float64(m.Lon), Lat: float64(m.Lat), Data: measurementFacts(&m, q.conf)})
		}
	}
	if q.layers["tasks"] {
		for _, t := range p.tasksAt(q.at, q.back, q.ahead, q.layers["actual"]) {
			if inside(t.Polygon, lon, lat) {
				out = append(out, hit{Kind: "task", ID: t.ID, Title: t.Name, Note: [3]string{"past", "active", "upcoming"}[t.Phase] + " task", Lon: lon, Lat: lat})
			}
		}
	}
	return reply(w, out)
}

func trackNote(t *store.Track) string {
	if t.Note.Class == "" {
		return t.Kind.String() + " track"
	}
	if t.Title() == t.ID {
		return "track, " + lower(words(t.Note.Class))
	}
	return "track " + t.ID + ", " + lower(words(t.Note.Class))
}

func inside(poly [][2]float64, lon, lat float64) bool {
	return inRing(poly, lon-360, lat) || inRing(poly, lon, lat) || inRing(poly, lon+360, lat)
}

// inRing reports whether x, y lies inside a closed outline.
func inRing(ring [][2]float64, x, y float64) bool {
	in := false
	j := len(ring) - 1
	for i := range ring {
		a, b := ring[i], ring[j]
		if (a[1] > y) != (b[1] > y) && x < (b[0]-a[0])*(y-a[1])/(b[1]-a[1])+a[0] {
			in = !in
		}
		j = i
	}
	return in
}

// fact is one line of the details panel.
type fact struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func measurementFacts(m *store.Measurement, conf float64) []fact {
	return []fact{
		{"Measured", stamp(m.T)}, {"Received", stamp(m.Received)}, {"Position", position(float64(m.Lon), float64(m.Lat))},
		{"Altitude", height(m.Alt, m.UU, conf)}, {"Uncertainty", ellipse(m.EE, m.EN, m.NN, conf)}, {"Value", strconv.FormatFloat(float64(m.Value), 'f', 1, 32)},
		{"Sensor", m.Sensor},
	}
}

func stamp(t time.Time) string { return t.UTC().Format("2 Jan 15:04:05") + " UTC" }

func position(lon, lat float64) string {
	h := func(v float64, p, n string) string {
		if v < 0 {
			return strconv.FormatFloat(-v, 'f', 4, 64) + "°\u00a0" + n
		}
		return strconv.FormatFloat(v, 'f', 4, 64) + "°\u00a0" + p
	}
	return h(lat, "N", "S") + ", " + h(lon, "E", "W")
}

func metres(v float64) string {
	if math.Abs(v) >= 9950 {
		return strconv.FormatFloat(v/1000, 'f', 1, 64) + " km"
	}
	return strconv.FormatFloat(v, 'f', 0, 64) + " m"
}

// height gives an altitude with the vertical part of its covariance.
func height(alt, uu float32, conf float64) string {
	s := metres(float64(alt))
	if uu > 0 {
		s += " ± " + metres(math.Sqrt(float64(uu))*geo.Scale1D(conf))
	}
	return s
}

func ellipse(ee, en, nn float32, conf float64) string {
	a, b, _ := geo.Ellipse(float64(ee), float64(en), float64(nn))
	k := geo.Scale2D(conf)
	return "± " + metres(a*k) + " × " + metres(b*k) + " (" + strconv.FormatFloat(conf*100, 'f', -1, 64) + "%)"
}

func ago(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return d.String()
	}
	return strings.TrimSuffix(d.Round(time.Minute).String(), "0s")
}

// age tells how far an orbit has to be followed from its epoch.
func age(d time.Duration) string {
	if d < 0 {
		return "for " + ago(-d) + " after the selected time"
	}
	return ago(d) + " old at the selected time"
}

// entity describes one selected thing at the selected time.
func (s *Server) entity(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	var out struct {
		Title string `json:"title"`
		Note  string `json:"note"`
		Facts []fact `json:"facts"`
		// Where it is now, if it is anywhere.
		Lon   *float64 `json:"lon,omitempty"`
		Lat   *float64 `json:"lat,omitempty"`
		Start int64    `json:"start,omitempty"`
		End   int64    `json:"end,omitempty"`
	}
	out.Title = q.selID
	p, err := s.d.plan(r.Context(), q.set)
	if err != nil {
		return err
	}
	switch q.selKind {
	case "track":
		out.Note = "No report of this track at the selected time"
		ts, err := s.d.tracksAt(r.Context(), q.set, q.at, false)
		if err != nil {
			return err
		}
		for i := range ts {
			t := &ts[i]
			if t.ID != q.selID {
				continue
			}
			speed := math.Hypot(float64(t.VE), float64(t.VN))
			hdg := math.Mod(math.Atan2(float64(t.VE), float64(t.VN))/geo.Deg+360, 360)
			va, _, _ := geo.Ellipse(float64(t.VEE), float64(t.VEN), float64(t.VNN))
			out.Note, out.Lon, out.Lat = t.Kind.String()+" track", &t.Lon, &t.Lat
			out.Facts = []fact{{"Position", position(t.Lon, t.Lat)}, {"Altitude", height(t.Alt, t.UU, q.conf)},
				{"Speed", strconv.FormatFloat(speed, 'f', 1, 64) + " m/s ± " + strconv.FormatFloat(va*geo.Scale2D(q.conf), 'f', 1, 64)},
				{"Heading", strconv.FormatFloat(hdg, 'f', 0, 64) + "°"},
				{"Uncertainty", ellipse(t.EE, t.EN, t.NN, q.conf)},
				{"Last report", stamp(t.T) + ", " + ago(q.at.Sub(t.T)) + " earlier"}}
			if n := t.Note; n.Status != "" {
				out.Title, out.Note = t.Title(), trackNote(t)+", "+n.Status
			}
			if n := len(t.Projected); n > 0 {
				out.Facts = append(out.Facts, fact{"Projected to", stamp(t.Projected[n-1].T)})
			}
		}
		if q.set.Truth > 0 {
			m, err := s.st.MatchFor(r.Context(), q.set.Name, q.selID, "", q.at)
			if err != nil {
				return err
			}
			if m != nil {
				out.Facts = append(out.Facts, fact{"True object", m.Object}, fact{"Error at last score", metres(float64(m.Err))})
			}
		}
	case "truth":
		ts, err := s.d.truthAt(r.Context(), q.set, q.at, nil)
		if err != nil {
			return err
		}
		var what *run.Entry
		if q.set.Run {
			a, err := s.about(r.Context(), q.set)
			if err != nil {
				return err
			}
			if e, ok := a.entities[q.selID]; ok {
				what = &e
			}
		}
		for i := range ts {
			if t := &ts[i]; t.ID == q.selID {
				out.Note, out.Lon, out.Lat = "true "+t.Kind.String()+" object", &t.Lon, &t.Lat
				out.Facts = []fact{{"Position", position(t.Lon, t.Lat)}, {"Altitude", metres(float64(t.Alt))},
					{"Speed", strconv.FormatFloat(math.Hypot(float64(t.VE), float64(t.VN)), 'f', 1, 64) + " m/s"}}
				if st, err := s.st.StatesAt(r.Context(), q.set.Name, q.at, t.ID); err == nil && what != nil && st[t.ID].Phase != "" {
					out.Facts = append(out.Facts, fact{"Doing", st[t.ID].Phase}, fact{"Heading", bearing(st[t.ID].Heading)})
				}
			}
		}
		if what != nil {
			out.Title, out.Note = what.Name, "Truth: "+lower(what.Title)+" "+what.ID
			out.Facts = append(out.Facts, fact{"Size", fmt.Sprintf("%.1f × %.1f × %.1f m", what.Length, what.Width, what.Height)}, fact{"Role", what.Persona},
				fact{"Callsign", what.Callsign}, fact{"Address", what.Address})
		}
		m, err := s.st.MatchFor(r.Context(), q.set.Name, "", q.selID, q.at)
		if err != nil {
			return err
		}
		if m != nil {
			out.Facts = append(out.Facts, fact{"Followed by track", m.Track}, fact{"Error at last score", metres(float64(m.Err))})
		} else if !q.set.Run { // the score of a run may have yet to get here
			out.Facts = append(out.Facts, fact{"Followed by track", "none"})
		}
	case "satellite":
		h := p.satsBy[q.selID]
		if h == nil {
			return errNotFound
		}
		out.Note = "No orbit received by the selected time"
		if e := h.KnownAt(q.at); e != nil {
			lon, lat, alt, err := e.Geodetic(q.at)
			if err != nil {
				out.Note = "This orbit cannot be propagated to the selected time"
				break
			}
			out.Note, out.Lon, out.Lat = "satellite", &lon, &lat
			out.Facts = []fact{{"Over", position(lon, lat)}, {"Altitude", metres(alt)},
				{"Inclination", strconv.FormatFloat(e.OMM.Inclination, 'f', 1, 64) + "°"}, {"Period", ago(e.Period())},
				{"Field of view", strconv.FormatFloat(h.HalfFOV, 'f', 0, 64) + "° either side of straight down"},
				{"Footprint radius", metres(geo.FootprintAngle(alt, h.HalfFOV) * 6371008.8)},
				{"Orbit data", age(q.at.Sub(e.Epoch))}}
		}
	case "task":
		v := p.tasks[q.selID]
		if len(v) == 0 {
			return errNotFound
		}
		t := knownTask(v, q.at)
		if t == nil || q.layers["actual"] {
			t = &v[len(v)-1]
		}
		out.Title, out.Note = t.Name, t.Status+" task "+t.ID
		x, y := centre(t.Polygon)
		out.Lon, out.Lat, out.Start, out.End = &x, &y, t.Start.UnixMilli(), t.End.UnixMilli()
		out.Facts = []fact{{"Start", stamp(t.Start)}, {"End", stamp(t.End)}, {"Priority", strconv.Itoa(t.Priority)}}
		if t.Satellite != "" {
			out.Facts = append(out.Facts, fact{"Satellite", t.Satellite})
		}
		for _, o := range v {
			what := "Planned for " + stamp(o.Start)
			if o.Status == "cancelled" {
				what = "Cancelled"
			}
			if len(v) > 1 {
				out.Facts = append(out.Facts, fact{"Version " + strconv.Itoa(o.Version), what + ", received " + stamp(o.Updated)})
			}
		}
	default:
		return badRequest("sel must name a track, satellite, task or truth object")
	}
	return reply(w, out)
}

func centre(p [][2]float64) (x, y float64) {
	for _, q := range p {
		x += q[0] / float64(len(p))
		y += q[1] / float64(len(p))
	}
	return geo.WrapLon(x), y
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	text := strings.TrimSpace(r.URL.Query().Get("q"))
	out := []hit{}
	if len(text) < 2 {
		return reply(w, out)
	}
	p, err := s.d.plan(r.Context(), q.set)
	if err != nil {
		return err
	}
	has := func(v string) bool { return strings.Contains(strings.ToLower(v), strings.ToLower(text)) }
	for _, h := range p.sats {
		if has(h.Sat) && len(out) < 8 {
			out = append(out, hit{Kind: "satellite", ID: h.Sat, Title: h.Sat, Note: "satellite"})
		}
	}
	for _, id := range p.ids {
		if t := knownTask(p.tasks[id], q.at); t != nil && (has(id) || has(t.Name)) && len(out) < 16 {
			out = append(out, hit{Kind: "task", ID: id, Title: t.Name, Note: "task, " + stamp(t.Start)})
		}
	}
	if q.set.Run {
		return s.searchRun(w, r, q, has, out)
	}
	ts, err := s.st.Search(r.Context(), q.set.Name, text, q.at)
	if err != nil {
		return err
	}
	for _, t := range ts {
		out = append(out, hit{Kind: "track", ID: t, Title: t, Note: "track"})
	}
	return reply(w, out)
}

// searchRun finds tracks also by the name and the class that the tracker gave
// them, and true objects while the truth shows.
func (s *Server) searchRun(w http.ResponseWriter, r *http.Request, q *request, has func(string) bool, out []hit) error {
	ts, err := s.d.tracksAt(r.Context(), q.set, q.at, false)
	if err != nil {
		return err
	}
	// Tracks come first: there are the most of them, and places have many tasks.
	plan := out[:min(len(out), 8)]
	out = []hit{}
	for i := range ts {
		if t := &ts[i]; len(out) < 12 && (has(t.ID) || has(t.Note.Name) || has(words(t.Note.Class))) {
			out = append(out, hit{Kind: "track", ID: t.ID, Title: t.Title(), Note: trackNote(t)})
		}
	}
	out = append(out, plan...)
	if !q.layers["truth"] {
		return reply(w, out)
	}
	a, err := s.about(r.Context(), q.set)
	if err != nil {
		return err
	}
	most := len(out) + 8
	for _, id := range slices.Sorted(maps.Keys(a.entities)) {
		if e := a.entities[id]; len(out) < most && (has(id) || has(e.Name) || has(e.Title)) {
			out = append(out, hit{Kind: "truth", ID: id, Title: e.Name, Note: "truth: " + lower(e.Title) + " " + id})
		}
	}
	return reply(w, out)
}

// tasks lists what the timeline panel shows: every task known at the selected
// time that touches from..to.
func (s *Server) tasks(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	from, e1 := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	to, e2 := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	if e1 != nil || e2 != nil {
		return badRequest("from and to are needed")
	}
	p, err := s.d.plan(r.Context(), q.set)
	if err != nil {
		return err
	}
	type item struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Start    int64  `json:"start"`
		End      int64  `json:"end"`
		Priority int    `json:"priority"`
		Moved    bool   `json:"moved"`
		// West, south, east and north. East is past 180 across the date line.
		Box [4]float64 `json:"box"`
	}
	out := []item{}
	for _, id := range p.ids {
		v := p.tasks[id]
		t := knownTask(v, q.at)
		if q.layers["actual"] {
			t = &v[len(v)-1]
		}
		if t == nil || t.Status == "cancelled" || t.End.UnixMilli() < from || t.Start.UnixMilli() > to {
			continue
		}
		box := geo.Box{}
		for i, p := range t.Polygon {
			if i == 0 {
				box = geo.NoBox()
			}
			box.Add(p[0], p[1])
		}
		out = append(out, item{t.ID, t.Name, t.Start.UnixMilli(), t.End.UnixMilli(), t.Priority, t.Version > 1,
			[4]float64{box.Lon0, box.Lat0, box.Lon1, box.Lat1}})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return reply(w, out)
}

func (s *Server) histogram(w http.ResponseWriter, r *http.Request) error {
	set, err := s.d.dataset(r.Context(), r.PathValue("ds"))
	if err != nil {
		return err
	}
	from, to := set.From, set.To
	if set.Status == "live" {
		to = time.Now()
	}
	arrival := r.URL.Query().Get("by") == "arrival"
	steps := []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour}
	step := steps[len(steps)-1]
	for _, d := range steps {
		if to.Sub(from)/d < 400 {
			step = d
			break
		}
	}
	key := "hist|" + set.Key() + strconv.FormatBool(arrival) + strconv.FormatInt(to.Unix()/60, 10)
	v, ok := s.d.cache.get(key)
	if !ok {
		bins, err := s.bins(r.Context(), set, store.Window{From: from, To: to}, step, arrival)
		if err != nil {
			return err
		}
		v = bins
		s.d.cache.put(key, v, 40*len(bins), 5*time.Minute)
	}
	return reply(w, map[string]any{"step": step.Seconds(), "bins": v})
}

// bins counts measurements over time, those of a run by its files.
func (s *Server) bins(ctx context.Context, set *store.Dataset, w store.Window, step time.Duration, arrival bool) ([]store.Bin, error) {
	if !set.Run {
		return s.st.Histogram(ctx, set.Name, w, step)
	}
	all, err := s.st.ItemHistogram(ctx, set.Name, w, step, arrival)
	if err != nil {
		return nil, err
	}
	at := map[time.Time]int{}
	var out []store.Bin
	for _, b := range all {
		i, ok := at[b.T]
		if !ok {
			i = len(out)
			at[b.T], out = i, append(out, store.Bin{T: b.T})
		}
		out[i].N += b.N
	}
	return out, nil
}

func (s *Server) scores(w http.ResponseWriter, r *http.Request) error {
	set, err := s.d.dataset(r.Context(), r.PathValue("ds"))
	if err != nil {
		return err
	}
	out, err := s.st.Scores(r.Context(), set.Name)
	if err != nil {
		return err
	}
	return reply(w, out)
}

// worst lists where the tracker did worst.
func (s *Server) worst(w http.ResponseWriter, r *http.Request) error {
	set, err := s.d.dataset(r.Context(), r.PathValue("ds"))
	if err != nil {
		return err
	}
	out, err := s.st.Worst(r.Context(), set.Name, 6)
	if err != nil {
		return err
	}
	return reply(w, out)
}

func (s *Server) listDatasets(w http.ResponseWriter, r *http.Request) error {
	loading := s.loading.Load()
	s.d.forget() // another copy of the service may have changed the list
	all, err := s.d.datasets(r.Context())
	if err != nil {
		return err
	}
	out := append([]store.Dataset{}, all...)
	// The list may be a moment old; a page that just asked for a load relies on
	// seeing it.
	if loading != nil {
		i := slices.IndexFunc(out, func(d store.Dataset) bool { return d.Name == *loading })
		if i < 0 {
			out, i = append(out, store.Dataset{Name: *loading}), len(out)
		}
		out[i].Status = "loading"
	}
	for i := range out {
		if out[i].Status == "live" {
			out[i].To = time.Now().UTC()
		}
	}
	return reply(w, out)
}

// recordings lists the folders in the bucket that look like recordings.
func (s *Server) recordings(w http.ResponseWriter, r *http.Request) error {
	out := []string{}
	runs, err := s.st.Runs(r.Context())
	if err != nil {
		return err
	}
	var mu sync.Mutex
	g, ctx := errgroup.WithContext(r.Context())
	slots := make(gate, 8)
	var walk func(prefix string, depth int) error
	walk = func(prefix string, depth int) error {
		if err := slots.enter(ctx); err != nil {
			return err
		}
		subs, err := s.obj.Folders(ctx, prefix)
		slots.leave()
		if err != nil {
			return err
		}
		if slices.ContainsFunc(subs, func(f string) bool { return path.Base(f) == feed.In }) {
			// A run of the simulator, which the watcher brings in by itself. Only
			// one that a person removed is offered here, to bring it back.
			run := strings.TrimSuffix(prefix, "/")
			for name, r := range runs {
				if r.Prefix != run {
					continue
				}
				gone, err := s.st.Removed(ctx, name)
				if err != nil {
					return err
				}
				if gone {
					mu.Lock()
					out = append(out, run)
					mu.Unlock()
				}
			}
			return nil
		}
		for _, f := range subs {
			switch path.Base(f) {
			case "measurements", "tracks", "truth":
				mu.Lock()
				out = append(out, strings.TrimSuffix(prefix, "/"))
				mu.Unlock()
				return nil
			}
		}
		if depth < 3 {
			for _, f := range subs {
				g.Go(func() error { return walk(f, depth+1) })
			}
		}
		return nil
	}
	g.Go(func() error { return walk("", 0) })
	if err := g.Wait(); err != nil {
		return err
	}
	slices.Sort(out)
	return reply(w, out)
}

func (s *Server) loadDataset(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name   string `json:"name"`
		Prefix string `json:"prefix"`
		Fresh  bool   `json:"fresh"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		return badRequest("send a JSON object with name and prefix")
	}
	in.Prefix = strings.Trim(in.Prefix, "/")
	if in.Prefix == "" || strings.Contains(in.Prefix, "..") {
		return badRequest("choose a prefix")
	}
	if _, err := feed.ReadClock(r.Context(), s.obj, in.Prefix); err == nil {
		// A run of the simulator: the watcher starts over with one it does not know.
		in.Name = path.Base(in.Prefix)
		ctx := context.WithoutCancel(r.Context())
		if err := errors.Join(s.st.Delete(ctx, in.Name), s.st.ForgetRun(ctx, in.Name)); err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		return reply(w, in)
	}
	if in.Name == "" {
		in.Name = store.NameFor(in.Prefix)
	}
	if !store.ValidName(in.Name) || in.Name == store.Live {
		return badRequest("a name may use letters, digits, dots, dashes and underscores, and cannot be \"live\"")
	}
	if !s.loading.CompareAndSwap(nil, &in.Name) {
		return badRequest("another dataset is loading; try again when it is done")
	}
	// Answer once the load shows in the list, which another copy of the service
	// may be asked for next.
	began := make(chan error, 2)
	go func() {
		defer s.loading.Store(nil)
		defer s.d.forget()
		err := s.Load(s.base, in.Name, in.Prefix, in.Fresh, func() { began <- nil })
		if err != nil {
			slog.Error("load failed", "dataset", in.Name, "err", err)
		}
		began <- err
	}()
	if err := <-began; errors.Is(err, store.ErrLoading) {
		return badRequest(err.Error())
	} else if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	return reply(w, in)
}

// Load brings in a recording and then runs the follow-up step, if any.
func (s *Server) Load(ctx context.Context, name, prefix string, fresh bool, began func()) error {
	if err := s.st.Load(ctx, s.obj, name, prefix, fresh, began); err != nil {
		return err
	}
	if s.After != nil {
		return s.After(ctx, name)
	}
	return nil
}

func (s *Server) deleteDataset(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("ds")
	if name == store.Live {
		return badRequest("live data cannot be deleted here")
	}
	set, err := s.d.dataset(r.Context(), name)
	if err != nil {
		return err
	}
	if set.Status == "loading" {
		return badRequest("this dataset is still loading")
	}
	if err := s.st.Delete(context.WithoutCancel(r.Context()), name); err != nil {
		return err
	}
	return reply(w, map[string]bool{"deleted": true})
}
