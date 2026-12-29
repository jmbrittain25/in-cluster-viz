package feed

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Bucket is what a Watcher needs of a store. *objstore.Store is one.
type Bucket interface {
	Folders(ctx context.Context, prefix string) ([]string, error)
	List(ctx context.Context, prefix string) ([]objstore.Object, error)
}

// Watcher finds new files under an input or output prefix. It lists only the
// folders of the newest minutes, so it stays fast however many files there are.
type Watcher struct {
	b      Bucket
	prefix string
	feeds  []string
	from   string                     // minute folders before this one are finished with
	newest string                     // the newest minute folder that the last look found
	seen   map[string]map[string]bool // keys by minute folder, for those still open
}

// NewWatcher watches some feeds (folders) under a prefix. Files available before
// the minute of since are skipped; a zero time means from the beginning.
func NewWatcher(b Bucket, prefix string, feeds []string, since time.Time) *Watcher {
	w := &Watcher{b: b, prefix: strings.Trim(prefix, "/"), feeds: feeds, seen: map[string]map[string]bool{}}
	if !since.IsZero() {
		w.from = since.UTC().Format("20060102/1504")
	}
	return w
}

// batchFolders bounds how many minutes one Poll covers, so that a reader that
// starts late gets its backlog in pieces.
const batchFolders = 120

// minutes lists the minute folders from w.from on, each with its feeds.
func (w *Watcher) minutes(ctx context.Context) (map[string][]string, error) {
	var mu sync.Mutex
	folders := map[string][]string{}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(8)
	for _, f := range w.feeds {
		g.Go(func() error {
			root := w.prefix + "/" + f + "/"
			days, err := w.b.Folders(gctx, root)
			if err != nil {
				return err
			}
			for _, d := range days {
				if day := strings.TrimSuffix(strings.TrimPrefix(d, root), "/"); w.from != "" && day < w.from[:min(8, len(w.from))] {
					continue
				}
				minutes, err := w.b.Folders(gctx, d)
				if err != nil {
					return err
				}
				mu.Lock()
				for _, m := range minutes {
					if at := strings.TrimSuffix(strings.TrimPrefix(m, root), "/"); at >= w.from {
						folders[at] = append(folders[at], f)
					}
				}
				mu.Unlock()
			}
			return nil
		})
	}
	return folders, g.Wait()
}

// Poll returns the files that are new since the last call. Those of one minute
// come before those of the next; within the newest minute, late ones may follow.
// more says that others are waiting: poll again at once.
func (w *Watcher) Poll(ctx context.Context) (files []File, more bool, err error) {
	if w.newest == "" {
		first, err := w.minutes(ctx)
		if err != nil || len(first) == 0 {
			return nil, false, err
		}
		w.newest = slices.Max(slices.Collect(maps.Keys(first)))
	}
	folders, err := w.minutes(ctx)
	if err != nil {
		return nil, false, err
	}
	// The feeds are not listed all at one moment, so one may lack a minute that
	// came up meanwhile. But by the promise of the Publisher, what comes before a
	// minute that was there on the last look was complete before this look. Newer
	// minutes wait for the next one.
	mark, all := w.newest, []string{}
	for at := range folders {
		w.newest = max(w.newest, at)
		if at <= mark {
			all = append(all, at)
		}
	}
	more = w.newest > mark
	slices.Sort(all)
	done := mark
	if len(all) > batchFolders {
		all, more = all[:batchFolders], true
		done = all[batchFolders-1]
	}
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(16)
	for _, at := range all {
		for _, f := range folders[at] {
			g.Go(func() error {
				list, err := w.b.List(gctx, w.prefix+"/"+f+"/"+at+"/")
				if err != nil {
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				for _, o := range list {
					file, err := ParseKey(w.prefix, o.Key)
					if err != nil {
						continue // not ours
					}
					if w.seen[at] == nil {
						w.seen[at] = map[string]bool{}
					}
					if !w.seen[at][o.Key] {
						w.seen[at][o.Key] = true
						file.Size = o.Size
						files = append(files, file)
					}
				}
				return nil
			})
		}
	}
	if err := g.Wait(); err != nil {
		// Give what was found; the rest comes with the next call.
		if len(files) == 0 {
			return nil, false, err
		}
		slog.Warn("listing new files", "err", err)
	} else {
		w.from = done
		maps.DeleteFunc(w.seen, func(at string, _ map[string]bool) bool { return at < done })
	}
	slices.SortFunc(files, func(a, b File) int {
		return cmp.Or(a.Available.Compare(b.Available), strings.Compare(a.ID, b.ID))
	})
	return files, more, nil
}

// Watch polls until ctx ends and hands each batch to f, in order. It waits every
// between calls that find nothing. Errors of the store are retried; one of f ends it.
func (w *Watcher) Watch(ctx context.Context, every time.Duration, f func([]File) error) error {
	for ctx.Err() == nil {
		files, more, err := w.Poll(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				break
			}
			slog.Warn("looking for new files", "prefix", w.prefix, "err", err)
		}
		if len(files) > 0 {
			if err := f(files); err != nil {
				return err
			}
		}
		if more {
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
	return ctx.Err()
}
