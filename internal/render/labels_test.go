package render

import (
	"strconv"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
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

// How strong one bearing is, among n of them, at a place that only it crosses.
func bearing(n int, selected bool) (most uint8) {
	c := raster.New(256, 256)
	s := &Scene{}
	for i := range n {
		m := store.Item{Feed: feed.Signals, ID: strconv.Itoa(i), Level: "bearing"}
		m.Shape.Line = [][2]float64{{-150, 40}, {-110, 40}}
		if i == 0 {
			m.Shape.Line = [][2]float64{{-20, 0}, {20, 0}}
		}
		s.Items = append(s.Items, m)
	}
	if selected {
		s.SelKind, s.SelID = "item", "0"
	}
	Overlay(c, store.View{Level: 8, W: 256, H: 256}, s)
	for y := 126; y <= 130; y++ { // the equator is halfway down
		most = max(most, c.Pix[(y*256+128)*4+3])
	}
	return most
}

func TestManyBearingsFade(t *testing.T) {
	one, many := bearing(1, false), bearing(200, false)
	if one == 0 || int(many)*3 > int(one) {
		t.Errorf("a bearing among 200 has strength %d of 255, alone %d", many, one)
	}
	if got := bearing(200, true); got < one {
		t.Errorf("the selected one has strength %d, want at least %d", got, one)
	}
}

// How strong a cross of the truth is, at 0°, 0°, among n objects that show.
func cross(n int) uint8 {
	c := raster.New(256, 256)
	s := &Scene{Truth: []Object{{}}}
	for range n - 1 {
		s.Truth = append(s.Truth, Object{Lon: 90, Lat: 40})
	}
	Overlay(c, store.View{Level: 8, W: 256, H: 256}, s)
	return c.Pix[(128*256+128)*4+3]
}

func TestManyCrossesOfTheTruthFade(t *testing.T) {
	few, many := cross(crowdOfTruth), cross(crowdOfTruth+1)
	if few < 240 || int(few)-int(many) < 30 {
		t.Errorf("strength %d of %d and %d of one more, want full and less", few, crowdOfTruth, many)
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
