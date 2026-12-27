package classify

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

func TestTmpCal(t *testing.T) {
	cfg := world.Defaults()
	cfg.Seed, cfg.Start = 1, start
	cfg.Scale = 0.01
	w, _ := world.New(cfg)
	c, _ := New(hifi.Env{Seed: 1, Start: start, End: start.Add(time.Hour), World: w}, Defaults())
	f, _ := os.Open("/tmp/reports/shots.jsonl")
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<26)
	kindCount := map[string]map[string]float64{}
	out, _ := os.Create("/tmp/reports/cal.csv")
	defer out.Close()
	fmt.Fprintln(out, "sar,site,true,said,p,conf,note,d2,moving,L,Lm,vis,class2")
	clutter, objs := 0, 0
	for sc.Scan() {
		var v struct {
			S struct {
				Image            feed.Image
				Objects, Clutter []hifi.Object
				Shift            [2]float64
			}
			P [3][2]float64
		}
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		p := v.P
		s := hifi.Shot{Image: v.S.Image, Objects: v.S.Objects, Clutter: v.S.Clutter, ToGround: func(x, y float64) (float64, float64) {
			return p[0][0] + (p[1][0]-p[0][0])*x/1000 + (p[2][0]-p[0][0])*y/1000, p[0][1] + (p[1][1]-p[0][1])*x/1000 + (p[2][1]-p[0][1])*y/1000
		}}
		clutter += len(s.Clutter)
		objs += len(s.Objects)
		site := string(c.kinds[s.Image.Target])
		if kindCount[site] == nil {
			kindCount[site] = map[string]float64{}
		}
		by := map[string]*hifi.Object{}
		for i := range s.Objects {
			by[s.Objects[i].Entity] = &s.Objects[i]
			kindCount[site][s.Objects[i].Class]++
		}
		id := s.Image.ID
		for k := range 20 {
			s.Image.ID = fmt.Sprint(id, "-", k)
			r := c.env.Rand(fmt.Sprint("shift", s.Image.ID))
			s.Shift = [2]float64{r.NormFloat64() * s.Image.GeoSigma, r.NormFloat64() * s.Image.GeoSigma}
			c.Image(s, func(it hifi.Item) {
				b, _ := it.Data()
				var q feed.Classified
				json.Unmarshal(b, &q)
				tc, d2, mv, L, vis := "", -1.0, 0.0, 0.0, 1.0
				if len(it.Entities) > 0 {
					o := by[it.Entities[0]]
					tc, mv, L, vis = o.Class, o.Moving, o.Length, o.Visible
					e, n := geo.Offset(o.Lon, o.Lat, q.Position.Lon, q.Position.Lat)
					k := q.Position.ENU()
					d2 = (k[3]*e*e - 2*k[1]*e*n + k[0]*n*n) / (k[0]*k[3] - k[1]*k[1])
				}
				fmt.Fprintf(out, "%v,%s,%s,%s,%.4f,%.3f,%s,%.2f,%.1f,%.1f,%.1f,%.2f,%s\n", s.Image.Kind == "sar", site, tc, q.Classes[0].Name, q.Classes[0].Prob, q.Confidence, it.Note, d2, mv, L, q.Length, vis, q.Classes[1].Name)
			})
		}
	}
	fmt.Println("objects", objs, "clutter", clutter)
	for site, m := range kindCount {
		fmt.Print(site, ": ")
		for i := range class.All {
			cl := &class.All[i]
			if m[cl.ID] > 0 {
				fmt.Printf("%s %.0f (%.2f/unit) ", cl.ID, m[cl.ID], m[cl.ID]/float64(cl.Count))
			}
		}
		fmt.Println()
	}
	_ = math.Pi
}
