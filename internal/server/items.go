package server

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery/geotiff"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// feedNames are the feeds in the order in which people see them.
var feedNames = []string{feed.MTI, feed.Signals, feed.Imagery, feed.Classification, feed.SelfReports}

// itemFilter says which items of a run show, by the layers and the time.
func (q *request) itemFilter() store.ItemFilter {
	f := store.ItemFilter{Window: store.Window{From: q.at.Add(-q.back), To: q.at}, ByArrival: q.byArrival, Filter: q.filter}
	for _, n := range feedNames {
		if q.layers[n] {
			f.Feeds = append(f.Feeds, n)
		}
	}
	if q.known && !q.byArrival {
		f.Known = q.at
	}
	return f
}

// mostItems bounds how many marks one picture has. Those left out lie under
// others or are the oldest.
const mostItems = 40_000

// fillItems gathers what a scene shows of the feeds.
func (s *Server) fillItems(ctx context.Context, q *request, v store.View, sc *render.Scene) error {
	sc.ByArrival = q.byArrival
	f := q.itemFilter()
	if len(f.Feeds) > 0 {
		// Marks of areas may reach into the picture from just outside it.
		wide := store.View{Level: v.Level, X0: v.X0 - 16, Y0: v.Y0 - 16, W: v.W + 32, H: v.H + 32}
		items, err := s.st.Items(ctx, q.set.Name, wide, f, 2, mostItems)
		if err != nil {
			return err
		}
		sc.Items = items
	}
	if q.selKind == "item" && !slices.ContainsFunc(sc.Items, func(m store.Item) bool { return m.ID == q.selID }) {
		one, err := s.st.ItemsByID(ctx, q.set.Name, q.selID)
		if err != nil {
			return err
		}
		sc.Items = append(one, sc.Items...)
	}
	if q.layers["pixels"] && !q.layers["meas"] {
		return s.drape(ctx, q, v, sc)
	}
	return nil
}

