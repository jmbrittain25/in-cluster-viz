package runs

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// Watch follows every run under a root prefix, such as "runs", until ctx ends.
// The last part of the root may be a pattern, as "runs/night-*", to follow only
// the runs whose names fit it. It shows the tracks in the folder
// <run>/<tracks>/tracks, usually feed.Out.
// Several may run side by side: one works and the others wait to take over.
func Watch(ctx context.Context, st *store.Store, obj *objstore.Store, root, tracks string, stale time.Duration) error {
	root, tracks = strings.Trim(root, "/"), strings.Trim(tracks, "/")
	for said := false; ; said = true {
		release, err := st.Claim(ctx, "watch:"+root)
		if err == nil {
			defer release()
			break
		}
		if !errors.Is(err, store.ErrLoading) && ctx.Err() == nil {
			slog.Warn("starting to watch for runs", "err", err)
		} else if !said {
			slog.Info("another copy is watching for runs already, or was until a moment ago; waiting", "root", root)
		}
		if err := pause(ctx, 3*time.Second); err != nil {
			return err
		}
	}
	slog.Info("watching for runs", "root", root)
	var wg sync.WaitGroup
	defer wg.Wait()
	var mu sync.Mutex
	busy := map[string]bool{}
	for {
		if err := discover(ctx, st, obj, root, tracks, func(prefix, name string, known *store.Run) {
			mu.Lock()
			defer mu.Unlock()
			if busy[prefix] {
				return
			}
			busy[prefix] = true
			wg.Add(1)
			go func() {
				defer wg.Done()
				f := &follower{st: st, obj: obj, prefix: prefix, name: name, tracks: tracks, stale: stale}
				err := f.follow(ctx, known)
				if err != nil && ctx.Err() == nil && !errors.Is(err, errOver) {
					slog.Error("following a run; it will be tried again", "run", prefix, "err", err)
				}
				mu.Lock()
				delete(busy, prefix)
				mu.Unlock()
			}()
		}); err != nil && ctx.Err() == nil {
			slog.Warn("looking for runs", "root", root, "err", err)
		}
		if err := pause(ctx, time.Second); err != nil {
			return err
		}
	}
}

// discover finds the runs in the bucket, and drops the datasets of those that
// were removed from it.
func discover(ctx context.Context, st *store.Store, obj *objstore.Store, root, tracks string, start func(prefix, name string, known *store.Run)) error {
	dir, fits := root, func(string) bool { return true }
	if strings.ContainsAny(path.Base(root), "*?[") {
		pattern := path.Base(root)
		dir = path.Dir(root)
		fits = func(prefix string) bool {
			ok, _ := path.Match(pattern, path.Base(prefix))
			return ok && path.Dir(prefix) == dir
		}
		root = dir
	}
	folders, err := obj.Folders(ctx, dir+"/")
	if err != nil {
		return err
	}
	known, err := st.Runs(ctx)
	if err != nil {
		return err
	}
	sets, err := st.Datasets(ctx)
	if err != nil {
		return err
	}
	others := map[string]bool{store.Live: true} // names that recordings have
	for _, d := range sets {
		if !d.Run {
			others[d.Name] = true
		}
	}
	there := map[string]bool{}
	for _, folder := range folders {
		prefix := strings.TrimSuffix(folder, "/")
		if !fits(prefix) {
			continue
		}
		name := path.Base(prefix)
		if others[name] {
			name += "-run"
		}
		if !store.ValidName(name) {
			continue
		}
		c, err := feed.ReadClock(ctx, obj, prefix)
		if objstore.IsMissing(err) {
			continue // not a run, or one that has yet to begin
		}
		there[name] = true
		if err != nil {
			slog.Warn("reading the clock of a run", "run", prefix, "err", err)
			continue
		}
		r, ok := known[name]
		if ok {
			// One that a person took off the list stays off it until it starts over.
			if gone, err := st.Removed(ctx, name); err != nil {
				return err
			} else if gone {
				if id, err := identity(ctx, obj, prefix, tracks, c); err != nil || id == r.Identity {
					continue
				}
			}
			start(prefix, name, &r)
		} else {
			start(prefix, name, nil)
		}
	}
	for name, r := range known {
		if there[name] || !strings.HasPrefix(r.Prefix, root+"/") || !fits(r.Prefix) || time.Since(r.Updated) < 10*time.Second {
			continue
		}
		// Its files are gone, so nothing on the map could be opened any more.
		slog.Info("a run was removed from the bucket", "run", r.Prefix)
		if err := errors.Join(st.Delete(ctx, name), st.ForgetRun(ctx, name)); err != nil {
			return err
		}
	}
	return nil
}
