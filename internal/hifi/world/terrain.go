package world

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"math"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

// The surface covers half a degree more than the region, so that traffic can
// enter and leave. cmd/hifi-prep makes the files and names their sources.
const (
	gridWest, gridSouth = 21.5, 29.5
	gridEast, gridNorth = 37.5, 41.5

	heightPer      = 120 // cells a degree: 30 arc-seconds
	heightW        = 16*heightPer + 1
	heightH        = 12*heightPer + 1
	waterPer       = 1200 // cells a degree: about 90 m
	waterW, waterH = 16 * waterPer, 12 * waterPer

	topPer     = 4 // cells a degree of the table of summits
	topW, topH = 16 * topPer, 12 * topPer
)

//go:embed data/height.bin.gz
var heightFile []byte

//go:embed data/water.bin.gz
var waterFile []byte

type surface struct {
	height []int16 // metres, row 0 in the south
	water  []byte  // one bit a cell
	// top is the highest ground within a degree cell and those around it, so a
	// line of sight that is above it need not be followed.
	top [topW * topH]float32
}

func unzip(b []byte) []byte {
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		panic(err)
	}
	o, err := io.ReadAll(z)
	if err != nil {
		panic(err)
	}
	return o
}

var ground = sync.OnceValue(func() *surface {
	s := &surface{height: make([]int16, heightW*heightH)}
	b := unzip(heightFile)
	n := heightW * heightH
	for r := range heightH {
		var d int16
		for c := range heightW {
			k := r*heightW + c
			d += int16(uint16(b[k]) | uint16(b[n+k])<<8)
			s.height[k] = d
			if r > 0 {
				s.height[k] += s.height[k-heightW]
			}
		}
	}
	s.water = unzip(waterFile)
	const w = waterW / 8
	for k := w; k < len(s.water); k++ {
		s.water[k] ^= s.water[k-w]
	}
	var own [topW * topH]float32
	const per = heightPer / topPer
	for r := range heightH {
		for c := range heightW {
			k := min(topH-1, r/per)*topW + min(topW-1, c/per)
			own[k] = max(own[k], float32(s.height[r*heightW+c]))
		}
	}
	for r := range topH {
		for c := range topW {
			for i := max(0, r-1); i <= min(topH-1, r+1); i++ {
				for j := max(0, c-1); j <= min(topW-1, c+1); j++ {
					s.top[r*topW+c] = max(s.top[r*topW+c], own[i*topW+j])
				}
			}
		}
	}
	return s
})

// relief is the bilinear height of the grid, which near the coast may be above
// zero on water.
func (s *surface) relief(lon, lat float64) float64 {
	x, y := (lon-gridWest)*heightPer, (lat-gridSouth)*heightPer
	if !(x >= 0 && y >= 0 && x < heightW-1 && y < heightH-1) {
		return 0
	}
	c, r := int(x), int(y)
	fx, fy := x-float64(c), y-float64(r)
	k := r*heightW + c
	a, b := float64(s.height[k]), float64(s.height[k+1])
	d, e := float64(s.height[k+heightW]), float64(s.height[k+heightW+1])
	lo := a + (b-a)*fx
	return lo + (d+(e-d)*fx-lo)*fy
}

func (s *surface) isWater(lon, lat float64) bool {
	x, y := (lon-gridWest)*waterPer, (lat-gridSouth)*waterPer
	if !(x >= 0 && y >= 0 && x < waterW && y < waterH) {
		return false
	}
	c, r := int(x), int(y)
	return s.water[r*(waterW/8)+c>>3]>>(c&7)&1 == 1
}

// Height of the ground above sea level in metres; 0 on the sea, and the level of
// the water on lakes. Land right at the coast is at least a metre high unless it
// is a depression.
func Height(lon, lat float64) float64 {
	if IsWater(lon, lat) {
		return lakeLevel(lon, lat)
	}
	h := ground().relief(lon, lat)
	if h >= 0 && h < 1 {
		return 1
	}
	return h
}

// Visible reports whether terrain leaves a clear line between a place near the
// ground and a sensor high above. It follows the line over the grid of heights
// (30 arc-seconds), so single buildings and sharp ridges do not count.
func Visible(target, sensor geo.Vec3) bool {
	lon, lat, alt := geo.FromECEF(target)
	d := sensor.Sub(target)
	e := geo.ENU(lon, lat)
	v := d.Scale(1 / d.Norm()).Mul(&e)
	if v[2] <= 0 {
		return false // below the horizon
	}
	flat := math.Hypot(v[0], v[1])
	if v[2] > flat { // steeper than 45 degrees, and no slope on this grid is
		return true
	}
	s := ground()
	x, y := (lon-gridWest)*topPer, (lat-gridSouth)*topPer
	if !(x >= 0 && y >= 0 && x < topW && y < topH) {
		return true
	}
	top := float64(s.top[int(y)*topW+int(x)])
	rise := v[2] / flat
	ue, un := v[0]/flat, v[1]/flat
	// The first stretch is skipped: a road or a deck may lie a little below the
	// smoothed grid.
	for at := 500.0; at < 100e3; at *= 1.12 {
		h := alt + at*rise + at*at/(2*6371e3)
		if at > 22e3 {
			top = 3800
		}
		if h > top {
			if top == 3800 || h > 3800 || alt+22e3*rise > 3800 {
				return true
			}
			at = max(at, 20e3) // nothing in the way before the edge of the table
			continue
		}
		lo, la := geo.Step(lon, lat, ue*at, un*at)
		if s.relief(lo, la) > h+3 {
			return false
		}
	}
	return true
}
