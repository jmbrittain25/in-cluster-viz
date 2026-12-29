package store

import (
	"math/rand"
	"testing"
)

// Every cell the view touches must be covered, and little else.
func TestCover(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 400; i++ {
		lv := uint(9 + r.Intn(16))
		world := int64(1) << lv
		v := View{Level: lv, X0: r.Int63n(2*world) - world, Y0: r.Int63n(world) - 100, W: 1 + r.Intn(1920), H: 1 + r.Intn(1080)}
		rs := v.cover()
		if len(rs) > 120 {
			t.Fatalf("%+v: %d ranges", v, len(rs))
		}
		for k := 0; k < 200; k++ {
			px, py := v.X0+r.Int63n(int64(v.W)), v.Y0+r.Int63n(int64(v.H))
			if py < 0 || py >= world {
				continue
			}
			px = ((px % world) + world) % world
			mx := uint32(px<<(32-lv)) | uint32(r.Int63n(1<<(32-lv)))
			my := uint32(py<<(32-lv)) | uint32(r.Int63n(1<<(32-lv)))
			c := morton(mx>>16, my>>16)
			ok := false
			for _, q := range rs {
				ok = ok || (c >= q.lo && c <= q.hi)
			}
			if !ok {
				t.Fatalf("%+v misses pixel %d,%d", v, px, py)
			}
		}
	}
	// A map tile is exactly one range.
	if rs := (View{Level: 14, X0: 7 * 512, Y0: 11 * 512, W: 512, H: 512}).cover(); len(rs) != 1 || rs[0].hi-rs[0].lo+1 != 1<<(2*(16-5)) {
		t.Errorf("tile cover %v", rs)
	}
}
