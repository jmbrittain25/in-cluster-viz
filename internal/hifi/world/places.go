package world

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

//go:embed data/places.json.gz
var placesFile []byte

// places is all fixed geometry but the surface. It is shared between worlds and
// never changes after loading.
type places struct {
	Sites []*place `json:"sites"`
	Nodes []float64
	Edges []int32
	Towns []struct {
		Name string
		Pop  float64
		At   int32
		Kerb []int32
	}
	Gates     [][]any      // name, longitude, latitude
	Routes    []seaRoute   // between ports and gates
	Crossings [][8]float64 // road, shore, shore, road
	Lakes     [][2]int

	sites []Site
	roads *roadNet
	lake  map[int]float64
	// near holds the number of a site with a coast of its own, by cell.
	near [nearW * nearH]uint8
}

const nearPer, nearW, nearH = 20, 16 * 20, 12 * 20

// place is a site as the preparation step wrote it, with the ways inside it.
type place struct {
	ID, Name, Kind string
	Lon, Lat, Alt  float64
	Radius         float64
	Shapes         []struct {
		K string
		H float64
		P []float64
	}
	Slots []struct {
		K          string
		E, N, H, M float64
		I, O       []float64
		X, Y       float64
		A          int
		Mil        bool
	}
	Gate     []float64
	Exit     []float64
	Approach [][3]float64
	Run      []float64 // longitude, latitude, bearing, height above hills
	Use      string
	Air      *airfield
	Water    string

	num    int
	kx, ky float64 // metres a degree
	water  []byte  // one bit for each 5 m, 1000 by 1000 around the centre
	node   int32   // of the gate in the road network, or -1
	open   int     // number of the port in Routes
	also   *place  // another site whose cells overlap with it
}

type airfield struct {
	Len, Hdg, Side, YT, YL float64
	Aprons                 [][2]float64
	Conn                   []float64
	Mil                    bool
	Land, Leave            [2]float64
}

type seaRoute struct {
	A, B int
	P    [][3]float64 // longitude, latitude, room to land in metres
}

func (p *place) ll(e, n float64) (lon, lat float64) { return p.Lon + e/p.kx, p.Lat + n/p.ky }

func (p *place) wet(e, n float64) bool {
	c, r := int(e/5+500), int(n/5+500)
	if e < -2500 || n < -2500 || c >= 1000 || r >= 1000 {
		return false
	}
	k := r*1000 + c
	return p.water[k>>3]>>(k&7)&1 == 1
}

var loadPlaces = sync.OnceValue(func() *places {
	p := &places{lake: map[int]float64{}}
	if err := json.Unmarshal(unzip(placesFile), p); err != nil {
		panic(fmt.Sprintf("embedded places: %v", err))
	}
	ports := 0
	for i, s := range p.Sites {
		s.num, s.node = i, -1
		s.kx, s.ky = geo.Offset(s.Lon, s.Lat, s.Lon+1, s.Lat+1)
		o := Site{Num: i, ID: s.ID, Name: s.Name, Kind: SiteKind(s.Kind), Lon: s.Lon, Lat: s.Lat, Alt: s.Alt, Radius: s.Radius}
		for _, h := range s.Shapes {
			g := Shape{Kind: h.K, Height: h.H}
			for k := 0; k+1 < len(h.P); k += 2 {
				g.Poly = append(g.Poly, [2]float64{h.P[k], h.P[k+1]})
			}
			o.Shapes = append(o.Shapes, g)
		}
		for _, t := range s.Slots {
			o.Slots = append(o.Slots, Slot{t.K, t.E, t.N, t.H * geo.Deg, t.M})
		}
		p.sites = append(p.sites, o)
		if o.Kind == Port {
			s.open = ports
			ports++
		}
		if s.Water == "" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(s.Water)
		if err != nil {
			panic(err)
		}
		s.water = b
		dx, dy := s.Radius/s.kx, s.Radius/s.ky
		for y := int((s.Lat - dy - gridSouth) * nearPer); y <= int((s.Lat+dy-gridSouth)*nearPer); y++ {
			for x := int((s.Lon - dx - gridWest) * nearPer); x <= int((s.Lon+dx-gridWest)*nearPer); x++ {
				if k := y*nearW + x; p.near[k] == 0 {
					p.near[k] = uint8(i + 1)
				} else {
					// Two in one cell: Piraeus has two harbours. Look at the other through the first.
					p.Sites[p.near[k]-1].also = s
				}
			}
		}
	}
	for _, l := range p.Lakes {
		p.lake[l[0]] = float64(l[1])
	}
	p.roads = newRoadNet(p)
	return p
})

// IsWater reports whether a place is sea or a large lake: to 5 m at ports and
// coastal airfields, where it agrees with their shapes, and to 90 m elsewhere.
func IsWater(lon, lat float64) bool {
	p := loadPlaces()
	x, y := (lon-gridWest)*nearPer, (lat-gridSouth)*nearPer
	if x >= 0 && y >= 0 && x < nearW && y < nearH {
		if k := p.near[int(y)*nearW+int(x)]; k > 0 {
			for s := p.Sites[k-1]; s != nil; s = s.also {
				e, n := (lon-s.Lon)*s.kx, (lat-s.Lat)*s.ky
				if math.Hypot(e, n) < s.Radius {
					return s.wet(e, n)
				}
			}
		}
	}
	return ground().isWater(lon, lat)
}

// lakeLevel is the height of inland water, or 0 for the sea.
func lakeLevel(lon, lat float64) float64 {
	return loadPlaces().lake[int((lat-gridSouth)*20)*320+int((lon-gridWest)*20)]
}
