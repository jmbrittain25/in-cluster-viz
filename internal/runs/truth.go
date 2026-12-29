package runs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// watchTruth stores what comes in larger pieces: satellites, and what really
// happened. Each file is written once, so its key is enough to know it by.
func (f *follower) watchTruth(ctx context.Context) error {
	done := map[string]bool{}
	if err := f.persist(ctx, func() (err error) { done, err = f.st.LoadedFiles(ctx, f.name); return }); err != nil {
		return err
	}
	jobs := []struct {
		folder string
		load   func(ctx context.Context, key string) error
	}{
		{"in/sensors/", f.sensors}, {"in/orbits/", f.orbits}, {"truth/entities.json", f.docs("entity")}, {"truth/sites.json", f.docs("site")},
		{"truth/links/", f.links}, {"truth/states/", f.states},
	}
	for {
		over := f.clock().State == "done"
		quiet := true
		for _, j := range jobs {
			files, err := f.obj.List(ctx, f.prefix+"/"+j.folder)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				slog.Warn("looking for the truth of a run", "run", f.prefix, "err", err)
				quiet = false
				continue
			}
			for _, o := range files {
				if done[o.Key] {
					continue
				}
				quiet = false
				err := j.load(ctx, o.Key)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				var bad *broken
				if err != nil && !errors.As(err, &bad) {
					slog.Warn("reading a file of a run; it will be tried again", "key", o.Key, "err", err)
					break // keep the order
				}
				if err != nil {
					slog.Warn("left out a file", "key", o.Key, "err", err)
				}
				if err := f.st.MarkLoaded(ctx, f.name, o); err != nil {
					slog.Warn("saving what was read", "err", err)
				}
				done[o.Key] = true
				f.mu.Lock()
				f.dirty = true
				f.mu.Unlock()
			}
		}
		every := 2 * time.Second
		if over && quiet {
			every = 15 * time.Second
		}
		if err := pause(ctx, every); err != nil {
			return err
		}
	}
}

func (f *follower) sensors(ctx context.Context, key string) error {
	b, err := f.obj.Get(ctx, key)
	if err != nil {
		return err
	}
	var in []wire.Sensor
	if err := json.Unmarshal(b, &in); err != nil {
		return &broken{err}
	}
	return f.st.SaveSensors(ctx, f.name, in, false)
}

func (f *follower) orbits(ctx context.Context, key string) error {
	b, err := f.obj.Get(ctx, key)
	if err != nil {
		return err
	}
	omms, err := orbit.Parse(b)
	if err != nil {
		return &broken{err}
	}
	var out []store.Orbit
	for _, o := range omms {
		if e, err := orbit.FromOMM(o, time.Time{}); err == nil {
			out = append(out, store.Orbit{Sat: e.Sat, OMM: e.JSON(), Epoch: e.Epoch, Received: e.Epoch})
		}
	}
	return f.st.SaveOrbits(ctx, f.name, out)
}

func (f *follower) docs(kind string) func(ctx context.Context, key string) error {
	return func(ctx context.Context, key string) error {
		b, err := f.obj.Get(ctx, key)
		if err != nil {
			return err
		}
		var in []json.RawMessage
		if err := json.Unmarshal(b, &in); err != nil {
			return &broken{err}
		}
		out := make([]store.Doc, len(in))
		for i, d := range in {
			var id struct{ ID string }
			if err := json.Unmarshal(d, &id); err != nil {
				return &broken{err}
			}
			out[i] = store.Doc{ID: id.ID, Body: d}
		}
		return f.st.SaveDocs(ctx, f.name, kind, out)
	}
}

func rows[T any](ctx context.Context, obj *objstore.Store, key string) ([]T, error) {
	b, err := obj.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	out, err := parquet.Read[T](bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, &broken{err}
	}
	return out, nil
}

func (f *follower) links(ctx context.Context, key string) error {
	in, err := rows[run.LinkRow](ctx, f.obj, key)
	if err != nil {
		return err
	}
	out := make([]store.ItemLink, len(in))
	for i, l := range in {
		out[i] = store.ItemLink{ID: l.ID, Entity: l.Entity, Feed: l.Feed, Note: l.Note, Collected: time.UnixMilli(l.Collected), Available: time.UnixMilli(l.Available)}
	}
	return f.st.SaveLinks(ctx, f.name, out)
}

func (f *follower) states(ctx context.Context, key string) error {
	in, err := rows[run.StateRow](ctx, f.obj, key)
	if err != nil {
		return err
	}
	out := make([]store.RunState, len(in))
	for i, s := range in {
		out[i] = store.RunState{Truth: wire.Truth{Object: s.Object, Kind: wire.ParseKind(s.Kind), T: s.T, Lon: s.Lon, Lat: s.Lat, Alt: s.Alt, VE: s.VE, VN: s.VN, VU: s.VU},
			Heading: s.Heading, Phase: s.Phase, Site: s.Site}
	}
	if err := f.st.SaveRunStates(ctx, f.name, out); err != nil {
		return err
	}
	until, err := time.Parse("20060102T150405", strings.TrimSuffix(path.Base(key), ".parquet"))
	if err != nil {
		return &broken{fmt.Errorf("its name is not a time: %w", err)}
	}
	f.truth.Store(max(f.truth.Load(), until.UnixMilli()))
	return nil
}
