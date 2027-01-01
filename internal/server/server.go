// Package server is the viz tool's web service: map tiles, overlay images,
// lookups and dataset management. It keeps no state that matters, so any number
// of copies can run side by side.
package server

import (
	"cmp"
	"context"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	"github.com/jmbrittain25/in-cluster-viz/internal/basemap"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/memory"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

//go:embed web
var web embed.FS

const (
	tileSize = 512
	// MaxEllipses is how many measurement ellipses one view may show. Beyond
	// this they would cover each other.
	MaxEllipses = 10_000
	maxTrail    = 6 * time.Hour // for paths that are not selected
)

var (
	errNotFound = errors.New("no such dataset")
	errNoItem   = errors.New("no such measurement in this run")
	errGone     = errors.New("the file is no longer in S3")
)

type badRequest string

func (e badRequest) Error() string { return string(e) }

type Server struct {
	d       *data
	st      *store.Store
	obj     *objstore.Store
	tiles   *cache
	files   *cache // raw images and what was made from them
	batch   *batcher
	draw    gate                // limits concurrent drawing to the cores there are
	gather  gate                // limits how many pictures hold their data at once
	paper   *semaphore.Weighted // bytes that pictures being drawn may take together
	most    int64               // all of paper
	loading atomic.Pointer[string]
	base    context.Context
	// RunStale is how long a track of a run counts after its last report.
	RunStale time.Duration
	After    func(ctx context.Context, dataset string) error // runs once a dataset has loaded
}

func New(ctx context.Context, st *store.Store, obj *objstore.Store, stale time.Duration) *Server {
	// Pictures wait for the database, so more of them than there are cores can
	// gather data together. Each needs up to 60 MB or so until it is drawn.
	cores := runtime.GOMAXPROCS(0)
	gather := gate(make(chan struct{}, max(cores, min(4*cores, memory.Share(4<<30)>>25))))
	paper := int64(memory.Share(1 << 30))
	return &Server{
		RunStale: stale, files: newCache(memory.Share(384 << 20)),
		d:     &data{st: st, stale: stale, plans: map[string]*plan{}, cache: newCache(memory.Share(512 << 20))},
		batch: &batcher{st: st, base: ctx, gather: gather, open: map[string]*batch{}},
		st:    st, obj: obj, tiles: newCache(memory.Share(256 << 20)), draw: make(gate, cores), gather: gather, base: ctx,
		paper: semaphore.NewWeighted(paper), most: paper,
	}
}

func (s *Server) Handler() http.Handler {
	s.d.runStale = s.RunStale
	mux := http.NewServeMux()
	root, _ := fs.Sub(web, "web")
	files := http.FileServerFS(root)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", s.handle(func(w http.ResponseWriter, r *http.Request) error { return s.st.Conn.Ping(r.Context()) }))
	mux.HandleFunc("GET /tiles/base/{z}/{x}/{y}", s.handle(s.baseTile))
	mux.HandleFunc("GET /tiles/meas/{ds}/{z}/{x}/{y}", s.handle(s.measTile))
	mux.HandleFunc("GET /api/tiles/{ds}", s.handle(s.measTiles))
	mux.HandleFunc("GET /api/overlay/{ds}", s.handle(s.overlay))
	mux.HandleFunc("GET /api/summary/{ds}", s.handle(s.summary))
	mux.HandleFunc("GET /api/pick/{ds}", s.handle(s.pick))
	mux.HandleFunc("GET /api/entity/{ds}", s.handle(s.entity))
	mux.HandleFunc("GET /api/search/{ds}", s.handle(s.search))
	mux.HandleFunc("GET /api/tasks/{ds}", s.handle(s.tasks))
	mux.HandleFunc("GET /api/histogram/{ds}", s.handle(s.histogram))
	mux.HandleFunc("GET /api/scores/{ds}", s.handle(s.scores))
	mux.HandleFunc("GET /api/worst/{ds}", s.handle(s.worst))
	mux.HandleFunc("GET /api/runs/{ds}", s.handle(s.clock))
	mux.HandleFunc("POST /api/runs/{ds}/control", s.handle(s.control))
	mux.HandleFunc("GET /api/feeds/{ds}", s.handle(s.feeds))
	mux.HandleFunc("GET /api/history/{ds}", s.handle(s.history))
	mux.HandleFunc("GET /api/trust/{ds}", s.handle(s.trust))
	mux.HandleFunc("GET /api/fused/{ds}", s.handle(s.fused))
	mux.HandleFunc("GET /api/item/{ds}/{id}", s.handle(s.item))
	mux.HandleFunc("GET /api/item/{ds}/{id}/raw", s.handle(s.raw))
	mux.HandleFunc("GET /api/item/{ds}/{id}/picture", s.handle(s.picture))
	mux.HandleFunc("GET /api/item/{ds}/{id}/boxes", s.handle(s.boxes))
	mux.HandleFunc("GET /api/datasets", s.handle(s.listDatasets))
	mux.HandleFunc("POST /api/datasets", s.handle(s.loadDataset))
	mux.HandleFunc("DELETE /api/datasets/{ds}", s.handle(s.deleteDataset))
	mux.HandleFunc("GET /api/recordings", s.handle(s.recordings))
	// Other web sites must not be able to load or delete datasets.
	safe := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; frame-ancestors 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		safe.ServeHTTP(w, r)
	})
}

