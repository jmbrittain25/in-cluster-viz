package geo

import "testing"

func TestBox(t *testing.T) {
	view := Box{170, 200, -10, 10} // across the date line
	for _, c := range []struct {
		path Box
		want bool
	}{
		{Box{175, 176, 0, 1}, true},
		{Box{-170, -165, 0, 1}, true},
		{Box{-150, -140, 0, 1}, false},
		{Box{160, 169, 0, 1}, false},
		{Box{160, 171, 0, 1}, true},
		{Box{175, 176, 11, 12}, false},
		{Box{-179, 179, 0, 1}, true},
		{NoBox(), false},
	} {
		if got := view.MayShow(c.path); got != c.want {
			t.Errorf("%v: %v", c.path, got)
		}
	}
	if world := (Box{-200, 400, -85, 85}); !world.MayShow(Box{-90, -89, 0, 0}) {
		t.Error("the whole world shows everything")
	}
	if g := view.Grow(3); !g.MayShow(Box{167, 168, 0, 0}) || g.MayShow(Box{160, 166, 0, 0}) {
		t.Errorf("grown to %v", g)
	}
}
