package server

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

// flat is a profile of noise with echoes between two bins.
func flat(n, from, to int, noise, echo float32) feed.HRR {
	h := feed.HRR{BinSpacing: 0.5, Noise: float64(noise), Profile: make([]float32, n)}
	for i := range h.Profile {
		h.Profile[i] = noise + float32(i%5) - 2
		if i >= from && i < to {
			h.Profile[i] = echo - float32(i%3)*4
		}
	}
	return h
}

func TestLengthOfAnEcho(t *testing.T) {
	h := flat(400, 100, 180, -10, 20)
	e := standOut(h)
	if e == nil || math.Abs(e.Metres-40) > 1.5 || math.Abs(e.From-50) > 1 {
		t.Fatalf("80 bins of half a metre give %+v", e)
	}
	h.Profile[390] = 15 // a spike far behind the target
	if e := standOut(h); math.Abs(e.Metres-40) > 1.5 {
		t.Errorf("a lone spike 100 m away counts: %+v", e)
	}
	if e := standOut(flat(400, 0, 0, -10, 0)); e != nil {
		t.Errorf("noise alone has a length: %+v", e)
	}
	if standOut(feed.HRR{}) != nil {
		t.Error("an empty profile has a length")
	}
}

// ecef turns variances to the east, north and up into the covariance of a file.
func ecef(lon, lat, ee, nn, uu float64) [6]float64 {
	r := geo.ENU(lon, lat)
	at := func(i, j int) (v float64) {
		for k, x := range []float64{ee, nn, uu} {
			v += r[k][i] * x * r[k][j]
		}
		return v
	}
	return [6]float64{at(0, 0), at(0, 1), at(0, 2), at(1, 1), at(1, 2), at(2, 2)}
}

func TestSummaryOfADetection(t *testing.T) {
	a := &answer{Conf: 0.95, Names: map[string]string{}}
	d := &feed.Detection{Mode: "maritime", RangeRate: 12.3, LookBearing: 92, Grazing: 31, HRR: flat(400, 100, 180, -10, 20)}
	d.Sensor = "MTI-07"
	d.Position = feed.Position{Lon: 33, Lat: 35, Cov: ecef(33, 35, 400, 100, 25)}
	a.describe(d)
	for _, want := range []string{"MTI-07", "moving away at 12.3 m/s", "searched for ships", "to the east", "31° above"} {
		if !strings.Contains(a.Summary, want) {
			t.Errorf("%q does not say %q", a.Summary, want)
		}
	}
	if math.Abs(a.Major-20*2.4477) > 0.1 || math.Abs(a.Minor-10*2.4477) > 0.1 || math.Abs(a.Angle-90) > 0.1 {
		t.Errorf("20 by 10 m east and north give the 95%% ellipse %.1f by %.1f at %.0f", a.Major, a.Minor, a.Angle)
	}
	if _, err := json.Marshal(a); err != nil {
		t.Error(err)
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[string]string{"L band terminal": "an L band terminal", "Marine radar": "a marine radar", "ASR radar": "an ASR radar", "S band radar": "an S band radar", "X band radar": "an X band radar", "C band radar": "a C band radar"} {
		if got := article(lower(in)); got != want {
			t.Errorf("%q becomes %q, not %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"marine_navigation_radar_x": "Marine navigation radar (X band)", "small_boat_radar": "Small boat radar", "": ""} {
		if got := words(in); got != want {
			t.Errorf("%q becomes %q, not %q", in, got, want)
		}
	}
	for d, want := range map[time.Duration]string{3 * time.Second: "3.0 s", 40 * time.Minute: "40 min", 5 * time.Hour: "5.0 h", 72 * time.Hour: "3.0 days"} {
		if got := lasted(d); got != want {
			t.Errorf("%v becomes %q, not %q", d, got, want)
		}
	}
}

func TestNoted(t *testing.T) {
	for _, c := range [][3]string{
		{"signals", "marine_navigation_radar_x pri_halved", "What was heard: a marine navigation radar (X band). The pulse interval came out as half of the true one."},
		{"self_reports", "status_wrong", "The status that it reports is wrong."}, {"mti", "", ""}, {"", "other", ""},
	} {
		if got := noted(c[0], c[1]); got != c[2] {
			t.Errorf("%s %s: %q", c[0], c[1], got)
		}
	}
}

func TestDistanceToABearing(t *testing.T) {
	if d, x, y := toLine(-10, 5, 10, 5); math.Abs(d-5) > 1e-9 || x != 0 || y != 5 {
		t.Errorf("a line 5 away is %v away", d)
	}
	if d, _, _ := toLine(3, 4, 30, 40); math.Abs(d-5) > 1e-9 { // the near end counts
		t.Errorf("a line that begins 5 away is %v away", d)
	}
}

func TestItemsByTime(t *testing.T) {
	at := time.Date(2027, 1, 4, 3, 0, 0, 0, time.UTC)
	q := &request{set: &store.Dataset{Run: true, Status: "running", To: at.Add(time.Hour)}, at: at, back: time.Hour, known: true, layers: map[string]bool{"mti": true, "tracks": true}}
	if f := q.itemFilter(); !f.Known.Equal(at) || f.ByArrival || len(f.Feeds) != 1 {
		t.Errorf("by the time of measurement, what was still on its way stays out: %+v", f)
	}
	q.byArrival = true
	if f := q.itemFilter(); !f.Known.IsZero() || !f.ByArrival {
		t.Errorf("by arrival, everything in the window counts: %+v", f)
	}
}
