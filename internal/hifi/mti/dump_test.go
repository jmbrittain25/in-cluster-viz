package mti

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// TestDump writes what docs/hifi/checks/mti.py needs beyond the files of a run:
// every dwell, and every chance to detect something with what came of it. It
// runs only with MTI_DUMP set to a folder; MTI_DUMP_SECONDS says how long.
func TestDump(t *testing.T) {
	dir := os.Getenv("MTI_DUMP")
	if dir == "" {
		t.Skip("MTI_DUMP is not set")
	}
	seconds, _ := strconv.Atoi(os.Getenv("MTI_DUMP_SECONDS"))
	if seconds == 0 {
		seconds = 3600
	}
	create := func(name, head string) *bufio.Writer {
		f, err := os.Create(dir + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		w := bufio.NewWriter(f)
		t.Cleanup(func() { w.Flush(); f.Close() })
		fmt.Fprintln(w, head)
		return w
	}
	dwells := create("dwells.csv", "t,sat,mode,lon,lat,grazing,range_m,beams,rows,sea_state,rain,land,corners")
	chances := create("chances.csv", "t,mode,entity,class,domain,phase,range_m,grazing,aspect,speed,rate,rcs,energy,kept,masked,detected")
	cover := create("cover.csv", "t,sat,seen,cells")
	files := create("files.jsonl", "")

	s, w := newSystem(t, 1, nil)
	entities := w.Entities()
	type chance struct {
		dwell string
		num   int
		line  string
	}
	var open []chance
	s.OnDwell = func(d *Dwell) {
		c := &s.cells[d.cellNum]
		at := d.Mid.Sub(start).Seconds()
		fmt.Fprintf(dwells, "%.3f,%s,%s,%.4f,%.4f,%.2f,%.0f,%.0f,%.2f,%.1f,%.1f,%.2f,", at, s.sats[d.Sat].Name, modeNames[d.Mode], d.Lon, d.Lat, d.Grazing, d.dist, d.Beams, d.Rows, d.seaState, d.rain, c.land)
		for _, k := range [4][2]float64{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
			if p, ok := onSurface(&d.truth, d.u+k[0]*d.uHalf, d.w+k[1]*d.wHalf, c.alt); ok {
				lon, lat, _ := geo.FromECEF(p)
				fmt.Fprintf(dwells, "%.4f %.4f ", lon, lat)
			}
		}
		fmt.Fprintln(dwells)
		mode := s.modes[d.Mode]
		for _, a := range s.active {
			st := w.States()[a.num].After(d.Mid.Sub(w.Now()).Seconds())
			dist, u, v := d.truth.look(st.Pos)
			if !moves(&st) || math.Abs(u-d.u) >= d.uHalf || math.Abs(v-d.w) >= d.wHalf {
				continue
			}
			if d.Mode != air && (st.Domain == wire.Air || !nearShore(st.Lon, st.Lat, d.Mode == maritime)) || d.Mode == air && st.Domain != wire.Air {
				continue
			}
			sight := d.truth.direction(u, v)
			az, _ := st.Aspect(d.truth.pos)
			rate, rcs, energy, kept := st.VelECEF().Dot(sight), 0.0, 0.0, 0.0
			found := s.illuminate(d, mode, st, nil)
			if len(found) > 0 {
				c := &found[0]
				rcs = c.members[0].rcs
				comp := s.competing(d, mode, c.gain)
				for _, prf := range mode.PRFs {
					k, _ := s.cfg.Radar.notch(c.rate, prf, d.truth.speed, comp)
					kept += k / float64(len(mode.PRFs))
				}
				energy = c.power() * min(1, mode.Cell/max(1, c.extent)) * kept
			}
			e := &entities[a.num]
			open = append(open, chance{d.ID, a.num, fmt.Sprintf("%.3f,%s,%s,%s,%s,%s,%.0f,%.2f,%.1f,%.2f,%.3f,%.4g,%.4g,%.4g,%v", at, modeNames[d.Mode], e.ID, e.Class.ID, st.Domain, st.Phase, dist, d.Grazing, az, st.Speed(), rate, rcs, energy, kept, len(found) == 0)})
		}
	}
	for i := range seconds {
		open = open[:0]
		hit := map[string]bool{}
		err := s.Step(context.Background(), func(it hifi.Item) {
			b, err := it.Data()
			if err != nil {
				t.Fatal(err)
			}
			var d feed.Detection
			if err := json.Unmarshal(b, &d); err != nil {
				t.Fatal(err)
			}
			truth := []map[string]any{}
			for k := range entities {
				for _, id := range it.Entities {
					if entities[k].ID == id {
						hit[d.Dwell+" "+strconv.Itoa(k)] = true
						st := w.States()[k].After(d.Collected.Sub(w.Now()).Seconds())
						az, el := st.Aspect(d.Platform.Pos)
						truth = append(truth, map[string]any{"id": id, "class": entities[k].Class.ID, "pos": st.Pos, "vel": st.VelECEF(), "az": az, "el": el,
							"length": entities[k].Length, "width": entities[k].Width, "height": entities[k].Height, "phase": st.Phase, "domain": st.Domain.String(), "alt": st.Alt, "speed": st.Speed()})
					}
				}
			}
			line, _ := json.Marshal(map[string]any{"file": json.RawMessage(b), "truth": truth, "note": it.Note})
			files.Write(append(line, '\n'))
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range open {
			fmt.Fprintf(chances, "%s,%v\n", c.line, hit[c.dwell+" "+strconv.Itoa(c.num)])
		}
		if i%10 == 0 {
			for k, sat := range s.sats {
				f := newFrame(sat.At(w.Now()))
				if v := s.views(&f, nil); len(v) > 0 {
					fmt.Fprintf(cover, "%d,%s,%d,", i, s.sats[k].Name, len(v))
					for _, x := range v {
						fmt.Fprintf(cover, "%d ", x.cell)
					}
					fmt.Fprintln(cover)
				}
			}
		}
		w.Step()
	}
	cells := create("cells.csv", "lon,lat,land,relief,boost")
	for _, c := range s.cells {
		fmt.Fprintf(cells, "%.4f,%.4f,%.2f,%.0f,%.1f\n", c.lon, c.lat, c.land, c.relief, c.boost)
	}
}