func (s *Server) handle(f func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		err := f(w, r)
		if err == nil || r.Context().Err() != nil {
			return // done, or the browser has moved on
		}
		var bad badRequest
		code := 500
		switch {
		case errors.As(err, &bad):
			code = 400
		case errors.Is(err, errNotFound), errors.Is(err, errNoItem), errors.Is(err, errGone):
			code = 404
		default:
			slog.Error("request failed", "path", r.URL.Path, "query", r.URL.RawQuery, "err", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		msg := err.Error()
		if code == 500 {
			msg = "The server could not answer. Its log has the details."
		}
		json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
}

func reply(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	return json.NewEncoder(w).Encode(v)
}

func sendPNG(w http.ResponseWriter, b []byte, cache string) error {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
	return nil
}

// drawing runs f, which draws a picture of so many pixels, once there is memory
// for it and a free core, unless the browser gives up first.
func (s *Server) drawing(ctx context.Context, pixels int, f func()) error {
	need := min(int64(pixels)*raster.BytesPerPixel, s.most)
	if err := s.paper.Acquire(ctx, need); err != nil {
		return err
	}
	defer s.paper.Release(need)
	if err := s.draw.enter(ctx); err != nil {
		return err
	}
	defer s.draw.leave()
	f()
	return nil
}

// gate lets a number of callers in at a time. The others wait outside, so that
// a crowd makes the service slow rather than use up its memory.
type gate chan struct{}

func (g gate) enter(ctx context.Context) error {
	select {
	case g <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g gate) leave() { <-g }

func tileAt(r *http.Request) (z, x, y int, err error) {
	z, e1 := strconv.Atoi(r.PathValue("z"))
	x, e2 := strconv.Atoi(r.PathValue("x"))
	y, e3 := strconv.Atoi(strings.TrimSuffix(r.PathValue("y"), ".png"))
	if e1 != nil || e2 != nil || e3 != nil || z < 0 || z > 18 || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
		return 0, 0, 0, badRequest("no such tile")
	}
	return
}

// sharp is how many pixels to draw for each one of the page: 2 for screens that
// pack their pixels closer.
func sharp(r *http.Request) int {
	if r.URL.Query().Get("sharp") == "2" {
		return 2
	}
	return 1
}

func (s *Server) baseTile(w http.ResponseWriter, r *http.Request) error {
	z, x, y, err := tileAt(r)
	if err != nil {
		return err
	}
	k := sharp(r)
	key := fmt.Sprintf("base/%d/%d/%d/%d", k, z, x, y)
	if b, ok := s.tiles.get(key); ok {
		return sendPNG(w, b.([]byte), "public, max-age=86400")
	}
	var b []byte
	err = s.drawing(r.Context(), tileSize*tileSize*k*k, func() {
		c := raster.NewSharp(tileSize, tileSize, k)
		size := 1 / float64(int(1)<<z)
		basemap.Draw(c, float64(x)*size, float64(y)*size, size)
		b = c.PNG(false)
	})
	if err != nil {
		return err
	}
	s.tiles.put(key, b, len(b), 0)
	return sendPNG(w, b, "public, max-age=86400")
}

// request is what the time controls, layers and filters ask for.
type request struct {
	set         *store.Dataset
	at          time.Time
	back, ahead time.Duration
	filter      store.Filter
	mode        store.Mode
	layers      map[string]bool
	conf        float64
	selKind     string
	selID       string
	byArrival   bool // items of a run show by when they arrived, not when they were measured
	known       bool // items that had not arrived by the selected time are left out
	fast        bool // time runs so fast that measurements up to a minute late will do
	// focus is an entity of the fusion that the map is about; focusNow shows it
	// as known now instead of as believed at the selected time.
	focus    string
	focusNow bool
}

// window is the look-back span. It starts on a whole minute unless it is short:
// data that old has all but faded, and totals by the minute answer much faster
// than single measurements.
func (q *request) window() store.Window {
	from := q.at.Add(-q.back)
	if q.back >= 5*time.Minute {
		from = from.Truncate(time.Minute)
	}
	return store.Window{From: from, To: q.at}
}

func (s *Server) parse(r *http.Request) (*request, error) {
	set, err := s.d.dataset(r.Context(), r.PathValue("ds"))
	if err != nil {
		return nil, err
	}
	v := r.URL.Query()
	q := &request{set: set, mode: store.ByType, conf: 0.95, layers: map[string]bool{}}
	num := func(name string, def, lo, hi float64) float64 {
		t := v.Get(name)
		if t == "" {
			return def
		}
		f, e := strconv.ParseFloat(t, 64)
		if e != nil || !(f >= lo && f <= hi) {
			err = badRequest(fmt.Sprintf("%s must be a number from %g to %g", name, lo, hi))
		}
		return f
	}
	q.at = time.UnixMilli(int64(num("t", float64(set.To.UnixMilli()), 0, 1e14))).UTC()
	q.back = time.Duration(num("back", 600, 0, 40*86400)) * time.Second
	q.ahead = time.Duration(num("ahead", 0, 0, 10*86400)) * time.Second
	q.conf = num("conf", 0.95, 0.01, 0.9999)
	if m := v.Get("mode"); m != "" {
		q.mode = store.Mode(m)
	}
	switch q.mode {
	case store.ByType, store.ByAge, store.ByCount, store.BySigma, store.ByValue:
	default:
		err = badRequest("unknown mode")
	}
	if k := v.Get("kinds"); k != "" {
		for _, n := range strings.Split(k, ",") {
			q.filter.Kinds = append(q.filter.Kinds, wire.ParseKind(n))
		}
	}
	q.filter.Sensor = v.Get("sensor")
	for _, l := range strings.Split(v.Get("layers"), ",") {
		q.layers[l] = true
	}
	q.byArrival, q.known = v.Get("by") == "arrival", v.Get("known") != "0"
	q.fast = v.Get("fast") == "1"
	q.selKind, q.selID, _ = strings.Cut(v.Get("sel"), ":")
	q.focus, q.focusNow = v.Get("focus"), v.Get("asof") == "now"
	return q, err
}

// fresh reports whether data near the selected time may still be arriving.
func (q *request) fresh() bool {
	if q.set.Growing() {
		// With what was known by a moment in the past, nothing changes any more.
		return !q.at.Before(q.set.To) || !q.known && !q.byArrival
	}
	return q.set.Status == "loading" || (q.set.Status == "live" && time.Since(q.at) < 2*time.Minute)
}

// browsers says for how many seconds a browser may show a picture again.
func (q *request) browsers(seconds int) string {
	if lasting(q.set) > 0 {
		return "no-store"
	}
	return fmt.Sprintf("private, max-age=%d", seconds)
}

func (s *Server) measTile(w http.ResponseWriter, r *http.Request) error {
	z, x, y, err := tileAt(r)
	if err != nil {
		return err
	}
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	b, err := s.tile(r.Context(), q, z, x, y)
	if err != nil {
		return err
	}
	return sendPNG(w, b, q.browsers(300))
}

// measTiles sends all the tiles of a view in one answer, each as soon as it is
// drawn: x, y and the size of the picture as 32-bit numbers, then the picture.
// Browsers open six connections at a time to a server, so one by one the tiles
// of a large screen would come in rounds, each with a query of its own.
func (s *Server) measTiles(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	var at [5]int
	for i, name := range []string{"z", "x0", "x1", "y0", "y1"} {
		if at[i], err = strconv.Atoi(r.URL.Query().Get(name)); err != nil {
			return badRequest(name + " must be a whole number")
		}
	}
	z, x0, x1, y0, y1 := at[0], at[1], at[2], at[3], at[4]
	if z < 0 || z > 18 || x0 < 0 || x1 >= 1<<z || y0 < 0 || y1 >= 1<<z || y0 > y1 {
		return badRequest("no such tiles")
	}
	cols := x1 - x0 + 1
	if cols <= 0 {
		cols += 1 << z // over the date line
	}
	if cols < 1 || cols > 32 || y1-y0 >= 32 || cols*(y1-y0+1) > 128 {
		return badRequest("too many tiles")
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	var mu sync.Mutex
	out := http.NewResponseController(w)
	g, ctx := errgroup.WithContext(r.Context())
	for i := range cols {
		x := (x0 + i) % (1 << z)
		for y := y0; y <= y1; y++ {
			g.Go(func() error {
				b, err := s.tile(ctx, q, z, x, y)
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				var head [12]byte
				for i, v := range []int{x, y, len(b)} {
					binary.BigEndian.PutUint32(head[4*i:], uint32(v))
				}
				if _, err := w.Write(head[:]); err != nil {
					return err
				}
				if _, err := w.Write(b); err != nil {
					return err
				}
				return out.Flush()
			})
		}
	}
	// What went out already cannot be taken back. The page asks for the tiles
	// that are missing one by one, and hears what is wrong there.
	if err := g.Wait(); err != nil && r.Context().Err() == nil {
		slog.Error("request failed", "path", r.URL.Path, "query", r.URL.RawQuery, "err", err)
	}
	return nil
}

// tile is the picture of the measurements in one map tile.
func (s *Server) tile(ctx context.Context, q *request, z, x, y int) ([]byte, error) {
	key := fmt.Sprintf("meas/%s/%d/%d/%d/%d/%d/%s/%v/%s", q.set.Key(), z, x, y, q.at.UnixMilli(), q.back, q.mode, q.filter.Kinds, q.filter.Sensor)
	ttl := lasting(q.set)
	if q.fresh() {
		// Pages snap the live time to the same steps, so a short-lived copy
		// serves everyone who is watching.
		ttl = 5 * time.Second
	}
	size := render.PointSize(z)
	pad := size
	return fetch(ctx, s.tiles, key, func() ([]byte, int, time.Duration, error) {
		var p *store.Pixels
		var err error
		ox, repeat := -pad, 0
		if z == 0 {
			ox, repeat = 0, tileSize
			p, err = s.st.Pixels(ctx, q.set.Name, store.View{Level: 9, Y0: int64(-pad), W: tileSize, H: tileSize + 2*pad}, q.window(), q.filter, q.mode)
		} else {
			p, err = s.batch.pixels(ctx, q.set, z, x, y, pad, q.window(), q.filter, q.mode)
		}
		if err != nil {
			return nil, 0, 0, err
		}
		b := blank
		if len(p.P) > 0 {
			err = s.drawing(ctx, tileSize*tileSize, func() {
				c := raster.New(tileSize, tileSize)
				render.Pixels(c, p, q.mode, size, ox, -pad, repeat, 1)
				b = c.PNG(false)
			})
		}
		return b, len(b), ttl, err
	})
}

var blank = raster.New(tileSize, tileSize).PNG(false)

// view reads the picture area: z is the map zoom, x and y the top-left corner
// in 256-pixel-tile world pixels, w and h the size.
func view(r *http.Request) (store.View, error) {
	v := r.URL.Query()
	z, e1 := strconv.Atoi(v.Get("z"))
	x, e2 := strconv.ParseInt(v.Get("x"), 10, 64)
	y, e3 := strconv.ParseInt(v.Get("y"), 10, 64)
	w, e4 := strconv.Atoi(v.Get("w"))
	h, e5 := strconv.Atoi(v.Get("h"))
	if err := errors.Join(e1, e2, e3, e4, e5); err != nil {
		return store.View{}, badRequest("z, x, y, w and h must be whole numbers")
	}
	const far = 1 << 40
	if z < 0 || z > 19 || w < 1 || h < 1 || w > 8192 || h > 8192 || w*h > 4096*4096 || x < -far || x > far || y < -far || y > far {
		return store.View{}, badRequest("picture area out of range")
	}
	return store.View{Level: uint(z + 8), X0: x, Y0: y, W: w, H: h}, nil
}

// overlay draws tracks, satellites, tasks, truth and ellipses for a view. With
// the "meas" layer it also draws the measurements, at half detail, which is
// what the page shows while the user drags the time slider.
func (s *Server) overlay(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	v, err := view(r)
	if err != nil {
		return err
	}
	key := "overlay" + r.URL.RequestURI() + q.set.Key()
	if !q.fresh() {
		if b, ok := s.tiles.get(key); ok {
			return sendPNG(w, b.([]byte), q.browsers(60))
		}
	}
	if err := s.gather.enter(r.Context()); err != nil {
		return err
	}
	defer s.gather.leave()
	scene := &render.Scene{At: q.at, Back: q.back, Ahead: q.ahead, Scale: geo.Scale2D(q.conf), SelKind: q.selKind, SelID: q.selID,
		Icons: true, Labels: !q.layers["meas"], Footprints: q.layers["footprints"], Paths: q.layers["paths"],
		TrackEllipses: q.layers["ellipses"], Projections: q.layers["projections"]}
	var pix *store.Pixels
	g, ctx := errgroup.WithContext(r.Context())
	g.Go(func() (err error) { return s.fill(ctx, q, v, scene) })
	if q.layers["meas"] {
		half := store.View{Level: v.Level - 1, X0: v.X0 >> 1, Y0: v.Y0 >> 1, W: v.W/2 + 1, H: v.H/2 + 1}
		g.Go(func() (err error) {
			pix, err = s.roughPixels(ctx, q, half)
			return
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	var b []byte
	k := sharp(r)
	if pix != nil || v.W*v.H > 3840*2400 {
		k = 1 // only up for a moment, or too large to draw four times the pixels
	}
	if err := s.drawing(r.Context(), v.W*v.H*k*k, func() {
		c := raster.NewSharp(v.W, v.H, k)
		if pix != nil {
			repeat := 0
			if int64(v.W) > v.World() {
				repeat = int(v.World())
			}
			render.Pixels(c, pix, q.mode, max(2, render.PointSize(int(v.Level)-9)), 0, 0, repeat, 2)
		}
		render.Overlay(c, v, scene)
		b = c.PNG(true)
	}); err != nil {
		return err
	}
	if !q.fresh() {
		s.tiles.put(key, b, len(b), lasting(q.set))
	}
	return sendPNG(w, b, "no-cache")
}

// roughPixels gives the measurements for a picture that is up for a moment
// while time is dragged. With a long look-back, a small move in time changes
// next to nothing: end on a whole minute, which the totals answer without the
// single measurements, and let moves of half a percent share one answer.
func (s *Server) roughPixels(ctx context.Context, q *request, v store.View) (*store.Pixels, error) {
	w := q.window()
	if q.back < time.Hour && !(q.fast && q.back >= 10*time.Minute) {
		return s.st.Pixels(ctx, q.set.Name, v, w, q.filter, q.mode)
	}
	w.To = w.To.Truncate(max(time.Minute, (q.back / 200).Truncate(time.Minute)))
	w.From = w.To.Add(-q.back)
	key := fmt.Sprint("rough", q.set.Key(), v, w.To.Unix(), q.back, q.filter, q.mode)
	return fetch(ctx, s.d.cache, key, func() (*store.Pixels, int, time.Duration, error) {
		p, err := s.st.Pixels(ctx, q.set.Name, v, w, q.filter, q.mode)
		if err != nil {
			return nil, 0, 0, err
		}
		return p, 5 * cap(p.P), time.Minute, nil
	})
}

// fill gathers what a scene needs, asking for its parts at the same time.
func (s *Server) fill(ctx context.Context, q *request, v store.View, sc *render.Scene) error {
	p, err := s.d.plan(ctx, q.set)
	if err != nil {
		return err
	}
	if q.layers["tasks"] || q.selKind == "task" {
		for _, t := range p.tasksAt(q.at, q.back, q.ahead, q.layers["actual"]) {
			if q.layers["tasks"] || t.ID == q.selID {
				sc.Tasks = append(sc.Tasks, t)
			}
		}
	}
	switch {
	case q.layers["satellites"] || q.layers["footprints"] || q.layers["paths"]:
		sc.Satellites = p.sats
	case q.selKind == "satellite" && p.satsBy[q.selID] != nil:
		sc.Satellites = append(sc.Satellites, p.satsBy[q.selID])
	}
	all := ctx // the group ends its own context when it is done
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	if q.set.Run {
		g.Go(func() error { return s.fillItems(ctx, q, v, sc) })
		if q.layers["truth"] {
			g.Go(func() error {
				a, err := s.about(ctx, q.set)
				if err == nil {
					sc.Sites = a.list
				}
				return err
			})
		}
	}
	wantTrack := func(k wire.Kind) bool {
		if len(q.filter.Kinds) == 0 {
			return true
		}
		for _, x := range q.filter.Kinds {
			if x == k {
				return true
			}
		}
		return false
	}
	trailStep := func(d time.Duration) time.Duration {
		// Enough points for a smooth line on screen, no more.
		return max(time.Second, d/90)
	}
	back := min(q.back, maxTrail)
	if q.layers["meas"] {
		if back > time.Hour && q.layers["tracks"] && q.layers["trails"] {
			s.d.warm(ctx, q.set, store.Window{From: q.at.Add(-back), To: q.at})
		}
		back = min(back, time.Hour) // the rough picture while time is dragged
	}
	if q.layers["tracks"] || q.selKind == "track" {
		g.Go(func() error {
			all, err := s.d.tracksAt(ctx, q.set, q.at, q.layers["meas"])
			if err != nil {
				return err
			}
			for _, t := range all {
				if t.ID == q.selID && q.selKind == "track" || q.layers["tracks"] && wantTrack(t.Kind) {
					sc.Tracks = append(sc.Tracks, t)
				}
			}
			return nil
		})
	}
	if q.layers["tracks"] && q.layers["trails"] && back > 0 {
		// Nor closer together than an aircraft covers four pixels.
		pixel := 40e6 / float64(v.World())
		step := max(trailStep(back), time.Duration(4*pixel/300*float64(time.Second)))
		g.Go(func() (err error) {
			sc.Trails, err = s.d.trails(ctx, q.set, store.Window{From: q.at.Add(-back), To: q.at}, q.filter.Kinds, step, v.Box().Grow(trailMargin))
			return
		})
	}
	if q.set.Run && (q.layers["fused"] || q.focus != "") {
		fs := fusedSet(q.set)
		g.Go(func() error {
			all, err := s.d.tracksAt(ctx, fs, q.at, q.layers["meas"])
			for _, t := range all {
				if q.layers["fused"] && wantTrack(t.Kind) || t.ID == q.focus {
					sc.Fused = append(sc.Fused, t)
				}
			}
			return err
		})
		if q.layers["fused"] && q.layers["trails"] && back > 0 {
			pixel := 40e6 / float64(v.World())
			step := max(trailStep(back), time.Duration(4*pixel/300*float64(time.Second)))
			g.Go(func() (err error) {
				sc.FusedTrails, err = s.d.trails(ctx, fs, store.Window{From: q.at.Add(-back), To: q.at}, q.filter.Kinds, step, v.Box().Grow(trailMargin))
				return
			})
		}
	}
	if q.focus != "" {
		g.Go(func() (err error) { sc.Focus, err = s.focus(ctx, q); return })
	}
	var one []store.Trail
	if q.selKind == "track" && q.back > 0 {
		g.Go(func() (err error) {
			one, err = s.st.Trails(ctx, "tracks", q.selID, q.set.Name, q.window(), nil, trailStep(q.back)/4)
			return
		})
	}
	var actual []store.Trail
	if q.layers["actual"] && q.ahead > 0 && (q.layers["tracks"] || q.selKind == "track") {
		g.Go(func() (err error) {
			id := ""
			if !q.layers["tracks"] {
				id = q.selID
			}
			ahead := min(q.ahead, maxTrail)
			actual, err = s.st.Trails(ctx, "tracks", id, q.set.Name, store.Window{From: q.at, To: q.at.Add(ahead)}, q.filter.Kinds, trailStep(ahead))
			return
		})
	}
	if q.layers["truth"] || q.selKind == "truth" {
		g.Go(func() error {
			all, err := s.d.truthAt(ctx, q.set, q.at, q.filter.Kinds)
			for _, o := range all {
				if q.layers["truth"] || o.ID == q.selID {
					if q.set.Run && o.ID == q.selID {
						a, err := s.about(ctx, q.set)
						if err != nil {
							return err
						}
						o.Name = a.entities[o.ID].Name
					}
					sc.Truth = append(sc.Truth, o)
				}
			}
			return err
		})
		if q.back > 0 && q.set.Truth > 0 {
			g.Go(func() (err error) {
				id, w := "", store.Window{From: q.at.Add(-back), To: q.at}
				if !q.layers["truth"] || !q.layers["trails"] {
					id = q.selID
				}
				if id == "" && !q.layers["trails"] {
					return nil
				}
				sc.TruthTrails, err = s.st.Trails(ctx, "truth", id, q.set.Name, w, q.filter.Kinds, trailStep(back))
				return
			})
		}
	}
	if q.selKind == "track" && q.set.Truth > 0 && q.layers["truth"] {
		g.Go(func() error { l, err := s.link(ctx, q); sc.Link = l; return err })
	}
	if q.layers["ellipses"] && q.layers["measurements"] && !q.set.Run {
		g.Go(func() error {
			ms, err := s.st.Measurements(ctx, q.set.Name, v, q.window(), q.filter, MaxEllipses+1, false)
			if len(ms) <= MaxEllipses {
				sc.Ellipses = ms
			}
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	if q.set.Run && (q.layers["warnings"] || q.selKind == "finding") {
		if err := s.warn(all, q, sc); err != nil {
			return err
		}
	}
	if len(one) > 0 {
		keep := sc.Trails[:0]
		for _, t := range sc.Trails {
			if t.ID != q.selID {
				keep = append(keep, t)
			}
		}
		sc.Trails = append(keep, one...)
	}
	sc.Actual = actual
	join(sc)
	// The database answers in any order. Always draw in the same one, or lines
	// that cross would flicker each time a live map is drawn again.
	for _, ts := range [][]store.Trail{sc.Trails, sc.Actual, sc.TruthTrails} {
		slices.SortStableFunc(ts, func(a, b store.Trail) int { return cmp.Compare(a.ID, b.ID) })
	}
	slices.SortStableFunc(sc.Truth, func(a, b render.Object) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(sc.Tracks, func(a, b store.Track) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(sc.Fused, func(a, b store.Track) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(sc.FusedTrails, func(a, b store.Trail) int { return cmp.Compare(a.ID, b.ID) })
	return nil
}

// join carries each trail on from its last report to where the track is now, and
// what really came next starts from there.
func join(sc *render.Scene) {
	at := map[string]*store.Track{}
	for i := range sc.Tracks {
		at[sc.Tracks[i].ID] = &sc.Tracks[i]
	}
	for i := range sc.Trails {
		if t := at[sc.Trails[i].ID]; t != nil {
			r := &sc.Trails[i]
			r.T, r.Lon, r.Lat = append(r.T, sc.At.UnixMilli()), append(r.Lon, t.Lon), append(r.Lat, t.Lat)
		}
	}
	for i := range sc.Actual {
		if t := at[sc.Actual[i].ID]; t != nil {
			r := &sc.Actual[i]
			r.T, r.Lon, r.Lat = slices.Insert(r.T, 0, sc.At.UnixMilli()), slices.Insert(r.Lon, 0, t.Lon), slices.Insert(r.Lat, 0, t.Lat)
		}
	}
	truth := map[string]*render.Object{}
	for i := range sc.Truth {
		truth[sc.Truth[i].ID] = &sc.Truth[i]
	}
	for i := range sc.TruthTrails {
		if t := truth[sc.TruthTrails[i].ID]; t != nil {
			r := &sc.TruthTrails[i]
			r.T, r.Lon, r.Lat = append(r.T, sc.At.UnixMilli()), append(r.Lon, t.Lon), append(r.Lat, t.Lat)
		}
	}
}

func (s *Server) link(ctx context.Context, q *request) (*render.Link, error) {
	m, err := s.st.MatchFor(ctx, q.set.Name, q.selID, "", q.at)
	if m == nil || err != nil {
		return nil, err
	}
	ts, err := s.d.tracksAt(ctx, q.set, q.at, false)
	if err != nil {
		return nil, err
	}
	os, err := s.d.truthAt(ctx, q.set, q.at, nil)
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.ID == m.Track {
			for _, o := range os {
				if o.ID == m.Object {
					return &render.Link{Lon1: t.Lon, Lat1: t.Lat, Lon2: o.Lon, Lat2: o.Lat}, nil
				}
			}
		}
	}
	return nil, nil
}

// summary counts what is in view, so the page can say what it is showing.
func (s *Server) summary(w http.ResponseWriter, r *http.Request) error {
	q, err := s.parse(r)
	if err != nil {
		return err
	}
	v, err := view(r)
	if err != nil {
		return err
	}
	var out struct {
		Measurements uint64 `json:"measurements"`
		Tracks       int    `json:"tracks"`
		Satellites   int    `json:"satellites"`
		Tasks        int    `json:"tasks"`
		Upcoming     int    `json:"upcoming"`
		MaxEllipses  int    `json:"maxEllipses"`
		// For runs: files in view by feed, whether or not they show.
		Feeds map[string]uint64 `json:"feeds,omitempty"`
		// Of feeds with nothing in view: when their newest file so far arrived or
		// was measured, in milliseconds. Images come hours apart.
		Last map[string]int64 `json:"last,omitempty"`
		// For runs that a consistency check has looked at, or, while the truth
		// shows, that hold something false.
		Quality *qualityCount `json:"quality,omitempty"`
	}
	out.MaxEllipses = MaxEllipses
	g, ctx := errgroup.WithContext(r.Context())
	g.Go(func() (err error) {
		if q.set.Run {
			f := q.itemFilter()
			shown := f.Feeds
			f.Feeds = feedNames
			out.Feeds, err = s.st.CountItems(ctx, q.set.Name, v, f)
			for _, n := range shown {
				out.Measurements += out.Feeds[n]
			}
			none := slices.DeleteFunc(slices.Clone(feedNames), func(n string) bool { return out.Feeds[n] > 0 })
			if err == nil && len(none) > 0 {
				out.Last, err = s.st.NewestItems(ctx, q.set.Name, none, q.at, q.byArrival)
			}
			return
		}
		out.Measurements, err = s.st.Count(ctx, q.set.Name, v, q.window(), q.filter)
		return
	})
	g.Go(func() error {
		ts, err := s.d.tracksAt(ctx, q.set, q.at, false)
		for i := range ts {
			if inView(v, ts[i].Lon, ts[i].Lat) && kindWanted(q.filter.Kinds, ts[i].Kind) {
				out.Tracks++
			}
		}
		return err
	})
	if q.set.Run {
		g.Go(func() (err error) {
			out.Quality, err = s.countQuality(ctx, q)
			return
		})
	}
	p, err := s.d.plan(r.Context(), q.set)
	if err != nil {
		return err
	}
	for _, h := range p.sats {
		if e := h.KnownAt(q.at); e != nil {
			if lon, lat, _, err := e.Geodetic(q.at); err == nil && inView(v, lon, lat) {
				out.Satellites++
			}
		}
	}
	for _, t := range p.tasksAt(q.at, 0, q.ahead, q.layers["actual"]) {
		if !taskInView(v, t.Polygon) {
			continue
		}
		if t.Phase == render.Active {
			out.Tasks++
		} else {
			out.Upcoming++
		}
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return reply(w, out)
}

func kindWanted(ks []wire.Kind, k wire.Kind) bool {
	for _, x := range ks {
		if x == k {
			return true
		}
	}
	return len(ks) == 0
}

// taskInView reports whether a task shows: some of its outline crosses the
// view, or the view lies inside it. Longitudes in poly run on past 180 degrees
// instead of jumping, as store.Tasks returns them.
func taskInView(v store.View, poly [][2]float64) bool {
	if len(poly) == 0 {
		return false
	}
	world, w, h := float64(v.World()), float64(v.W), float64(v.H)
	pts := make([][2]float64, len(poly))
	lo, hi := math.Inf(1), math.Inf(-1)
	for i, p := range poly {
		pts[i] = [2]float64{geo.MercX(p[0])*world - float64(v.X0), geo.MercY(p[1])*world - float64(v.Y0)}
		lo, hi = min(lo, pts[i][0]), max(hi, pts[i][0])
	}
	// The map repeats sideways, so try each copy that can reach the view.
	for k := math.Ceil(-hi / world); lo+k*world < w; k++ {
		x := k * world
		for i, b := range pts {
			a := pts[(i+len(pts)-1)%len(pts)]
			if crosses(a[0]+x, a[1], b[0]+x, b[1], w, h) {
				return true
			}
		}
		if inRing(pts, w/2-x, h/2) {
			return true
		}
	}
	return false
}

// crosses reports whether a line touches the box from 0, 0 to w, h.
func crosses(x0, y0, x1, y1, w, h float64) bool {
	from, to := 0.0, 1.0
	for _, e := range [4][2]float64{{x0 - x1, x0}, {x1 - x0, w - x0}, {y0 - y1, y0}, {y1 - y0, h - y0}} {
		switch d, room := e[0], e[1]; {
		case d == 0 && room < 0:
			return false
		case d < 0:
			from = max(from, room/d)
		case d > 0:
			to = min(to, room/d)
		}
	}
	return from <= to
}

func inView(v store.View, lon, lat float64) bool {
	world := float64(v.World())
	x := math.Mod(geo.MercX(lon)*world-float64(v.X0), world)
	if x < 0 {
		x += world
	}
	y := geo.MercY(lat)*world - float64(v.Y0)
	return x < float64(v.W) && y >= 0 && y < float64(v.H)
}