// drape gets the images to lay on the map: the newest few that are large enough
// to make something out, and in any case the selected one.
func (s *Server) drape(ctx context.Context, q *request, v store.View, sc *render.Scene) error {
	const most, least = 4, 80 // images, pixels
	var pick []*store.Item
	for i := range sc.Items {
		m := &sc.Items[i]
		if m.Feed != feed.Imagery || len(m.Shape.Ring) != 4 {
			continue
		}
		sel := q.selKind == "item" && q.selID == m.ID
		r := m.Shape.Ring
		wide := math.Abs(geo.MercX(r[1][0])-geo.MercX(r[0][0])) + math.Abs(geo.MercY(r[1][1])-geo.MercY(r[0][1]))
		if wide*float64(v.World()) < least {
			continue
		}
		if sel {
			pick = append([]*store.Item{m}, pick...)
		} else if !slices.ContainsFunc(pick, func(o *store.Item) bool { return o.Name == m.Name }) { // newest first, one a place
			pick = append(pick, m)
		}
	}
	pick = pick[:min(len(pick), most)]
	got := make([]*render.Picture, len(pick))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(2)
	for i, m := range pick {
		g.Go(func() (err error) {
			got[i], err = s.piece(ctx, m, v)
			return
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	for i := len(got) - 1; i >= 0; i-- { // the first one on top
		if got[i] != nil {
			sc.Pictures = append(sc.Pictures, *got[i])
		}
	}
	return nil
}

// piece is the part of an image that a view shows, no finer than the view.
func (s *Server) piece(ctx context.Context, m *store.Item, v store.View) (*render.Picture, error) {
	desc, raw, err := s.rawImage(ctx, m.Key)
	if err != nil {
		return nil, err
	}
	r := m.Shape.Ring
	world := float64(v.World())
	xy := func(p [2]float64) (float64, float64) {
		x := geo.MercX(p[0])*world - float64(v.X0)
		if x > world/2+float64(v.W) {
			x -= world
		}
		return x, geo.MercY(p[1])*world - float64(v.Y0)
	}
	x0, y0 := xy(r[0])
	x1, y1 := xy(r[1])
	x3, y3 := xy(r[3])
	ax, ay, bx, by := x1-x0, y1-y0, x3-x0, y3-y0
	det := ax*by - ay*bx
	if det == 0 {
		return nil, nil
	}
	// Where the corners of the view lie in the image, from 0 to 1.
	u0, u1, v0, v1 := 1.0, 0.0, 1.0, 0.0
	for _, c := range [4][2]float64{{0, 0}, {float64(v.W), 0}, {float64(v.W), float64(v.H)}, {0, float64(v.H)}} {
		ex, ey := c[0]-x0, c[1]-y0
		u, w := (ex*by-ey*bx)/det, (ey*ax-ex*ay)/det
		u0, u1, v0, v1 = min(u0, u), max(u1, u), min(v0, w), max(v1, w)
	}
	const step = 256 // so that small moves of the map share a piece
	W, H := desc.Width, desc.Height
	box := [4]int{int(max(0, u0)*float64(W)) / step * step, int(max(0, v0)*float64(H)) / step * step,
		min(W, (int(min(1, u1)*float64(W))/step+1)*step), min(H, (int(min(1, v1)*float64(H))/step+1)*step)}
	if box[2] <= box[0] || box[3] <= box[1] {
		return nil, nil
	}
	// Twice the pixels of the view, for sharp screens.
	scale := 2 * max(math.Hypot(ax, ay)/float64(W), math.Hypot(bx, by)/float64(H))
	px := 256
	for side := scale * float64(max(box[2]-box[0], box[3]-box[1])); float64(px) < side && px < 2048; px *= 2 {
	}
	gray, err := s.preview(ctx, m.Key, raw, px, &box)
	if err != nil {
		return nil, err
	}
	at := func(i, j int) [2]float64 {
		u, w := float64(i)/float64(W), float64(j)/float64(H)
		return [2]float64{r[0][0] + u*(r[1][0]-r[0][0]) + w*(r[3][0]-r[0][0]), r[0][1] + u*(r[1][1]-r[0][1]) + w*(r[3][1]-r[0][1])}
	}
	return &render.Picture{Gray: gray, UL: at(box[0], box[1]), UR: at(box[2], box[1]), LL: at(box[0], box[3])}, nil
}

type rawImage struct {
	desc feed.Image
	data []byte
}

// rawImage gets a whole image file, and keeps the last few in memory.
func (s *Server) rawImage(ctx context.Context, key string) (*feed.Image, []byte, error) {
	r, err := fetch(ctx, s.files, "raw|"+key, func() (*rawImage, int, time.Duration, error) {
		b, _, err := s.obj.GetRange(ctx, key, 0, 0)
		if err != nil {
			return nil, 0, 0, err
		}
		d, err := feed.Description(b)
		if err != nil {
			return nil, 0, 0, err
		}
		r := &rawImage{data: b}
		return r, len(b), 10 * time.Minute, json.Unmarshal(d, &r.desc)
	})
	if err != nil {
		return nil, nil, err
	}
	return &r.desc, r.data, nil
}

func (s *Server) preview(ctx context.Context, key string, raw []byte, px int, box *[4]int) (*image.Gray, error) {
	name := fmt.Sprint("preview|", key, px)
	if box != nil {
		name += fmt.Sprint(*box)
	}
	return fetch(ctx, s.files, name, func() (*image.Gray, int, time.Duration, error) {
		if err := s.draw.enter(ctx); err != nil {
			return nil, 0, 0, err
		}
		defer s.draw.leave()
		m, err := geotiff.Preview(raw, px, box)
		if err != nil {
			return nil, 0, 0, err
		}
		g, ok := m.(*image.Gray)
		if !ok {
			return nil, 0, 0, fmt.Errorf("the preview is a %T", m)
		}
		return g, len(g.Pix), 10 * time.Minute, nil
	})
}

// about holds the small lists of a run's truth.
type about struct {
	entities map[string]run.Entry
	sites    map[string]world.Site
	list     []render.Site
}

func (s *Server) about(ctx context.Context, set *store.Dataset) (*about, error) {
	return fetch(ctx, s.d.cache, "about|"+set.Key(), func() (*about, int, time.Duration, error) {
		o := &about{entities: map[string]run.Entry{}, sites: map[string]world.Site{}}
		size := 1000
		for _, kind := range []string{"entity", "site"} {
			docs, err := s.st.Docs(ctx, set.Name, kind)
			if err != nil {
				return nil, 0, 0, err
			}
			for _, d := range docs {
				size += len(d.Body)
				var e run.Entry
				var p world.Site
				if kind == "entity" {
					if err := json.Unmarshal(d.Body, &e); err != nil {
						return nil, 0, 0, err
					}
					o.entities[d.ID] = e
				} else {
					if err := json.Unmarshal(d.Body, &p); err != nil {
						return nil, 0, 0, err
					}
					p.Shapes, p.Slots = nil, nil
					o.sites[d.ID] = p
					o.list = append(o.list, render.Site{ID: p.ID, Name: p.Name, Kind: string(p.Kind), Lon: p.Lon, Lat: p.Lat, Radius: p.Radius})
				}
			}
		}
		ttl := 5 * time.Minute
		if len(o.entities) == 0 {
			ttl = 2 * time.Second // they are on their way
		}
		return o, size, ttl, nil
	})
}

// itemHits finds the items under a click. Those with a mark come nearest first,
// then bearings that pass there, then images around it.
func (s *Server) itemHits(ctx context.Context, q *request, v store.View, lon, lat float64, reach float64) (near, around []hit, err error) {
	f := q.itemFilter()
	if len(f.Feeds) == 0 {
		return nil, nil, nil
	}
	n := int64(reach)
	px, py := geo.MercX(lon)*float64(v.World()), geo.MercY(lat)*float64(v.World())
	small := store.View{Level: v.Level, X0: int64(px) - n, Y0: int64(py) - n, W: int(2*n + 1), H: int(2*n + 1)}
	items, err := s.st.Items(ctx, q.set.Name, small, f, 1, 400)
	if err != nil {
		return nil, nil, err
	}
	world := float64(v.World())
	xy := func(lo, la float64) (float64, float64) {
		return px + math.Remainder(geo.MercX(lo)*world-px, world) - px, geo.MercY(la)*world - py
	}
	for i := range items {
		m := &items[i]
		h := hit{Kind: "item", ID: m.ID, Title: itemTitle(m), Note: itemNote(m), Feed: m.Feed, Lon: m.Lon, Lat: m.Lat}
		x, y := xy(m.Lon, m.Lat)
		h.dist = math.Hypot(x, y)
		if h.dist <= reach {
			near = append(near, h)
			continue
		}
		h.dist = math.Inf(1)
		for k := 1; k < len(m.Shape.Line); k++ {
			ax, ay := xy(m.Shape.Line[k-1][0], m.Shape.Line[k-1][1])
			bx, by := xy(m.Shape.Line[k][0], m.Shape.Line[k][1])
			if d, x, y := toLine(ax, ay, bx, by); d < h.dist {
				// Its place is the nearest point of the line, which may be long.
				h.dist, h.Lon, h.Lat = d, geo.WrapLon(geo.MercLon((px+x)/world)), geo.MercLat((py+y)/world)
			}
		}
		if h.dist <= 6 {
			h.dist += 2
			near = append(near, h)
		} else if m.Feed == feed.Imagery && inside(m.Shape.Ring, lon, lat) {
			around = append(around, h)
		} else if m.Feed == feed.Classification {
			// Its box may be large on a close map.
			half := geo.Distance(lon, lat, m.Lon, m.Lat)
			if half < float64(max(m.Length, m.Width))/2 {
				h.dist = 3
				near = append(near, h)
			}
		}
	}
	return near, around, nil
}

// toLine is the distance from the origin to a line between two points, and the
// nearest point on it.
func toLine(ax, ay, bx, by float64) (d, x, y float64) {
	dx, dy := bx-ax, by-ay
	k := 0.0
	if l := dx*dx + dy*dy; l > 0 {
		k = max(0, min(1, -(ax*dx+ay*dy)/l))
	}
	x, y = ax+k*dx, ay+k*dy
	return math.Hypot(x, y), x, y
}

// feeds answers for the panel of what each feed delivered: files over time and
// how late they came.
func (s *Server) feeds(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	if !q.set.Run {
		return badRequest("only runs of the simulator have feeds")
	}
	win := store.Window{From: q.set.From.Add(-10 * 24 * time.Hour), To: q.at}
	step := time.Hour
	for _, d := range []time.Duration{time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute} {
		if q.at.Sub(q.set.From)/d <= 150 {
			step = d
			break
		}
	}
	var out struct {
		Step   float64           `json:"step"`
		From   time.Time         `json:"from"`
		To     time.Time         `json:"to"`
		Bins   []store.FeedBin   `json:"bins"`
		Delays []store.FeedDelay `json:"delays"`
	}
	out.Step, out.From, out.To = step.Seconds(), q.set.From, q.at
	g, ctx := errgroup.WithContext(r.Context())
	g.Go(func() (err error) {
		out.Bins, err = s.st.ItemHistogram(ctx, q.set.Name, store.Window{From: q.set.From, To: q.at}, step, q.byArrival)
		return
	})
	g.Go(func() (err error) { out.Delays, err = s.st.ItemDelays(ctx, q.set.Name, win); return })
	if err := g.Wait(); err != nil {
		return err
	}
	return reply(w, out)
}

// clock tells how far a run is. The simulator writes the time to S3 every
// second; what the map can show is what the watcher has stored.
func (s *Server) clock(w http.ResponseWriter, r *http.Request) error {
	set, err := s.d.dataset(r.Context(), r.PathValue("ds"))
	if err != nil {
		return err
	}
	if !set.Run {
		return badRequest("only runs of the simulator have a clock")
	}
	c, err := fetch(r.Context(), s.d.cache, "clock|"+set.Prefix, func() (feed.Clock, int, time.Duration, error) {
		c, err := feed.ReadClock(r.Context(), s.obj, set.Prefix)
		return c, 200, 300 * time.Millisecond, err
	})
	if err != nil {
		return err
	}
	runs, err := fetch(r.Context(), s.d.cache, "runs", func() (map[string]store.Run, int, time.Duration, error) {
		m, err := s.st.Runs(r.Context())
		return m, 500 * len(m), 300 * time.Millisecond, err
	})
	if err != nil {
		return err
	}
	a, err := s.about(r.Context(), set)
	if err != nil {
		return err
	}
	var box []float64 // of the sites: where to look
	for _, p := range a.list {
		if box == nil {
			box = []float64{p.Lon, p.Lat, p.Lon, p.Lat}
		}
		box = []float64{min(box[0], p.Lon), min(box[1], p.Lat), max(box[2], p.Lon), max(box[3], p.Lat)}
	}
	out := map[string]any{"box": box, "clock": c, "stored": runs[set.Name].Stored, "status": set.Status, "message": set.Message, "wall": time.Now().UTC(), "updated": set.Updated}
	if t, err := time.Parse("20060102/1504", runs[set.Name].OutMark); err == nil {
		out["tracked"] = t // the tracker may be far behind the sensors
	}
	return reply(w, out)
}

// control asks a running simulation for another speed, or to pause.
func (s *Server) control(w http.ResponseWriter, r *http.Request) error {
	set, err := s.d.dataset(r.Context(), r.PathValue("ds"))
	if err != nil {
		return err
	}
	if !set.Run {
		return badRequest("only runs of the simulator can be controlled")
	}
	var in feed.Control
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
		return badRequest("send a JSON object with speed and paused")
	}
	if !(in.Speed >= 0 && in.Speed <= 100_000) {
		return badRequest("speed must be from 0, for as fast as possible, to 100000")
	}
	if err := feed.WriteControl(r.Context(), s.obj, set.Prefix, in); err != nil {
		return err
	}
	return reply(w, in)
}

// history lists the measurements of a track or a true entity over time.
func (s *Server) history(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	type dot struct {
		ID        string    `json:"id"`
		Feed      string    `json:"feed"`
		Collected time.Time `json:"collected"`
		Available time.Time `json:"available"`
	}
	out := struct {
		Items  []dot             `json:"items"`
		Points []store.TrackFile `json:"points,omitempty"`
	}{Items: []dot{}}
	switch q.selKind {
	case "track":
		if out.Points, err = s.st.TrackFiles(r.Context(), q.set.Name, q.selID, q.at, 60); err != nil {
			return err
		}
		var ids []string
		for _, p := range out.Points {
			ids = append(ids, p.Sources...)
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		items, err := s.st.ItemsByID(r.Context(), q.set.Name, ids[:min(len(ids), 2000)]...)
		if err != nil {
			return err
		}
		for _, m := range items {
			out.Items = append(out.Items, dot{m.ID, m.Feed, m.Collected, m.Available})
		}
		slices.SortFunc(out.Items, func(a, b dot) int { return b.Collected.Compare(a.Collected) })
	case "truth":
		hours, err := strconv.ParseFloat(r.URL.Query().Get("hours"), 64)
		if err != nil || !(hours > 0 && hours < 1000) {
			hours = 24
		}
		span := time.Duration(hours * float64(time.Hour))
		ls, err := s.st.LinksTo(r.Context(), q.set.Name, q.selID, store.Window{From: q.at.Add(-span), To: q.at}, 2000)
		if err != nil {
			return err
		}
		for _, l := range ls {
			if q.known && l.Available.After(q.at) {
				continue
			}
			out.Items = append(out.Items, dot{l.ID, l.Feed, l.Collected, l.Available})
		}
	default:
		return badRequest("sel must name a track or a true object")
	}
	return reply(w, out)
}
