package store

import (
	"slices"
	"testing"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

func TestExpand(t *testing.T) {
	bucket := map[string][]string{
		"archive/live/":            {"archive/live/2026-12-23/", "archive/live/2026-12-24/"},
		"archive/live/2026-12-23/": {"archive/live/2026-12-23/measurements/"},
		"runs/":                    {"runs/2026-12-23/", "runs/notes/"},
	}
	for prefix, want := range map[string][]string{
		"archive/live":                         {"archive/live/2026-12-23", "archive/live/2026-12-24"},
		"archive/live/2026-12-23":              {"archive/live/2026-12-23"},
		"archive/live/{2026-12-23,2026-12-24}": {"archive/live/2026-12-23", "archive/live/2026-12-24"},
		"archive/live/{a, b,a,}":               {"archive/live/a", "archive/live/b"},
		"runs":                                 {"runs"}, // more than days, so perhaps unrelated
		"none":                                 {"none"},
	} {
		got, err := expand(prefix, func(p string) ([]string, error) { return bucket[p], nil })
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: got %v %v, want %v", prefix, got, err, want)
		}
	}
}

func TestNameFor(t *testing.T) {
	for prefix, want := range map[string]string{
		"scenarios/demo":                       "demo",
		"archive/live":                         "archive-live",
		"archive/live/2026-12-23":              "2026-12-23",
		"archive/live/{2026-12-24,2026-12-23}": "2026-12-23_to_2026-12-24",
	} {
		if got := NameFor(prefix); got != want || !ValidName(got) {
			t.Errorf("%s: got %q, want %q", prefix, got, want)
		}
	}
}

func TestStale(t *testing.T) {
	file := func(key, etag string) map[string][]objstore.Object {
		return map[string][]objstore.Object{"tracks": {{Key: key, ETag: etag}}}
	}
	day := part{files: file("d1/tracks/a", "1")}
	run := part{Mapping: Mapping{Base: "/base/"}, files: file("run/tracks/a", "1")}
	for _, c := range []struct {
		name   string
		parts  []part
		loaded map[string]string
		want   bool
	}{
		{"same", []part{day}, map[string]string{"d1/tracks/a": "1"}, false},
		{"written again", []part{day}, map[string]string{"d1/tracks/a": "0"}, true},
		{"tidied away", []part{day}, map[string]string{"d1/tracks/b": "1"}, false},
		{"no longer from the base", []part{day, run}, map[string]string{"base/tracks/a": "1"}, true},
	} {
		if got := stale(c.parts, c.loaded); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
