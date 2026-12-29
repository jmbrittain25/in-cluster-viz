package ingest

import "testing"

func TestByDay(t *testing.T) {
	const day = 86_400_000
	at := func(v *int64) int64 { return *v }
	var got []int
	for _, part := range byDay([]int64{5*day - 2, 5*day - 1, 5 * day, 5*day + 1, 5*day + 2, 4 * day}, at) {
		got = append(got, len(part))
	}
	if len(got) != 3 || got[0] != 2 || got[1] != 3 || got[2] != 1 {
		t.Errorf("runs of %v", got)
	}
	if byDay(nil, at) != nil {
		t.Error("nothing should give nothing")
	}
}
