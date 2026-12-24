package server

import (
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/render"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

var t0 = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)

func TestCacheKeepsWhatIsUsed(t *testing.T) {
	c := newCache(1000)
	c.put("a", 1, 300, 0)
	c.put("b", 2, 300, 0)
	c.get("a")
	c.put("c", 3, 300, 0)
	if _, ok := c.get("b"); ok {
		t.Error("the least recently used entry stayed")
	}
	if v, ok := c.get("a"); !ok || v != 1 {
		t.Error("a used entry was dropped")
	}
	c.put("a", 4, 300, time.Nanosecond)
	time.Sleep(time.Millisecond)
	if _, ok := c.get("a"); ok {
		t.Error("an expired entry was returned")
	}
}

// Looking ahead from the past must show the plan as it stood then.
func TestTasksAsPlannedThen(t *testing.T) {
	task := wire.Task{ID: "a", Start: t0.Add(2 * time.Hour), End: t0.Add(3 * time.Hour), Status: "planned", Updated: t0}
	moved, gone := task, task
	moved.Start, moved.End, moved.Updated = t0.Add(4*time.Hour), t0.Add(5*time.Hour), t0.Add(time.Hour)
	gone.Status, gone.Updated = "cancelled", t0.Add(90*time.Minute)
	p := &plan{ids: []string{"a"}, tasks: map[string][]wire.Task{"a": {task, moved, gone}}}
	see := func(at time.Time, actual bool) *render.Task {
		if ts := p.tasksAt(at, time.Hour, 24*time.Hour, actual); len(ts) == 1 {
			return &ts[0]
		}
		return nil
	}
	if see(t0.Add(-time.Second), false) != nil {
		t.Error("shown before it was planned")
	}
	if g := see(t0.Add(time.Minute), false); g == nil || !g.Start.Equal(task.Start) || g.Phase != render.Upcoming {
		t.Errorf("first plan: %+v", g)
	}
	if g := see(t0.Add(70*time.Minute), false); g == nil || !g.Start.Equal(moved.Start) {
		t.Errorf("moved plan: %+v", g)
	}
	if see(t0.Add(2*time.Hour), false) != nil {
		t.Error("shown after it was cancelled")
	}
	if see(t0.Add(time.Minute), true) != nil {
		t.Error("what really happened includes a cancelled task")
	}
}

func TestMoveToMeetsProjections(t *testing.T) {
	tr := store.Track{T: t0, VE: 200, EE: 1e4, NN: 1e4, VEE: 1, VNN: 1, Projected: []store.Projection{
		{T: t0.Add(5 * time.Minute), Lon: 0.5, EE: 2e5, NN: 2e5}, {T: t0.Add(10 * time.Minute), Lon: 1, EE: 9e5, NN: 9e5}}}
	at := func(d time.Duration) store.Track { x := tr; moveTo(&x, t0.Add(d)); return x }
	if x := at(0); x.Lon != 0 || x.EE != 1e4 {
		t.Errorf("at the report: %+v", x)
	}
	if x := at(5 * time.Minute); math.Abs(x.Lon-0.5) > 1e-9 || math.Abs(float64(x.EE)-2e5) > 1 {
		t.Errorf("at the first projection: %v %v", x.Lon, x.EE)
	}
	if x := at(7*time.Minute + 30*time.Second); math.Abs(x.Lon-0.75) > 1e-6 {
		t.Errorf("between projections: %v", x.Lon)
	}
	if a, b := at(time.Minute), at(2*time.Minute); !(a.EE > 1e4 && b.EE > a.EE && b.EE < 1e5) {
		t.Errorf("uncertainty should grow slowly at first: %v %v", a.EE, b.EE)
	}
	if x := at(20 * time.Minute); x.Lon <= 1 {
		t.Errorf("past the last projection: %v", x.Lon)
	}
}
