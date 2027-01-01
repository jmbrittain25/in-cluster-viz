package render

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// Focus is an entity of the fusion that the map is about: what belongs to it is
// drawn at full strength and the rest dimmed.
type Focus struct {
	Items  []store.Item    // every file tied to it, over its whole life
	Tied   map[string]bool // their IDs
	Tracks map[string]bool // its fused track and the tracker's tracks of its parts
}

// dim is how strong the rest of the map stays beside an entity in focus.
const dim = 0.25

// FusedColor is the band of a fused path: a pale tone of the domain's colour.
func FusedColor(c raster.RGB) raster.RGB {
	pale := func(v uint8) uint8 { return uint8((int(v)*3 + 255*2) / 5) }
	return raster.RGB{R: pale(c.R), G: pale(c.G), B: pale(c.B)}
}

// fusedTrails draws the past of the fusion's own tracks as a wide soft band, so
// that the tracker's thinner tracks show inside it.
func (f *frame) fusedTrails(s *Scene) {
	for i := range s.FusedTrails {
		t := &s.FusedTrails[i]
		if len(t.Lon) < 2 {
			continue
		}
		pts := f.path(len(t.Lon), func(i int) (float64, float64) { return t.Lon[i], t.Lat[i] })
		end, span := s.At.UnixMilli(), max(1, s.Back.Milliseconds())
		band := func(i int) int { return int(min(3, max(0, (end-t.T[i])*4/span))) }
		col := FusedColor(KindColor[t.Kind])
		sel := s.Focus != nil && s.Focus.Tracks[t.ID]
		w, al := 5.0, 0.3
		if sel {
			w, al = 7, 0.45
		}
		for i := 0; i < len(pts)-1; {
			b := band(i + 1)
			j := i + 1
			for j < len(pts)-1 && band(j+1) == b {
				j++
			}
			f.line(thin(pts[i:j+1]), raster.Stroke{Width: w, Color: col, Alpha: al * Fade[b]})
			i = j
		}
	}
}

// fusedIcons marks where each fused entity is: a ring in the colour of its
// domain, around where the tracker's own symbol would be.
func (f *frame) fusedIcons(s *Scene) {
	size := iconSize(f.zoom)
	W, H := float64(f.c.W), float64(f.c.H)
	inView := 0
	for i := range s.Fused {
		f.at(s.Fused[i].Lon, s.Fused[i].Lat, 0, func(x, y float64) {
			if x < W {
				inView++
			}
		})
	}
	labels := s.Labels && inView <= 40
	for i := range s.Fused {
		t := &s.Fused[i]
		sel := s.SelKind == "entity" && s.SelID == t.ID || s.Focus != nil && s.Focus.Tracks[t.ID]
		col := KindColor[t.Kind]
		f.at(t.Lon, t.Lat, 60, func(x, y float64) {
			r := size + 3.5
			if sel {
				r = math.Max(size, 5) + 5
			}
			f.c.Line(raster.EllipsePoints(x, y, r, r, 0, 32), raster.Stroke{Width: 3.6, Color: Halo, Alpha: 0.7})
			f.c.Line(raster.EllipsePoints(x, y, r, r, 0, 32), raster.Stroke{Width: 1.6, Color: FusedColor(col), Alpha: 1})
			if sel {
				f.c.Line(raster.EllipsePoints(x, y, r+4, r+4, 0, 36), raster.Stroke{Width: 1.6, Color: Selected, Alpha: 1})
			}
			f.c.Disc(x, y, 1.6, FusedColor(col), 1)
			if (labels && x > 0 && x < W && y > 0 && y < H) || sel {
				f.label(label{text: t.Title(), x: x + r + 4, y: y - r + 2, size: 11, col: FusedColor(col), rank: first(sel, byTrack)})
			}
		})
	}
}

// focus draws, over a dimmed map, every file of the entity in focus. Those
// measured after the selected time, which only what is known now holds, are
// fainter.
func (f *frame) focus(s *Scene) {
	f.write()
	f.labels = nil
	f.c.Fade(dim)
	b := *s
	b.Items, b.Bright, b.SelKind, b.SelID = s.Focus.Items, true, s.SelKind, s.SelID
	f.items(&b)
	var mine, fused []store.Track
	for _, t := range s.Tracks {
		if s.Focus.Tracks[t.ID] {
			mine = append(mine, t)
		}
	}
	for _, t := range s.Fused {
		if s.Focus.Tracks[t.ID] {
			fused = append(fused, t)
		}
	}
	b.Tracks, b.Fused, b.Actual = mine, fused, nil
	b.FusedTrails = nil
	for _, t := range s.FusedTrails {
		if s.Focus.Tracks[t.ID] {
			b.FusedTrails = append(b.FusedTrails, t)
		}
	}
	f.fusedTrails(&b)
	f.fusedIcons(&b)
	f.tracks(&b)
}
