// Command basemap-prep packs Natural Earth GeoJSON into the small binary the
// renderer embeds. It only needs running when the map data changes:
//
//	go run ./cmd/basemap-prep -in <dir with ne_*.json> -out internal/basemap/world.bin.gz
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"flag"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/jmbrittain25/in-cluster-viz/internal/basemap"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

type collection struct {
	Features []struct {
		Properties map[string]any
		Geometry   struct {
			Type        string
			Coordinates json.RawMessage
		}
	}
}

func main() {
	in := flag.String("in", ".", "directory holding the Natural Earth files")
	out := flag.String("out", "internal/basemap/world.bin.gz", "output file")
	flag.Parse()

	var buf bytes.Buffer
	for _, l := range basemap.LayerFiles {
		var c collection
		read(filepath.Join(*in, l.File), &c)
		var paths [][][2]float64
		for _, f := range c.Features {
			switch f.Geometry.Type {
			case "LineString":
				var p [][2]float64
				must(json.Unmarshal(f.Geometry.Coordinates, &p))
				paths = append(paths, p)
			case "Polygon", "MultiLineString":
				var p [][][2]float64
				must(json.Unmarshal(f.Geometry.Coordinates, &p))
				paths = append(paths, p...)
			case "MultiPolygon":
				var p [][][][2]float64
				must(json.Unmarshal(f.Geometry.Coordinates, &p))
				for _, q := range p {
					paths = append(paths, q...)
				}
			}
		}
		uv(&buf, uint64(len(paths)))
		for _, p := range paths {
			uv(&buf, uint64(len(p)))
			var px, py int64
			for _, q := range p {
				x := int64(math.Round(geo.MercX(q[0]) * basemap.Grid))
				y := int64(math.Round(geo.MercY(q[1]) * basemap.Grid))
				sv(&buf, x-px)
				sv(&buf, y-py)
				px, py = x, y
			}
		}
	}

	var c collection
	read(filepath.Join(*in, "ne_10m_populated_places_simple.json"), &c)
	type place struct {
		name     string
		lon, lat float64
		pop      float64
		rank     float64
	}
	var ps []place
	for _, f := range c.Features {
		var p [2]float64
		must(json.Unmarshal(f.Geometry.Coordinates, &p))
		name, _ := f.Properties["nameascii"].(string)
		pop, _ := f.Properties["pop_max"].(float64)
		rank, _ := f.Properties["scalerank"].(float64)
		if name != "" {
			ps = append(ps, place{name, p[0], p[1], pop, rank})
		}
	}
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].rank != ps[j].rank {
			return ps[i].rank < ps[j].rank
		}
		return ps[i].pop > ps[j].pop
	})
	uv(&buf, uint64(len(ps)))
	for _, p := range ps {
		uv(&buf, uint64(len(p.name)))
		buf.WriteString(p.name)
		uv(&buf, uint64(p.rank))
		uv(&buf, uint64(max(p.pop, 0)))
		sv(&buf, int64(p.lon*1e5))
		sv(&buf, int64(p.lat*1e5))
	}

	f, err := os.Create(*out)
	must(err)
	z, _ := gzip.NewWriterLevel(f, 9)
	_, err = z.Write(buf.Bytes())
	must(err)
	must(z.Close())
	must(f.Close())
}

func read(p string, v any) {
	b, err := os.ReadFile(p)
	must(err)
	must(json.Unmarshal(b, v))
}

func uv(b *bytes.Buffer, v uint64) { b.Write(binary.AppendUvarint(nil, v)) }
func sv(b *bytes.Buffer, v int64)  { b.Write(binary.AppendVarint(nil, v)) }

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
