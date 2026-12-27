package sigint

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

var start = time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

func newEnv(t testing.TB, scale float64) hifi.Env {
	c := world.Defaults()
	c.Seed, c.Start, c.Scale = 1, start, scale
	w, err := world.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return hifi.Env{Seed: 1, Start: start, End: start.Add(72 * time.Hour), World: w}
}

// The same seed gives the same files; none is available before it is collected.
func TestRepeats(t *testing.T) {
	run := func() (out []string) {
		env := newEnv(t, 0.3)
		s, err := New(env, Defaults())
		if err != nil {
			t.Fatal(err)
		}
		for range 2 * 3600 {
			s.Step(context.Background(), func(it hifi.Item) {
				if it.Header.Available.Before(it.Header.Collected) {
					t.Error("available before it is collected")
				}
				b, err := it.Data()
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, string(b))
			})
			env.World.Step()
		}
		return
	}
	a, b := run(), run()
	if len(a) == 0 || !slices.Equal(a, b) {
		t.Errorf("%d and %d files, not the same", len(a), len(b))
	}
}
