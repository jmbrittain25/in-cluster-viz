package classify

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

type savedShot struct {
	S   hifiShot
	P   [3][2]float64
	Vis int
}
type hifiShot struct {
	Image            any
	Key              string
	Objects, Clutter []hifi.Object
	Shift            [2]float64
}

func TestTmpShots(t *testing.T) {
	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	w, _ := world.New(cfg)
	const d = 72 * time.Hour
	env := hifi.Env{Seed: 1, Start: start, End: start.Add(d), World: w}
	f, _ := os.Create("/tmp/reports/shots.jsonl")
	defer f.Close()
	enc := json.NewEncoder(f)
	ic := imagery.Defaults()
	im, err := imagery.New(env, ic, func(s hifi.Shot, _ hifi.Emit) {
		var o savedShot
		o.S = hifiShot{s.Image, s.Key, s.Objects, s.Clutter, s.Shift}
		for i, p := range [3][2]float64{{0, 0}, {1000, 0}, {0, 1000}} {
			o.P[i][0], o.P[i][1] = s.ToGround(p[0], p[1])
		}
		enc.Encode(o)
	})
	if err != nil {
		t.Fatal(err)
	}
	for w.Now().Before(start.Add(d)) {
		if w.Now().Sub(start)%(6*time.Hour) == 0 {
			for _, s := range im.Satellites() {
				s.Renew(w.Now())
			}
		}
		im.Step(t.Context(), func(hifi.Item) {})
		w.Step()
	}
}
