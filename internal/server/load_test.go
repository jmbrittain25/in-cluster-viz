package server

import (
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

func TestARecordingLeavesARunItsName(t *testing.T) {
	sets := []store.Dataset{{Name: "demo", Run: true}, {Name: "old"}}
	for _, c := range []struct{ asked, prefix, want string }{
		{"", "scenarios/demo", "demo-recording"},
		{"", "scenarios/old", "old"}, // a recording is loaded anew under its own name
		{"mine", "scenarios/demo", "mine"},
		{"demo", "scenarios/demo", ""}, // asked for, so it is said why not
	} {
		got, err := recordingName(c.asked, c.prefix, sets)
		if got != c.want || (err != nil) != (c.want == "") {
			t.Errorf("recordingName(%q, %q) = %q, %v; want %q", c.asked, c.prefix, got, err, c.want)
		}
	}
}
