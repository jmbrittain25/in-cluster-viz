package kafka

import (
	"testing"

	"github.com/twmb/franz-go/pkg/kadm"
)

func TestWatch(t *testing.T) {
	a, b := kadm.TopicID{1}, kadm.TopicID{2}
	type look struct {
		id    kadm.TopicID
		found bool
	}
	gone := look{}
	for name, c := range map[string]struct {
		looks []look
		want  bool
	}{
		"not made yet":      {[]look{gone, gone, gone, gone, {a, true}}, false},
		"a starting broker": {[]look{{a, true}, gone, gone, {a, true}, gone, gone}, false},
		"lost":              {[]look{{a, true}, gone, gone, gone}, true},
		"replaced":          {[]look{{a, true}, gone, {b, true}, {b, true}}, true},
	} {
		var w watch
		got := false
		for _, l := range c.looks {
			got = w.lost(l.id, l.found)
		}
		if got != c.want {
			t.Errorf("%s: lost=%v", name, got)
		}
	}
}
