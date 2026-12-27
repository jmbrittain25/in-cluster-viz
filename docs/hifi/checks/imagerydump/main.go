// Imagerydump runs the imagery system alone for a few days and writes what
// docs/hifi/checks/imagery.py needs: every task, a description of every image
// with what is truly in it, where the satellites were, and a few of the images.
//
//	go run ./docs/hifi/checks/imagerydump [-days 3] <directory>
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

type shot struct {
	Image   feed.Image
	Shift   [2]float64
	Objects []hifi.Object
	Clutter []hifi.Object
	Site    string
	data    func() ([]byte, error)
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	days := flag.Float64("days", 3, "length of the run")
	flag.Parse()
	dir := flag.Arg(0)
	must(os.MkdirAll(dir, 0o755))
	write := func(name string, v any) {
		b, err := json.Marshal(v)
		must(err)
		must(os.WriteFile(filepath.Join(dir, name), b, 0o644))
	}

	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Duration(*days * 24 * float64(time.Hour)))
	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	w, err := world.New(cfg)
	must(err)
	env := hifi.Env{Seed: 1, Start: start, End: end, World: w}
	site := map[string]string{}
	for _, s := range w.Sites() {
		site[imagery.PlaceName(&s)] = string(s.Kind)
	}
	var shots []*shot
	sys, err := imagery.New(env, imagery.Defaults(), func(s hifi.Shot, _ hifi.Emit) {
		shots = append(shots, &shot{Image: s.Image, Shift: s.Shift, Objects: s.Objects, Clutter: s.Clutter, Site: site[s.Image.Target]})
	})
	must(err)
	var tasks []json.RawMessage
	files := map[string]func() ([]byte, error){}
	places := map[string][][4]float64{}
	var worst, total time.Duration
	for now := start; now.Before(end); now = now.Add(time.Second) {
		if now.Sub(start)%space.OrbitEvery == 0 {
			for _, s := range sys.Satellites() {
				must(s.Renew(now))
			}
		}
		if now.Sub(start)%(30*time.Second) == 0 {
			for _, s := range sys.Satellites() {
				p, _ := s.At(now)
				places[s.Name] = append(places[s.Name], [4]float64{now.Sub(start).Seconds(), p[0], p[1], p[2]})
			}
		}
		began := time.Now()
		must(sys.Step(context.Background(), func(it hifi.Item) {
			if it.Header.Feed == feed.Tasks {
				b, err := it.Data()
				must(err)
				tasks = append(tasks, b)
				return
			}
			files[it.Header.ID] = it.Data
		}))
		took := time.Since(began)
		worst, total = max(worst, took), total+took
		w.Step()
	}
	log.Printf("%d images, %d task files; steps took %v in all, the longest %v", len(shots), len(tasks), total, worst)

	// For each kind of site the pair of a clear optical and a SAR image that
	// shows most, and the cloudiest optical one.
	draw := map[string]bool{}
	seen := func(s *shot) (n float64) {
		for _, o := range s.Objects {
			n += o.Visible
		}
		return n
	}
	for _, kind := range []string{"port", "airfield", "ground"} {
		best, pair := 0.0, [2]string{}
		for _, a := range shots {
			for _, b := range shots {
				if a.Site == kind && a.Image.Kind == "optical" && b.Image.Kind == "sar" && a.Image.Target == b.Image.Target && a.Image.Cloud < 0.05 {
					if v := min(seen(a), 80) + min(seen(b), 80); v > best {
						best, pair = v, [2]string{a.Image.ID, b.Image.ID}
					}
				}
			}
		}
		draw[pair[0]], draw[pair[1]] = true, true
	}
	cloudy := shots[0]
	for _, s := range shots {
		if s.Image.Kind == "optical" && s.Image.Cloud > cloudy.Image.Cloud && s.Image.Cloud < 0.6 {
			cloudy = s
		}
	}
	draw[cloudy.Image.ID] = true
	var drawn []string
	began := time.Now()
	for _, s := range shots {
		if draw[s.Image.ID] {
			b, err := files[s.Image.ID]()
			must(err)
			must(os.WriteFile(filepath.Join(dir, s.Image.ID+".tif"), b, 0o644))
			drawn = append(drawn, s.Image.ID)
		}
	}
	log.Printf("%d images drawn in %v", len(drawn), time.Since(began))
	write("shots.json", shots)
	write("tasks.json", tasks)
	write("satellites.json", places)
	write("sites.json", w.Sites())
	write("drawn.json", drawn)
}
