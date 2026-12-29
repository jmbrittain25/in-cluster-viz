package memory

import "testing"

func TestParse(t *testing.T) {
	for s, want := range map[string]int64{"2147483648\n": 2 << 30, "max\n": 0, "9223372036854771712\n": 0, "": 0} {
		if got := parse(s); got != want {
			t.Errorf("%q: %d", s, got)
		}
	}
}
