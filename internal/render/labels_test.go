package render

import (
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/raster"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// A square of the map that n tasks cover, and how strong the fill is there.
func strength(n int) uint8 {
	c := raster.New(256, 256)
	s := &Scene{}
	for i := 0; i < n; i++ {
		t := Task{Phase: Active}
		t.Polygon = [][2]float64{{-60, -60}, {60, -60}, {60, 60}, {-60, 60}}
		s.Tasks = append(s.Tasks, t)
	}
	Overlay(c, store.View{Level: 8, W: 256, H: 256}, s)
	return c.Pix[(128*256+128)*4+3]
}

func TestOverlappingTasksLeaveTheMapVisible(t *testing.T) {
	one, two, many := strength(1), strength(2), strength(500)
	if one < 38 || one > 43 {
		t.Errorf("one task has strength %d of 255, want about 41", one)
	}
	if two <= one {
		t.Errorf("two tasks (%d) look no stronger than one (%d)", two, one)
	}
	if many > 84 {
		t.Errorf("500 tasks have strength %d of 255, want at most a third", many)
	}
}

func TestLabelsKeepClear(t *testing.T) {
	c := raster.New(256, 256)
	f := &frame{c: c}
	f.label(label{text: "Second", x: 60, y: 100, size: 12, rank: byActive})
	f.label(label{text: "First", x: 50, y: 100, size: 12, rank: byTrack})
	f.label(label{text: "Selected", x: 55, y: 102, size: 12, rank: bySelected})
	f.label(label{text: "Elsewhere", x: 50, y: 200, size: 12, rank: byUpcoming})
	if got := f.write(); got != 2 {
		t.Errorf("wrote %d labels, want the selected one and the one with room", got)
	}
}

// A warning is drawn beside what it is about, and labels keep clear of it.
func TestWarningMark(t *testing.T) {
	v := store.View{Level: 8, W: 256, H: 256}
	c := raster.New(256, 256)
	Overlay(c, v, &Scene{Warnings: []Warning{{}}}) // at 0°, 0°: the middle
	if got := c.Pix[(131*256+131)*4:][:4]; got[0] < 200 || got[1] < 120 || got[2] > 90 || got[3] < 250 {
		t.Errorf("no amber in the middle: %v", got)
	}
	f := &frame{c: c, v: v, world: float64(v.World())}
	f.warnings(&Scene{Warnings: []Warning{{}}})
	f.label(label{text: "Under it", x: 120, y: 132, size: 11, rank: byTrack})
	f.label(label{text: "Clear of it", x: 150, y: 132, size: 11, rank: byTrack})
	if got := f.write(); got != 1 {
		t.Errorf("wrote %d labels, want the one that covers no warning", got)
	}
}
