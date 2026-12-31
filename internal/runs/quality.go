package runs

import (
	"context"
	"encoding/json"
	"errors"
	"hash/maphash"
	"log/slog"
	"math"
	"path"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

const (
	// checks is the folder of a run where the fusion writes, with what its
	// consistency checks found, whatever tracks the map shows.
	checks = "fusion"
	// trustStep is how often in simulated time what was said about sources and
	// offsets is kept, to show what was known at a selected time.
	trustStep = 15 * time.Minute
)

var seed = maphash.MakeSeed()

// quality follows the findings and the trust of one run.
type quality struct {
	f    *follower
	w    *feed.Watcher
	mark string    // the newest minute folder of the findings that are stored
	told time.Time // when the trust was last written, in simulated time
	read map[string]uint64
	seen time.Time // when the findings were last looked at for a new start
	// before is the trust that was stored when the run was taken up, until the
	// file that is there now has been held against it.
	before *feed.TrustFile
}

// watchQuality stores what the consistency checks of a run found and how far
// they trust (fusion/consistency/ and fusion/trust.json), and what the
// simulator really did wrong (truth/lies.json and truth/offsets.json). There is
// little of it, so all is read again whenever a run is followed. Only what was
// said about sources and offsets at earlier times is kept, since each new trust
// file takes the place of the one before.
func (f *follower) watchQuality(ctx context.Context) error {
	q := &quality{f: f}
	if err := f.persist(ctx, func() error { return q.takeUp(ctx) }); err != nil {
		return err
	}
	for {
		more, err := q.look(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.Warn("reading the data quality of a run", "run", f.prefix, "err", err)
		}
		if more && err == nil {
			continue
		}
		every := 2 * time.Second
		if f.clock().State == "done" {
			every = 5 * time.Second
		}
		if err := pause(ctx, every); err != nil {
			return err
		}
	}
}

// takeUp starts to read the quality of a run.
func (q *quality) takeUp(ctx context.Context) error {
	docs, err := q.f.st.Docs(ctx, q.f.name, store.DocTrust)
	if err != nil {
		return err
	}
	var before *feed.TrustFile
	if len(docs) == 1 {
		before = &feed.TrustFile{}
		if err := json.Unmarshal(docs[0].Body, before); err != nil {
			before = &feed.TrustFile{}
		}
	}
	if err := q.restart(ctx); err != nil {
		return err
	}
	q.before = before
	return nil
}

// restart forgets what was read, to read it again.
func (q *quality) restart(ctx context.Context) error {
	if err := q.f.st.ClearQuality(ctx, q.f.name); err != nil {
		return err
	}
	q.w = feed.NewWatcher(q.f.obj, q.f.prefix+"/"+checks, []string{"consistency"}, time.Time{})
	q.mark, q.told, q.read, q.seen, q.before = "", time.Time{}, map[string]uint64{}, time.Now(), nil
	q.changed()
	return nil
}

// again forgets all of it: the check was run again from the start, so that what
// it said before no longer holds.
func (q *quality) again(ctx context.Context) error {
	if err := q.f.st.ClearTrust(ctx, q.f.name); err != nil {
		return err
	}
	return q.restart(ctx)
}

// forget drops the trust that was stored, which the files do not bear out.
func (q *quality) forget(ctx context.Context) error {
	q.before = nil
	q.changed()
	return q.f.st.ClearTrust(ctx, q.f.name)
}

// continues reports whether a trust file goes on from one that was stored: it is
// no older, and says the same of the moments that both cover.
func continues(old, now *feed.TrustFile) bool {
	if now.Updated.Before(old.Updated) {
		return false
	}
	type moment struct {
		t           int64
		feed, claim string
	}
	said := map[moment]float64{}
	for _, h := range old.History {
		said[moment{h.T.UnixNano(), h.Feed, h.Claim}] = h.Trust
	}
	for _, h := range now.History {
		if v, ok := said[moment{h.T.UnixNano(), h.Feed, h.Claim}]; ok && math.Abs(v-h.Trust) > 1e-9 {
			return false
		}
	}
	return true
}

func (q *quality) changed() {
	q.f.mu.Lock()
	q.f.quality++
	q.f.mu.Unlock()
}

// look reads what is new, and tells whether there is more.
func (q *quality) look(ctx context.Context) (more bool, err error) {
	files, more, err := q.w.Poll(ctx)
	if err != nil {
		return false, err
	}
	if len(files) > 0 {
		got, err := read(ctx, q.f, files, func(ctx context.Context, o feed.File) (*feed.Finding, error) {
			b, err := q.f.obj.Get(ctx, o.Key)
			if err != nil {
				return nil, err
			}
			return decodeFinding(b)
		})
		if err != nil {
			return false, err
		}
		var fs []feed.Finding
		for _, x := range got {
			if x != nil {
				fs = append(fs, *x)
			}
		}
		if err := q.f.persist(ctx, func() error { return q.f.st.SaveFindings(ctx, q.f.name, fs) }); err != nil {
			return false, err
		}
		q.mark, q.seen = minute(files[len(files)-1].Available), time.Now()
		q.changed()
	}
	if more {
		return true, nil
	}
	for _, x := range []struct {
		key  string
		load func(ctx context.Context, b []byte) error
	}{
		{checks + "/trust.json", q.trust},
		{"truth/lies.json", whole[feed.Lie](q, store.DocLies)},
		{"truth/offsets.json", whole[feed.SensorOffset](q, store.DocOffsets)},
	} {
		b, err := q.f.obj.Get(ctx, q.f.prefix+"/"+x.key)
		if objstore.IsMissing(err) {
			if x.key == checks+"/trust.json" && q.before != nil {
				if err := q.forget(ctx); err != nil {
					return false, err
				}
			}
			continue
		}
		if err != nil {
			return false, err
		}
		sum := maphash.Bytes(seed, b)
		if q.read[x.key] == sum {
			continue
		}
		var bad *broken
		if err := x.load(ctx, b); errors.As(err, &bad) {
			slog.Warn("left out a file", "key", q.f.prefix+"/"+x.key, "err", err)
		} else if err != nil {
			return false, err
		}
		q.read[x.key] = sum
		q.changed()
	}
	// A check that was run again from the start writes over minutes that are
	// done with: notice that, and read it all again.
	if q.mark != "" && time.Since(q.seen) > 10*time.Second {
		q.seen = time.Now()
		if over, err := q.over(ctx); err != nil {
			return false, err
		} else if over {
			slog.Info("the findings of a run were removed", "run", q.f.prefix)
			return true, q.again(ctx)
		}
	}
	return false, nil
}

// over reports whether the newest findings that were read are not there any more.
func (q *quality) over(ctx context.Context) (bool, error) {
	root := q.f.prefix + "/" + checks + "/consistency/"
	days, err := q.f.obj.Folders(ctx, root)
	if err != nil || len(days) == 0 {
		return err == nil, err
	}
	day := path.Base(days[len(days)-1])
	minutes, err := q.f.obj.Folders(ctx, days[len(days)-1])
	if err != nil || len(minutes) == 0 {
		return err == nil, err
	}
	return day+"/"+path.Base(minutes[len(minutes)-1]) < q.mark, nil
}

func decodeFinding(b []byte) (*feed.Finding, error) {
	v := &feed.Finding{}
	if err := json.Unmarshal(b, v); err != nil {
		return nil, &broken{err}
	}
	if v.ID == "" || v.Kind == "" || v.Issued.IsZero() {
		return nil, &broken{errors.New("a finding needs an id, a kind and the time it was issued")}
	}
	if math.IsNaN(v.Lon) || math.IsNaN(v.Lat) || math.Abs(v.Lat) > 90 || math.Abs(v.Lon) > 360 {
		return nil, &broken{errors.New("it has no valid place")}
	}
	return v, nil
}

// trust keeps the newest trust file, and beside it what it says of sources and
// offsets for each step of simulated time.
func (q *quality) trust(ctx context.Context, b []byte) error {
	var t feed.TrustFile
	if err := json.Unmarshal(b, &t); err != nil {
		return &broken{err}
	}
	if t.Updated.Before(q.told) { // the check was started over
		if err := q.again(ctx); err != nil {
			return err
		}
	} else if q.before != nil && !continues(q.before, &t) {
		if err := q.forget(ctx); err != nil {
			return err
		}
	}
	q.told, q.before = t.Updated, nil
	if err := q.f.st.SaveDocs(ctx, q.f.name, store.DocTrust, []store.Doc{{ID: "latest", Body: b}}); err != nil {
		return err
	}
	if t.Updated.IsZero() {
		return nil
	}
	t.History, t.SourceHistory = nil, nil // the newest file has it all
	old, err := json.Marshal(t)
	if err != nil {
		return err
	}
	id := t.Updated.UTC().Truncate(trustStep).Format(store.TrustID)
	return q.f.st.SaveDocs(ctx, q.f.name, store.DocTrustAt, []store.Doc{{ID: id, Body: old}})
}

// whole keeps a list of the truth as it is.
func whole[T any](q *quality, kind string) func(ctx context.Context, b []byte) error {
	return func(ctx context.Context, b []byte) error {
		var list []T
		if err := json.Unmarshal(b, &list); err != nil {
			return &broken{err}
		}
		return q.f.st.SaveDocs(ctx, q.f.name, kind, []store.Doc{{ID: "all", Body: b}})
	}
}
