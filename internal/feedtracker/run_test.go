package feedtracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// With S3 at hand: a tracker that is stopped halfway and started again leaves
// the same files as one that ran through, broken files are skipped, and a run
// that is started over is tracked from its start.
func TestRunOnS3(t *testing.T) {
	if os.Getenv("S3_ENDPOINT") == "" {
		t.Skip("S3_ENDPOINT is not set")
	}
	ctx := t.Context()
	store, err := objstore.Open(objstore.FromEnv())
	if err == nil {
		err = store.EnsureBucket(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	root := fmt.Sprintf("runs/tracker-test-%d", time.Now().UnixNano())
	defer store.RemoveAll(context.WithoutCancel(ctx), root+"/")
	s := newScene(20)
	xs := ships(20, s.r)
	for i := range xs {
		xs[i].address = fmt.Sprint(i)
	}
	s.play(xs, 0, 3600, 300)
	for _, x := range xs {
		s.report(x, 3600, 1200)
	}
	s.play(xs, 3600, 7200, 300)
	order(s.items)
	write := func(items []any) {
		pub := feed.NewPublisher(store, root+"/in")
		for _, v := range items {
			if err := pub.Put(ctx, *headerOf(v), "json", func() ([]byte, error) { return json.Marshal(v) }); err != nil {
				t.Fatal(err)
			}
		}
		if err := pub.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	read := func(out string) map[string]string {
		list, err := store.List(ctx, root+out+"/tracks/")
		if err != nil {
			t.Fatal(err)
		}
		o := map[string]string{}
		for _, f := range list {
			b, err := store.Get(ctx, f.Key)
			if err != nil {
				t.Fatal(err)
			}
			o[strings.TrimPrefix(f.Key, root+out)] = string(b)
		}
		return o
	}
	track := func(out string, until func(progress) bool) {
		c, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		go func() {
			for c.Err() == nil {
				var p progress
				if b, err := store.Get(c, root+out+"/tracker.json"); err == nil && json.Unmarshal(b, &p) == nil && until(p) {
					cancel()
				}
				time.Sleep(100 * time.Millisecond)
			}
		}()
		if err := Run(c, store, root+"/in", root+out, Feeds, OwnFeatures, nil); err != context.Canceled {
			t.Fatal(err)
		}
	}
	half := len(s.items) / 2
	write(s.items[:half])
	bad := feed.Header{ID: "mti-bad", Feed: feed.MTI, Available: at(1800)}
	if err := store.Put(ctx, root+"/in/"+feed.Key(feed.MTI, bad.Available, bad.ID, "json"), []byte(`{"id":`)); err != nil {
		t.Fatal(err)
	}
	track("/a", func(p progress) bool { return p.Files >= half+1 })
	write(s.items[half:])
	all := func(p progress) bool { return p.Files == len(s.items)+1 }
	track("/a", all)
	track("/b", all)
	a, b := read("/a"), read("/b")
	if len(a) != len(b) || len(a) < 100 {
		t.Errorf("%d and %d files", len(a), len(b))
	}
	for k, v := range b {
		if a[k] != v {
			t.Fatalf("%s differs:\n%s\n%s", k, a[k], v)
		}
	}
	// Another way to use features must not replace what is there.
	if err := Run(ctx, store, root+"/in", root+"/b", Feeds, NoFeatures, nil); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("tracks of another mode were replaced: %v", err)
	}
	// Another run under the same name.
	if err := store.RemoveAll(ctx, root+"/in/"); err != nil {
		t.Fatal(err)
	}
	write(slices.Clone(s.items[40:half]))
	track("/a", func(p progress) bool { return p.Files == half-40 })
	if c := read("/a"); len(c) == 0 || len(c) >= len(a) {
		t.Errorf("%d files after the run was started over", len(c))
	}
}
