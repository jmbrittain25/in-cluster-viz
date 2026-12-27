package world

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// TestDump writes a day of the world for docs/hifi/checks/world.py:
// DUMP=<folder> go test -run Dump ./internal/hifi/world
func TestDump(t *testing.T) {
	dir := os.Getenv("DUMP")
	if dir == "" {
		t.Skip("set DUMP to a folder")
	}
	w := world(t)
	save := func(name string, v any) {
		b, err := json.Marshal(v)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), b, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	type who struct {
		ID, Class, Kind, Persona   string
		Length, Width, Cruise, Max float64
	}
	var es []who
	first := map[string][]int{} // two of each class are followed second by second
	for i, e := range w.Entities() {
		es = append(es, who{e.ID, e.Class.ID, e.Class.Kind.String(), string(e.Persona), e.Length, e.Width, e.Class.Cruise, e.Class.Max})
		if l := first[e.Class.ID]; len(l) < 4 {
			first[e.Class.ID] = append(l, i)
		}
	}
	save("entities.json", map[string]any{"entities": es, "phases": phaseNames, "followed": first})
	save("sites.json", w.Sites())

	open := func(name string) (*bufio.Writer, func()) {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		b := bufio.NewWriterSize(f, 1<<20)
		return b, func() { b.Flush(); f.Close() }
	}
	// Rows of 32-bit floats: seconds, number, domain, phase, site, lon, lat, alt,
	// ve, vn, vu, heading, pitch, roll (degrees).
	row := func(b *bufio.Writer, i int) {
		s := &w.states[i]
		r := [14]float32{float32(w.sec), float32(i), float32(s.Domain), float32(phaseOf(s.Phase)), float32(s.Site), float32(s.Lon), float32(s.Lat), float32(s.Alt),
			float32(s.VE), float32(s.VN), float32(s.VU), float32(s.Heading / geo.Deg), float32(s.Pitch / geo.Deg), float32(s.Roll / geo.Deg)}
		if err := binary.Write(b, binary.LittleEndian, r); err != nil {
			t.Fatal(err)
		}
	}
	all, done := open("minutes.bin")
	one, done2 := open("seconds.bin")
	sky, done3 := open("sky.bin") // hour, lon, lat, cloud, rain, wind e, n, sea state
	for n := range 24*3600 + 1 {
		if n%60 == 0 {
			for i := range w.states {
				row(all, i)
			}
		}
		for i := range es {
			if l := first[es[i].Class]; i <= l[len(l)-1] && i >= l[0] {
				row(one, i)
			}
		}
		if n%(6*3600) == 0 {
			for y := South; y <= North; y += 0.1 {
				for x := West; x <= East; x += 0.1 {
					o := w.Weather(x, y, w.Now())
					binary.Write(sky, binary.LittleEndian, [8]float32{float32(n) / 3600, float32(x), float32(y), float32(o.Cloud), float32(o.Rain), float32(o.WindE), float32(o.WindN), float32(o.SeaState)})
				}
			}
		}
		w.Step()
	}
	done()
	done2()
	done3()
}
