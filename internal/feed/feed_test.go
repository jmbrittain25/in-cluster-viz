package feed

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// bucket keeps keys in memory.
type bucket struct {
	mu   sync.Mutex
	keys []string
}

func (b *bucket) add(k string) { b.mu.Lock(); b.keys = append(b.keys, k); b.mu.Unlock() }

func (b *bucket) Folders(_ context.Context, prefix string) (out []string, _ error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, k := range b.keys {
		if rest, ok := strings.CutPrefix(k, prefix); ok {
			if name, _, ok := strings.Cut(rest, "/"); ok && !slices.Contains(out, prefix+name+"/") {
				out = append(out, prefix+name+"/")
			}
		}
	}
	slices.Sort(out)
	return
}

func (b *bucket) List(_ context.Context, prefix string) (out []objstore.Object, _ error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, k := range b.keys {
		if strings.HasPrefix(k, prefix) {
			out = append(out, objstore.Object{Key: k})
		}
	}
	return
}

func TestKeyRoundTrip(t *testing.T) {
	at := time.Date(2027, 1, 4, 23, 59, 59, 123e6, time.UTC)
	k := "runs/a/in/" + Key(MTI, at, "mti-7_x", "json")
	if k != "runs/a/in/mti/20270104/2359/20270104T235959.123_mti-7_x.json" {
		t.Error(k)
	}
	f, err := ParseKey("runs/a/in", k)
	if err != nil || f.ID != "mti-7_x" || f.Feed != MTI || f.Ext != "json" || !f.Available.Equal(at) {
		t.Errorf("%+v %v", f, err)
	}
	if _, err := ParseKey("runs/a/in", "runs/a/in/orbits/x.json"); err == nil {
		t.Error("took a file that is not one of a feed")
	}
}

// A watcher that polls while files are written gets each once, in order, also
// when it starts late and over midnight.
func TestWatcherMissesNothing(t *testing.T) {
	b := &bucket{}
	start := time.Date(2027, 1, 4, 22, 0, 0, 0, time.UTC)
	const n = 3000
	write := func(from, to int) {
		for i := from; i < to; i++ {
			b.add("p/in/" + Key([]string{MTI, Signals}[i%2], start.Add(time.Duration(i)*5*time.Second), fmt.Sprintf("%06d", i), "json"))
		}
	}
	write(0, n/2)
	done := make(chan struct{})
	go func() { write(n/2, n); close(done) }()
	w := NewWatcher(b, "p/in/", []string{MTI, Signals}, time.Time{})
	var got []string
	finished := false
	for {
		fs, more, err := w.Poll(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			got = append(got, f.ID)
		}
		if finished && !more {
			break
		}
		select {
		case <-done:
			finished = true
		default:
		}
	}
	minutes := make([]int, len(got))
	for i, id := range got {
		fmt.Sscan(strings.TrimLeft(id, "0"), &minutes[i])
		minutes[i] /= 12
	}
	slices.Sort(got)
	if len(slices.Compact(got)) != n || !slices.IsSorted(minutes) {
		t.Errorf("%d files, minutes in order: %v", len(got), slices.IsSorted(minutes))
	}
}
