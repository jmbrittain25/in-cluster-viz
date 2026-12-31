package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

func versions(fs []feed.Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, fmt.Sprintf("%s%d", f.ID, f.Version))
	}
	return strings.Join(out, " ")
}

// What is shown at a selected time is what had been said by then, each finding
// in its last version, the newest first.
func TestFindingsAsOfATime(t *testing.T) {
	q := &quality{findings: []feed.Finding{ // as the database gives them
		{ID: "a", Version: 1, Issued: t0.Add(time.Minute), Kind: feed.CopiedID},
		{ID: "a", Version: 2, Issued: t0.Add(3 * time.Minute), Kind: feed.CopiedID, Withdrawn: true},
		{ID: "b", Version: 1, Issued: t0.Add(2 * time.Minute), Kind: feed.FalsePosition},
	}}
	for _, c := range []struct {
		after     time.Duration
		all, open string
	}{
		{0, "", ""},
		{2 * time.Minute, "b1 a1", "b1 a1"},
		{4 * time.Minute, "a2 b1", "b1"}, // the first has been taken back
	} {
		at := t0.Add(c.after)
		if got := versions(q.at(at)); got != c.all {
			t.Errorf("after %v: %q, want %q", c.after, got, c.all)
		}
		if got := versions(q.open(at)); got != c.open {
			t.Errorf("after %v: %q open, want %q", c.after, got, c.open)
		}
	}
}

func TestWhatIsDoubtedIsMarked(t *testing.T) {
	for a, want := range map[string]string{"AIS:237000001": "237000001", "ADS-B/4C0F00": "4C0F00", "237000001": "237000001", "": ""} {
		if got := bare(a); got != want {
			t.Errorf("bare(%q) = %q, want %q", a, got, want)
		}
	}
	tracks := []store.Track{
		{ID: "T1", Note: store.TrackNote{Addresses: []string{"AIS:111"}}},
		{ID: "T2", Note: store.TrackNote{Addresses: []string{"ADS-B/222"}}},
	}
	items := []store.Item{
		{ID: "old", Feed: feed.SelfReports, Address: "222", Collected: t0},
		{ID: "new", Feed: feed.SelfReports, Address: "222", Collected: t0.Add(time.Minute)},
		{ID: "other", Feed: feed.SelfReports, Address: "333", Collected: t0},
		{ID: "echo", Feed: feed.MTI, Collected: t0},
	}
	got := flag([]feed.Finding{
		{ID: "of-the-track", Kind: feed.FalsePosition, Entity: "T1", Source: "999"},
		{ID: "of-the-address", Kind: feed.CopiedID, Entity: "gone", Source: "AIS/222"},
		{ID: "of-the-file", Kind: feed.FalseType, Source: "444", Files: []string{"echo"}},
		{ID: "of-nothing-here", Kind: feed.IDChange, Source: "555", Lon: 1, Lat: 2},
		{ID: "of-a-sensor", Kind: feed.SensorOff, Source: "MTI-07", Files: []string{"echo"}},
	}, tracks, items)
	ids := func(fs []*feed.Finding) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.ID)
		}
		return out
	}
	for _, c := range []struct {
		what      string
		got, want []string
	}{
		{"track T1", ids(got.tracks["T1"]), []string{"of-the-track"}},
		{"track T2", ids(got.tracks["T2"]), []string{"of-the-address"}},
		{"the newest report", ids(got.items["new"]), []string{"of-the-address"}},
		{"an older report", ids(got.items["old"]), nil},
		{"the report of another", ids(got.items["other"]), nil},
		{"a file that a finding names", ids(got.items["echo"]), []string{"of-the-file"}},
		{"places", ids(got.places), []string{"of-nothing-here"}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %v, want %v", c.what, c.got, c.want)
		}
	}
	// A doubt about a sensor or a classifier marks nothing on the map.
	if len(got.tracks) != 2 {
		t.Errorf("tracks marked: %v", got.tracks)
	}
}

