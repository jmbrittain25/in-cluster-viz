package feedtracker

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Helpers for docs/hifi/checks/tracker.py, which compares tracks with the truth.
// They run only when asked for:
//
//	EVAL_DIR=/tmp/x EVAL_RUN=runs/demo go test ./internal/feedtracker -run Dump -count 1
//	EVAL_DIR=/tmp/x go test ./internal/feedtracker -run Replay -count 1 -v
//
// Dump copies a run from S3: in.jsonl, points.jsonl and truth/. EVAL_OUT is the
// output prefix of the tracker if that is not the run's own. Replay tracks
// in.jsonl again in memory and replaces points.jsonl.
func evalDir(t *testing.T) string {
	d := os.Getenv("EVAL_DIR")
	if d == "" {
		t.Skip("EVAL_DIR is not set")
	}
	return d
}

func TestDump(t *testing.T) {
	dir, run := evalDir(t), os.Getenv("EVAL_RUN")
	if run == "" {
		t.Skip("EVAL_RUN is not set")
	}
	store, err := objstore.Open(objstore.FromEnv())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	get := func(prefix string, f func(objstore.Object, []byte) error) {
		list, err := store.List(ctx, run+"/"+prefix)
		if err != nil {
			t.Fatal(err)
		}
		data := make([]chan []byte, len(list))
		for i := range data {
			data[i] = make(chan []byte, 1)
		}
		g, gctx := errgroup.WithContext(ctx)
		slots := make(chan bool, 4000) // files read ahead
		g.Go(func() error {
			var h errgroup.Group
			h.SetLimit(32)
			for i, o := range list {
				slots <- true
				h.Go(func() error {
					b, err := store.Get(gctx, o.Key)
					data[i] <- b
					return err
				})
			}
			return h.Wait()
		})
		for i, o := range list {
			b := <-data[i]
			<-slots
			if err := f(o, b); err != nil {
				t.Fatal(err)
			}
		}
		if err := g.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	lines := func(name string, prefixes ...string) {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		w := bufio.NewWriter(f)
		defer w.Flush()
		for _, p := range prefixes {
			get(p, func(_ objstore.Object, b []byte) error {
				_, err := fmt.Fprintf(w, "%s\n", b)
				return err
			})
		}
	}
	get("truth/", func(o objstore.Object, b []byte) error {
		p := filepath.Join(dir, strings.TrimPrefix(o.Key, run+"/"))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, b, 0o644)
	})
	var in []string
	for _, f := range Feeds {
		in = append(in, "in/"+f+"/")
	}
	lines("in.jsonl", in...)
	tracks := "out/tracks/"
	if o := os.Getenv("EVAL_OUT"); o != "" { // tracks that lie elsewhere
		run, tracks = o, "tracks/"
	}
	lines("points.jsonl", tracks)
}

func TestReplay(t *testing.T) {
	dir := evalDir(t)
	f, err := os.Open(filepath.Join(dir, "in.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var items []any
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var h feed.Header
		if err := json.Unmarshal(sc.Bytes(), &h); err != nil {
			t.Fatal(err)
		}
		v, err := feed.Decode(h.Feed, sc.Bytes())
		if err == nil {
			err = usable(v, feed.File{Available: h.Available})
		}
		if err != nil {
			t.Log(h.ID, err)
			continue
		}
		items = append(items, v)
	}
	order(items)
	out, err := os.Create(filepath.Join(dir, "points.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	w := bufio.NewWriter(out)
	defer w.Flush()
	e := json.NewEncoder(w)
	tr, start, n := NewTracker(), time.Now(), 0
	var spent time.Duration
	write := func(ps []Point) {
		for _, p := range ps {
			n++
			if err := e.Encode(p.TrackPoint); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, v := range items {
		a := time.Now()
		ps := tr.Add(v)
		spent += time.Since(a)
		write(ps)
	}
	write(tr.Finish())
	c, u, s := tr.Count()
	n0 := len(items)
	clear(items) // so that memory shows the tracker alone
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("%d files in %v, %v in the tracker (%.0f a second), %d points, %d tracks, %d tentative, %d still, %d MB",
		n0, time.Since(start).Round(time.Millisecond), spent.Round(time.Millisecond), float64(n0)/spent.Seconds(), n, c, u, s, m.HeapAlloc>>20)
	runtime.KeepAlive(tr)
}
