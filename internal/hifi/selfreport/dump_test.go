package selfreport

import (
	"encoding/csv"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// TestDumpReception writes, for docs/hifi/checks/reports.py, how many of the ships
// under way each satellite pass heard, next to how many it had in view. It only
// runs if REPORTS_DUMP names a directory.
func TestDumpReception(t *testing.T) {
	dir := os.Getenv("REPORTS_DUMP")
	if dir == "" {
		t.Skip("REPORTS_DUMP is not set")
	}
	f, err := os.Create(filepath.Join(dir, "reception.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := csv.NewWriter(f)
	defer out.Flush()
	out.Write([]string{"sat", "end_s", "ships_in_view", "message_clear", "ships", "heard", "expected"})

	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	w, err := world.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	set := Defaults()
	set.ShipEvery = time.Second // so that a pause never hides a message
	const d = 36 * time.Hour
	s, err := New(hifi.Env{Seed: 1, Start: start, End: start.Add(d), World: w}, set)
	if err != nil {
		t.Fatal(err)
	}
	type follow struct {
		seconds, missAll float64 // the chance that every message so far was lost
		heard            bool
	}
	type pass struct {
		ships, clear, n float64
		by              map[int]*follow
	}
	open := map[string]*pass{}
	num := map[string]int{}
	for i, e := range w.Entities() {
		num[e.ID] = i
	}
	for sec := 0.0; sec < d.Seconds(); sec++ {
		if math.Mod(sec, 6*3600) == 0 {
			for _, c := range s.sats {
				if err := c.sat.Renew(w.Now()); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.Step(t.Context(), func(it hifi.Item) {
			b, _ := it.Data()
			v, err := feed.Decode(feed.SelfReports, b)
			if err != nil {
				t.Fatal(err)
			}
			if p := open[v.(*feed.Report).Sensor]; p != nil {
				if g := p.by[num[it.Entities[0]]]; g != nil {
					g.heard = true
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		states := w.States()
		for _, c := range s.sats {
			p := open[c.sat.Name]
			if c.near && p == nil {
				p = &pass{by: map[int]*follow{}}
				open[c.sat.Name] = p
			}
			if !c.near && p != nil {
				var n, heard, want float64
				for _, g := range p.by {
					if g.seconds > 300 {
						n++
						want += 1 - g.missAll
						if g.heard {
							heard++
						}
					}
				}
				if n > 20 {
					out.Write([]string{c.sat.Name, fmt.Sprint(sec), fmt.Sprint(p.ships / p.n), fmt.Sprint(p.clear / p.n), fmt.Sprint(n), fmt.Sprint(heard), fmt.Sprint(want)})
				}
				delete(open, c.sat.Name)
			}
			if !c.near {
				continue
			}
			p.ships, p.clear, p.n = p.ships+c.ships, p.clear+c.clear, p.n+1
			for _, r := range s.rs {
				st := &states[r.e.Num]
				if r.Policy.System != AIS || r.ClassB || r.Share != Always || st.Speed() < 4 {
					continue
				}
				if q := c.hears(r, st); q > 0 {
					if p.by[r.e.Num] == nil {
						p.by[r.e.Num] = &follow{missAll: 1}
					}
					g := p.by[r.e.Num]
					g.seconds++
					g.missAll *= math.Pow(1-q, 1/r.interval(st, sec))
				}
			}
		}
		w.Step()
	}
}
