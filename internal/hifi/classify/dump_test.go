package classify

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// TestDumpObjects writes, for docs/hifi/checks/reports.py, every true object of
// every image that the imagery system takes in some days, and whether it was
// found: the files of a run do not hold what was missed. It only runs if
// REPORTS_DUMP names a directory.
func TestDumpObjects(t *testing.T) {
	dir := os.Getenv("REPORTS_DUMP")
	if dir == "" {
		t.Skip("REPORTS_DUMP is not set")
	}
	f, err := os.Create(filepath.Join(dir, "objects.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := csv.NewWriter(f)
	defer out.Flush()
	out.Write([]string{"image", "kind", "target", "gsd", "resolution", "km2", "entity", "class", "length", "width", "visible", "contrast", "moving", "expected", "found"})

	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	w, err := world.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const d = 72 * time.Hour
	env := hifi.Env{Seed: 1, Start: start, End: start.Add(d), World: w}
	c, err := New(env, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	im, err := imagery.New(env, imagery.Defaults(), func(s hifi.Shot, _ hifi.Emit) {
		found := map[string]bool{}
		c.Image(s, func(it hifi.Item) {
			for _, e := range it.Entities {
				found[e] = true
			}
		})
		l := &look{Shot: s, sar: s.Image.Kind == "sar", res: max(s.Image.GSD, s.Image.Resolution)}
		km2 := float64(s.Image.Width) * float64(s.Image.Height) * s.Image.GSD * s.Image.GSD / 1e6
		for i, o := range s.Objects {
			row := []string{s.Image.ID, s.Image.Kind, s.Image.Target}
			for _, v := range []any{s.Image.GSD, s.Image.Resolution, km2, o.Entity, o.Class, o.Length, o.Width, o.Visible, o.Contrast, o.Moving, l.detectable(&o, l.neighbours(i)), found[o.Entity]} {
				row = append(row, fmt.Sprint(v))
			}
			out.Write(row)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	for w.Now().Before(start.Add(d)) {
		if w.Now().Sub(start)%(6*time.Hour) == 0 {
			for _, s := range im.Satellites() {
				if err := s.Renew(w.Now()); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := im.Step(t.Context(), func(hifi.Item) {}); err != nil {
			t.Fatal(err)
		}
		w.Step()
	}
}
