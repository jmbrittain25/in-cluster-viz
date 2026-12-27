// Package lab makes and replays recordings of the simulator in one compact file,
// to develop and measure the fusion without S3 in between. The files that the
// fusion sees are the same; the truth beside them is for scoring and for
// training only.
package lab

import (
	"bufio"
	"cmp"
	"context"
	"encoding/gob"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// Item is one file of any measurement feed but the raw images, in order of delivery. One of
// the pointers is set.
type Item struct {
	Detection  *feed.Detection
	Signal     *feed.Signal
	Classified *feed.Classified
	Report     *feed.Report
	Entities   []string // the truth: who it came from
	Note       string
}

func (it *Item) Header() *feed.Header {
	switch {
	case it.Detection != nil:
		return &it.Detection.Header
	case it.Signal != nil:
		return &it.Signal.Header
	case it.Classified != nil:
		return &it.Classified.Header
	}
	return &it.Report.Header
}

// Value is the decoded file, as feed.Decode gives it.
func (it *Item) Value() any {
	switch {
	case it.Detection != nil:
		return it.Detection
	case it.Signal != nil:
		return it.Signal
	case it.Classified != nil:
		return it.Classified
	}
	return it.Report
}

// Being is one true entity.
type Being struct {
	ID, Class, Persona, Address string
	Length, Width, Height       float64
	// States are one a minute from the start on.
	States []State
}

type State struct {
	Lon, Lat   float64
	Alt        float32
	VE, VN, VU float32
	Domain     uint8
}

// Recording is one simulated run.
type Recording struct {
	Start, End time.Time
	Items      []Item
	Beings     map[string]*Being
}

type head struct {
	Start, End time.Time
	Items      int
}

// Record simulates and keeps everything that is delivered before the end. say,
// if not nil, hears of the progress.
func Record(ctx context.Context, cfg run.Config, say func(now time.Time, items int)) (*Recording, error) {
	cfg.World.Seed, cfg.World.Start = cfg.Seed, cfg.Start
	w, err := world.New(cfg.World)
	if err != nil {
		return nil, err
	}
	end := cfg.Start.Add(cfg.Duration)
	systems, err := run.Systems(hifi.Env{Seed: cfg.Seed, Start: cfg.Start, End: end, World: w}, cfg)
	if err != nil {
		return nil, err
	}
	var sats []*space.Satellite
	for _, s := range systems {
		sats = append(sats, s.Satellites()...)
	}
	rec := &Recording{Start: cfg.Start, End: end, Beings: map[string]*Being{}}
	order := make([]*Being, len(w.Entities()))
	for i, e := range w.Entities() {
		order[i] = &Being{ID: e.ID, Class: e.Class.ID, Persona: string(e.Persona), Address: e.Address, Length: e.Length, Width: e.Width, Height: e.Height}
		rec.Beings[e.ID] = order[i]
	}
	for now := cfg.Start; now.Before(end); now = now.Add(time.Second) {
		since := now.Sub(cfg.Start)
		if since%space.OrbitEvery == 0 {
			for _, s := range sats {
				if err := s.Renew(now); err != nil {
					return nil, err
				}
			}
		}
		if since%time.Minute == 0 {
			for i, s := range w.States() {
				order[i].States = append(order[i].States, State{s.Lon, s.Lat, float32(s.Alt), float32(s.VE), float32(s.VN), float32(s.VU), uint8(s.Domain)})
			}
		}
		if say != nil && since%(10*time.Minute) == 0 {
			say(now, len(rec.Items))
		}
		found := make([][]Item, len(systems))
		g, gctx := errgroup.WithContext(ctx)
		for i, s := range systems {
			g.Go(func() error {
				var bad error
				err := s.Step(gctx, func(it hifi.Item) {
					if it.Header.Feed == feed.Imagery || it.Header.Feed == feed.Tasks || !it.Header.Available.Before(end) {
						return
					}
					o, err := decode(it)
					bad = errors.Join(bad, err)
					found[i] = append(found[i], o)
				})
				return errors.Join(err, bad)
			})
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}
		for _, f := range found {
			rec.Items = append(rec.Items, f...)
		}
		w.Step()
	}
	slices.SortStableFunc(rec.Items, func(a, b Item) int {
		x, y := a.Header(), b.Header()
		return cmp.Or(x.Available.Compare(y.Available), strings.Compare(x.ID, y.ID))
	})
	return rec, nil
}

func decode(it hifi.Item) (Item, error) {
	o := Item{Entities: it.Entities, Note: it.Note}
	b, err := it.Data()
	if err != nil {
		return o, err
	}
	v, err := feed.Decode(it.Header.Feed, b)
	switch v := v.(type) {
	case *feed.Detection:
		v.HRR.Profile = append(make([]float32, 0, len(v.HRR.Profile)), v.HRR.Profile...) // without room to grow
		o.Detection = v
	case *feed.Signal:
		o.Signal = v
	case *feed.Classified:
		o.Classified = v
	case *feed.Report:
		o.Report = v
	}
	return o, err
}

// Save writes a recording to a file.
func (r *Recording) Save(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	z, err := zstd.NewWriter(f, zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		return err
	}
	g := gob.NewEncoder(z)
	err = errors.Join(g.Encode(head{r.Start, r.End, len(r.Items)}), g.Encode(r.Beings))
	for i := range r.Items {
		if err == nil {
			err = g.Encode(&r.Items[i])
		}
	}
	return errors.Join(err, z.Close(), f.Close())
}

// Box is an area by west, south, east and north.
type Box [4]float64

func (b *Box) holds(it *Item) bool {
	var p feed.Position
	switch {
	case it.Detection != nil:
		p = it.Detection.Position
	case it.Classified != nil:
		p = it.Classified.Position
	case it.Report != nil:
		p = it.Report.Position
	default:
		return false // signals often have no place
	}
	return p.Lon >= b[0] && p.Lon < b[2] && p.Lat >= b[1] && p.Lat < b[3]
}

// Load reads a recording, or only its first part if part is not zero.
func Load(path string, part time.Duration) (*Recording, error) { return LoadBox(path, part, nil) }

// LoadBox keeps only what was measured in a box, if it is not nil, so that long
// recordings fit into memory. Signals are left out then.
func LoadBox(path string, part time.Duration, box *Box) (*Recording, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := zstd.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	g := gob.NewDecoder(io.Reader(z))
	var h head
	r := &Recording{}
	if err := errors.Join(g.Decode(&h), g.Decode(&r.Beings)); err != nil {
		return nil, err
	}
	r.Start, r.End = h.Start, h.End
	if part > 0 && h.Start.Add(part).Before(h.End) {
		r.End = h.Start.Add(part)
	}
	for range h.Items {
		var it Item
		if err := g.Decode(&it); err != nil {
			return nil, err
		}
		if !it.Header().Available.Before(r.End) && r.End.Before(h.End) {
			break
		}
		if box == nil || box.holds(&it) {
			r.Items = append(r.Items, it)
		}
	}
	return r, nil
}
