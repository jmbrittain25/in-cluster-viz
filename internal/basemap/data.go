// Package basemap holds a small world map (Natural Earth, public domain) and
// draws it into tiles, so the service needs no internet access.
package basemap

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"math"
	"slices"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

//go:embed world.bin.gz
var packed []byte

// Grid is the resolution of packed coordinates across the mercator square.
const Grid = 1 << 25

// LayerFiles lists the packed layers in file order.
var LayerFiles = []struct{ Name, File string }{
	{"land", "ne_50m_land.json"},
	{"lakes", "ne_50m_lakes.json"},
	{"borders", "ne_50m_admin_0_boundary_lines_land.json"},
	{"land10", "ne_10m_land.json"},
	{"lakes10", "ne_10m_lakes.json"},
	{"borders10", "ne_10m_admin_0_boundary_lines_land.json"},
	{"states10", "ne_10m_admin_1_states_provinces_lines.json"},
}

// Path is a ring or line in mercator unit-square coordinates, with its bounds.
type Path struct {
	X, Y                   []float32
	MinX, MinY, MaxX, MaxY float32
}

type Place struct {
	Name     string
	Rank     int
	Pop      int
	Lon, Lat float64
}

type World struct {
	Layers map[string][]Path
	Places []Place // most prominent first
	land   []uint64
}

var load = sync.OnceValue(func() *World {
	z, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		panic(err)
	}
	b, err := io.ReadAll(z)
	if err != nil {
		panic(err)
	}
	r := bytes.NewReader(b)
	u := func() uint64 { v, _ := binary.ReadUvarint(r); return v }
	s := func() int64 { v, _ := binary.ReadVarint(r); return v }
	w := &World{Layers: map[string][]Path{}}
	for _, l := range LayerFiles {
		paths := make([]Path, u())
		for i := range paths {
			n := int(u())
			p := Path{X: make([]float32, n), Y: make([]float32, n), MinX: 9, MinY: 9, MaxX: -9, MaxY: -9}
			var x, y int64
			for j := 0; j < n; j++ {
				x += s()
				y += s()
				fx, fy := float32(float64(x)/Grid), float32(float64(y)/Grid)
				p.X[j], p.Y[j] = fx, fy
				p.MinX, p.MaxX = min(p.MinX, fx), max(p.MaxX, fx)
				p.MinY, p.MaxY = min(p.MinY, fy), max(p.MaxY, fy)
			}
			paths[i] = p
		}
		w.Layers[l.Name] = paths
	}
	w.Places = make([]Place, u())
	for i := range w.Places {
		n := make([]byte, u())
		io.ReadFull(r, n)
		w.Places[i] = Place{string(n), int(u()), int(u()), float64(s()) / 1e5, float64(s()) / 1e5}
	}
	w.buildMask()
	return w
})

// Get returns the world, unpacking it on first use.
func Get() *World { return load() }

const maskW, maskH = 7200, 3600 // 0.05 degree cells

func (w *World) buildMask() {
	w.land = make([]uint64, maskW*maskH/64)
	fill := func(paths []Path, on bool) {
		// Even-odd scanline fill in lon/lat, all rings of a layer together.
		rows := make([][]float64, maskH)
		for _, p := range paths {
			for i := 0; i+1 < len(p.X); i++ {
				x1, y1 := float64(p.X[i])*maskW, (90-geo.MercLat(float64(p.Y[i])))*maskH/180
				x2, y2 := float64(p.X[i+1])*maskW, (90-geo.MercLat(float64(p.Y[i+1])))*maskH/180
				if y1 > y2 {
					x1, y1, x2, y2 = x2, y2, x1, y1
				}
				for r := int(math.Ceil(y1 - 0.5)); float64(r)+0.5 < y2 && r < maskH; r++ {
					if r >= 0 {
						rows[r] = append(rows[r], x1+(float64(r)+0.5-y1)/(y2-y1)*(x2-x1))
					}
				}
			}
		}
		for r, xs := range rows {
			slices.Sort(xs)
			for i := 0; i+1 < len(xs); i += 2 {
				for c := max(0, int(math.Ceil(xs[i]-0.5))); float64(c)+0.5 < xs[i+1] && c < maskW; c++ {
					k := r*maskW + c
					if on {
						w.land[k/64] |= 1 << (k % 64)
					} else {
						w.land[k/64] &^= 1 << (k % 64)
					}
				}
			}
		}
	}
	fill(w.Layers["land"], true)
	fill(w.Layers["lakes"], false)
}

// IsLand reports whether a point is on land, to about 5 km.
func (w *World) IsLand(lon, lat float64) bool {
	if lat < -85 {
		return true // Antarctica, beyond the map's edge
	}
	c := int((geo.WrapLon(lon) + 180) / 360 * maskW)
	r := min(maskH-1, max(0, int((90-lat)/180*maskH)))
	k := r*maskW + min(maskW-1, c)
	return w.land[k/64]>>(k%64)&1 == 1
}
