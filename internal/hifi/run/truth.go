package run

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/selfreport"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// StateRow is one true state in truth/states. Type is the domain it is in.
type StateRow struct {
	Object  string  `parquet:"object,dict"`
	Kind    string  `parquet:"type,dict"`
	T       int64   `parquet:"t,timestamp(millisecond),delta"`
	Lon     float64 `parquet:"lon"`
	Lat     float64 `parquet:"lat"`
	Alt     float32 `parquet:"alt"`
	VE      float32 `parquet:"ve"`
	VN      float32 `parquet:"vn"`
	VU      float32 `parquet:"vu"`
	Heading float32 `parquet:"heading_deg"`
	Pitch   float32 `parquet:"pitch_deg"`
	Roll    float32 `parquet:"roll_deg"`
	Class   string  `parquet:"class,dict"`
	Phase   string  `parquet:"phase,dict"`
	Site    string  `parquet:"site,dict"`
}

// LinkRow says which entity a file in the feeds came from: one row for each
// entity, or one with no entity for a false alarm.
type LinkRow struct {
	ID        string `parquet:"id"`
	Feed      string `parquet:"feed,dict"`
	Entity    string `parquet:"entity,dict"`
	Note      string `parquet:"note,dict"`
	Collected int64  `parquet:"collected,timestamp(millisecond)"`
	Available int64  `parquet:"available,timestamp(millisecond)"`
}

// Entry describes one entity in truth/entities.json.
type Entry struct {
	ID       string  `json:"id"`
	Class    string  `json:"class"`
	Title    string  `json:"title"`
	Kind     string  `json:"kind"`
	Persona  string  `json:"persona"`
	Name     string  `json:"name"`
	Callsign string  `json:"callsign"`
	Address  string  `json:"address"`
	Length   float64 `json:"length_m"`
	Width    float64 `json:"width_m"`
	Height   float64 `json:"height_m"`
	// Reports is how it reports itself, such as "sometimes AIS" or "never".
	Reports string `json:"self_reports"`
}

func catalogue(seed uint64, w *world.World) []Entry {
	var out []Entry
	for _, e := range w.Entities() {
		out = append(out, Entry{e.ID, e.Class.ID, e.Class.Title, e.Class.Kind.String(), string(e.Persona), e.Name, e.Callsign, e.Address, e.Length, e.Width, e.Height, selfreport.PolicyOf(seed, &e).String()})
	}
	return out
}

// truth writes what really happened in files of up to an hour of simulated or
// a minute of real time, named after their last moment.
type truth struct {
	store *objstore.Store
	run   string
	saved time.Time // everything up to here is in S3 already
	wall  time.Time
	st    []StateRow
	ln    []LinkRow
}

func newTruth(s *objstore.Store, run string) *truth {
	return &truth{store: s, run: run, wall: time.Now()}
}

type progress struct {
	Until time.Time `json:"until"`
}

func (t *truth) resume(ctx context.Context) error {
	b, err := t.store.Get(ctx, t.run+"/truth/progress.json")
	if objstore.IsMissing(err) {
		return nil
	}
	var p progress
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	t.saved = p.Until
	return err
}

func (t *truth) states(w *world.World) {
	now := w.Now()
	if !now.After(t.saved) && !t.saved.IsZero() {
		return
	}
	es, sites := w.Entities(), w.Sites()
	for i, s := range w.States() {
		if s.Away() {
			continue // outside the region, where it is not simulated
		}
		site := ""
		if s.Site >= 0 {
			site = sites[s.Site].ID
		}
		t.st = append(t.st, StateRow{es[i].ID, s.Domain.String(), now.UnixMilli(), s.Lon, s.Lat, float32(s.Alt), float32(s.VE), float32(s.VN), float32(s.VU),
			float32(math.Mod(s.Heading/geo.Deg+720, 360)), float32(s.Pitch / geo.Deg), float32(s.Roll / geo.Deg), es[i].Class.ID, s.Phase, site})
	}
}

// links is called for files made in the second that starts now: they are saved
// by the next save, whose moment is later.
func (t *truth) links(it hifi.Item) {
	h := it.Header
	add := func(e string) {
		t.ln = append(t.ln, LinkRow{h.ID, h.Feed, e, it.Note, h.Collected.UnixMilli(), h.Available.UnixMilli()})
	}
	for _, e := range it.Entities {
		add(e)
	}
	if len(it.Entities) == 0 {
		add("")
	}
}

func (t *truth) save(ctx context.Context, now time.Time, last bool) error {
	if !last && now.Unix()%3600 != 0 && (time.Since(t.wall) < time.Minute || now.Unix()%60 != 0) {
		return nil
	}
	t.wall = time.Now()
	if !now.After(t.saved) && !t.saved.IsZero() {
		t.st, t.ln = nil, nil // saved before the run was stopped
		return nil
	}
	name := now.UTC().Format("20060102T150405") + ".parquet"
	states, links := objstore.NewFile[StateRow](), objstore.NewFile[LinkRow]()
	for _, err := range []error{states.Write(t.st), links.Write(t.ln), states.Save(ctx, t.store, t.run+"/truth/states/"+name), links.Save(ctx, t.store, t.run+"/truth/links/"+name)} {
		if err != nil {
			return fmt.Errorf("writing the truth: %w", err)
		}
	}
	t.st, t.ln, t.saved = nil, nil, now
	return putJSON(ctx, t.store, t.run+"/truth/progress.json", progress{now})
}