func TestTrustOfAFeedAsOfATime(t *testing.T) {
	history := []feed.TrustAt{
		{T: t0, Feed: feed.SelfReports, Claim: feed.ClaimPosition, Trust: 0.9},
		{T: t0.Add(30 * time.Minute), Feed: feed.SelfReports, Claim: feed.ClaimPosition, Trust: 0.5},
		{T: t0.Add(15 * time.Minute), Feed: feed.SelfReports, Claim: feed.ClaimPosition, Trust: 0.7},
	}
	then := &feed.TrustFile{Updated: t0.Add(30 * time.Minute), Feeds: []feed.Trust{
		{Feed: feed.SelfReports, Claim: feed.ClaimIdentity, Trust: 0.8},
		{Feed: feed.MTI, Claim: feed.ClaimClass, Trust: 0.6},
	}}
	show := func(at time.Duration) string {
		var out []string
		for _, t := range feedTrust(history, then, t0.Add(at)) {
			out = append(out, fmt.Sprintf("%s %s %g", t.Feed, t.Claim, t.Trust))
		}
		return strings.Join(out, ", ")
	}
	// What is said of claims without history was not known before it was said.
	if got, want := show(20*time.Minute), "self_reports position 0.7"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := show(40*time.Minute), "mti class 0.6, self_reports position 0.5, self_reports identity 0.8"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// The truth says whether a finding is right, only partly or not at all.
func TestVerdicts(t *testing.T) {
	q := &quality{
		lies: []feed.Lie{
			{Entity: "E-1", Kind: feed.CopiedID, From: t0, Address: "111", Own: "999", Victim: "E-2"},
			{Entity: "E-3", Kind: feed.FalsePosition, From: t0.Add(time.Hour), Address: "333", East: 500},
		},
		offsets:   []feed.SensorOffset{{Feed: feed.Signals, Sensor: "S-1", East: 100, North: -50}},
		knowsLies: true, knowsOffsets: true,
	}
	a := &about{entities: map[string]feed.Entry{"E-1": {ID: "E-1", Name: "Liar", Address: "999"}, "E-2": {ID: "E-2", Name: "Owner", Address: "111"}}}
	early, late := t0.Add(10*time.Minute), t0.Add(2*time.Hour)
	from := map[string][]string{"x1": {"E-1"}}
	for _, c := range []struct {
		f             feed.Finding
		verdict, part string
	}{
		{feed.Finding{Kind: feed.CopiedID, Source: "111", Issued: early}, "right", "Liar (E-1) sends 111, the address of Owner (E-2)."},
		{feed.Finding{Kind: feed.FalsePosition, Source: "111", Issued: early}, "partly", "not this"},
		{feed.Finding{Kind: feed.FalseType, Source: "1", Files: []string{"x1"}, Issued: early}, "partly", "Liar"},
		{feed.Finding{Kind: feed.FalsePosition, Source: "333", Issued: early}, "wrong", "Nothing"}, // it did not lie yet
		{feed.Finding{Kind: feed.FalsePosition, Source: "333", Issued: late}, "right", "500 m east"},
		{feed.Finding{Kind: feed.FalsePosition, Source: "222", Issued: early}, "wrong", "Nothing"},
		{feed.Finding{Kind: feed.SensorOff, Feed: feed.Signals, Source: "S-1", Issued: early}, "right", "100 m east and 50 m south"},
		{feed.Finding{Kind: feed.SensorOff, Feed: feed.Signals, Source: "S-2", Issued: early}, "wrong", "no constant error"},
		{feed.Finding{Kind: feed.Overconfident, Source: "ATR-1", Issued: early}, "unknown", "no record"},
	} {
		got, why := q.verdict(&c.f, from, a)
		if got != c.verdict || !strings.Contains(why, c.part) {
			t.Errorf("%s of %s: %s, %q; want %s with %q", c.f.Kind, c.f.Source, got, why, c.verdict, c.part)
		}
	}
	// A run that keeps no record of what was falsified cannot say that a finding
	// is wrong.
	for _, f := range []feed.Finding{{Kind: feed.FalsePosition, Source: "222"}, {Kind: feed.SensorOff, Feed: feed.Signals, Source: "S-1"}} {
		if got, why := (&quality{}).verdict(&f, nil, a); got != "unknown" || !strings.Contains(why, "no record") {
			t.Errorf("%s without a record: %s, %q; want unknown", f.Kind, got, why)
		}
	}
}

func TestTitlesOfFindings(t *testing.T) {
	for _, c := range []struct {
		f    feed.Finding
		want string
	}{
		{feed.Finding{Kind: feed.CopiedID, Source: "AIS:237000001"}, "Copied address: 237000001"},
		{feed.Finding{Kind: feed.IDChange, Source: "AIS/2", Other: "AIS/1"}, "Changed address: 2, was 1"},
		{feed.Finding{Kind: feed.FalsePosition}, "False position"},
		{feed.Finding{Kind: "something_new", Source: "S"}, "Something new: S"},
	} {
		if got := title(&c.f); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
	fs := []*feed.Finding{{Kind: feed.FalsePosition}, {Kind: feed.FalsePosition}}
	if got, want := kinds(fs, []string{feed.FalsePosition, feed.FalseType}), "false position, false type"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
