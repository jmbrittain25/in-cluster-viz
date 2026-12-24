package ingest

import (
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

func TestChangedTasks(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	good := func(id string) wire.Task {
		return wire.Task{ID: id, Polygon: [][2]float64{{0, 0}, {1, 0}, {1, 1}}, Start: now, End: now.Add(time.Hour), Updated: now}
	}
	noStart, line, off, ahead, silent := good("no-start"), good("line"), good("off"), good("ahead"), good("silent")
	noStart.Start = time.Time{}
	line.Polygon = line.Polygon[:2]
	off.Polygon = [][2]float64{{0, 0}, {1, 95}, {1, 1}}
	ahead.Updated = now.AddDate(20, 0, 0)
	silent.Updated = time.Time{}

	var p plan
	all := []wire.Task{noStart, good("a"), line, off, ahead, silent}
	poll := func() (ids []string) {
		for _, c := range p.changed(all, now) {
			ids = append(ids, c.ID)
			if c.Updated.IsZero() {
				t.Errorf("%s has no update time", c.ID)
			}
		}
		p.keep(all, now)
		return
	}
	if got := poll(); len(got) != 3 || got[0] != "a" || got[1] != "ahead" || got[2] != "silent" {
		t.Errorf("first poll: %v", got)
	}
	if !p.since.Equal(now) {
		t.Errorf("asks for changes since %v", p.since)
	}
	if got := poll(); len(got) != 0 {
		t.Errorf("nothing changed, got %v", got)
	}
	all[5].Status = "cancelled"
	if got := poll(); len(got) != 1 || got[0] != "silent" {
		t.Errorf("one changed, got %v", got)
	}
}
