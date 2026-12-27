package sigint

import (
	"math"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// Names of the kinds of emitter, as they stand in emitter_types.
const (
	MarineX           = "marine_navigation_radar_x"
	MarineS           = "marine_navigation_radar_s"
	SmallBoatRadar    = "small_boat_radar"
	NavalSurveillance = "naval_surveillance_radar"
	TrackingRadar     = "tracking_radar"
	AirSurveillance   = "mobile_air_surveillance_radar"
	WeatherRadar      = "airborne_weather_radar"
	PulseDoppler      = "airborne_pulse_doppler_radar"
	Altimeter         = "radar_altimeter"
	Transponder       = "transponder_1090"
	MarineVoice       = "marine_vhf_voice"
	AirVoice          = "airband_voice"
	LandMobile        = "land_mobile_radio"
	TacticalRadio     = "tactical_vhf_radio"
	LSatcom           = "l_band_satellite_terminal"
	AssetTerminal     = "asset_tracking_terminal"
	KuSatcom          = "ku_band_satellite_terminal"
	Datalink          = "drone_datalink"
)

// Type is what the signals analysts know about one kind of emitter. The ranges
// are wider than what the simulation holds, and some overlap: then more than one
// kind fits. It is general knowledge, so a tracker may use it too.
type Type struct {
	Name     string
	Platform string // where such emitters are: maritime, air, ground or any
	Prior    float64
	Freq     [][2]float64 // MHz
	PRI      [2]float64   // us; zero for no pulses
	PW       [2]float64   // us
	BW       [2]float64   // MHz
	PRIType  map[string]float64
	Scan     map[string]float64
	Period   [2]float64 // s
}

type share = map[string]float64

var Library = []Type{
	{MarineX, "maritime", 0.20, [][2]float64{{9340, 9480}}, [2]float64{250, 2200}, [2]float64{0.05, 1.3}, [2]float64{0.8, 25}, share{"constant": 0.65, "jitter": 0.33, "stagger": 0.02}, share{"circular": 0.99, "none": 0.01}, [2]float64{1.2, 3.2}},
	{MarineS, "maritime", 0.15, [][2]float64{{2900, 3100}}, [2]float64{250, 2200}, [2]float64{0.05, 1.3}, [2]float64{0.8, 25}, share{"constant": 0.65, "jitter": 0.33, "stagger": 0.02}, share{"circular": 0.99, "none": 0.01}, [2]float64{1.9, 3.2}},
	{SmallBoatRadar, "maritime", 0.08, [][2]float64{{9340, 9480}}, [2]float64{330, 2200}, [2]float64{0.06, 1.1}, [2]float64{1, 20}, share{"constant": 0.96, "jitter": 0.04}, share{"circular": 0.99, "none": 0.01}, [2]float64{1.2, 2.8}},
	{NavalSurveillance, "maritime", 0.02, [][2]float64{{2800, 3400}, {5400, 5900}}, [2]float64{350, 2300}, [2]float64{0.8, 40}, [2]float64{0.8, 6}, share{"constant": 0.1, "jitter": 0.1, "stagger": 0.8}, share{"circular": 1}, [2]float64{1.8, 7}},
	{TrackingRadar, "maritime", 0.003, [][2]float64{{8500, 10000}}, [2]float64{80, 300}, [2]float64{0.2, 1.5}, [2]float64{0.8, 6}, share{"constant": 0.3, "jitter": 0.6, "stagger": 0.1}, share{"track": 1}, [2]float64{}},
	{AirSurveillance, "ground", 0.02, [][2]float64{{2700, 3100}}, [2]float64{900, 4500}, [2]float64{8, 100}, [2]float64{0.8, 4}, share{"constant": 0.15, "jitter": 0.05, "stagger": 0.8}, share{"circular": 1}, [2]float64{4.5, 13}},
	{WeatherRadar, "air", 0.08, [][2]float64{{9320, 9400}}, [2]float64{600, 3000}, [2]float64{1, 25}, [2]float64{0.2, 1.4}, share{"constant": 0.75, "jitter": 0.02, "stagger": 0.23}, share{"sector": 1}, [2]float64{5, 10}},
	{PulseDoppler, "air", 0.01, [][2]float64{{8500, 10500}}, [2]float64{3, 140}, [2]float64{0.5, 8}, [2]float64{0.5, 4}, share{"constant": 0.45, "jitter": 0.1, "stagger": 0.45}, share{"sector": 0.8, "track": 0.2}, [2]float64{2, 8}},
	{Altimeter, "air", 0.005, [][2]float64{{4200, 4400}}, [2]float64{}, [2]float64{}, [2]float64{60, 170}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{Transponder, "air", 0.15, [][2]float64{{1087, 1093}}, [2]float64{10e3, 200e3}, [2]float64{0.4, 0.6}, [2]float64{2, 3.5}, share{"jitter": 1}, share{"none": 1}, [2]float64{}},
	{MarineVoice, "maritime", 0.10, [][2]float64{{156, 162.05}}, [2]float64{}, [2]float64{}, [2]float64{0.01, 0.02}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{AirVoice, "air", 0.06, [][2]float64{{118, 137}}, [2]float64{}, [2]float64{}, [2]float64{0.005, 0.01}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{LandMobile, "ground", 0.03, [][2]float64{{148, 160}, {440, 470}}, [2]float64{}, [2]float64{}, [2]float64{0.008, 0.016}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{TacticalRadio, "ground", 0.02, [][2]float64{{30, 88}}, [2]float64{}, [2]float64{}, [2]float64{0.018, 0.03}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{LSatcom, "any", 0.08, [][2]float64{{1626.5, 1660.5}}, [2]float64{}, [2]float64{}, [2]float64{0.05, 0.4}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{AssetTerminal, "any", 0.03, [][2]float64{{1626.5, 1660.5}}, [2]float64{}, [2]float64{}, [2]float64{0.002, 0.02}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{KuSatcom, "any", 0.05, [][2]float64{{14000, 14500}}, [2]float64{}, [2]float64{}, [2]float64{0.3, 8}, share{"none": 1}, share{"none": 1}, [2]float64{}},
	{Datalink, "air", 0.02, [][2]float64{{5030, 5091}, {14350, 15400}}, [2]float64{}, [2]float64{}, [2]float64{0.02, 12}, share{"none": 1}, share{"none": 1}, [2]float64{}},
}

// TypeOf returns the library entry of a name, or nil.
func TypeOf(name string) *Type {
	for i := range Library {
		if Library[i].Name == name {
			return &Library[i]
		}
	}
	return nil
}

// within is the log density of a value under a flat range whose edges fall off
// as a Gaussian of width soft.
func within(x, lo, hi, soft float64) float64 {
	d := max(lo-x, x-hi, 0) / soft
	return -math.Log(hi-lo+soft*math.Sqrt(2*math.Pi)) - d*d/2
}

func withinLog(x float64, r [2]float64, soft float64) float64 {
	if x <= 0 || r[0] <= 0 {
		return math.Log(1e-3)
	}
	return within(math.Log(x), math.Log(r[0]), math.Log(r[1]), soft)
}

// guess weighs every kind in the library by how well it explains what was
// measured: Bayes with flat ranges. Only the measurement goes in.
func guess(p *feed.SignalParams) []feed.Guess {
	const miss = 0.003 // the chance of a pattern that the library does not list
	logs := make([]float64, len(Library))
	best := math.Inf(-1)
	for i := range Library {
		t := &Library[i]
		l, f := math.Log(t.Prior), math.Inf(-1)
		for _, r := range t.Freq {
			f = max(f, within(p.Frequency, r[0], r[1], 0.002*r[0]+p.FrequencySigma)-math.Log(float64(len(t.Freq))))
		}
		l += f + math.Log(t.PRIType[p.PRIType]+miss) + withinLog(p.Bandwidth, t.BW, 0.15)
		if p.PRI > 0 && t.PRI[0] > 0 {
			l += withinLog(p.PRI, t.PRI, 0.08) + withinLog(p.PulseWidth, t.PW, 0.15)
		} else if (p.PRI > 0) != (t.PRI[0] > 0) {
			l += math.Log(miss)
		}
		if p.ScanType != "unknown" {
			l += math.Log(t.Scan[p.ScanType] + miss)
			if p.ScanPeriod > 0 {
				l += withinLog(p.ScanPeriod, t.Period, 0.08)
			}
		}
		logs[i] = l
		best = max(best, l)
	}
	sum := 0.0
	for i := range logs {
		logs[i] = math.Exp(logs[i] - best)
		sum += logs[i]
	}
	var out []feed.Guess
	for i, v := range logs {
		if v /= sum; v >= 0.01 {
			out = append(out, feed.Guess{Name: Library[i].Name, Prob: round(v, 3)})
		}
	}
	slices.SortStableFunc(out, func(a, b feed.Guess) int {
		if a.Prob > b.Prob {
			return -1
		} else if a.Prob < b.Prob {
			return 1
		}
		return 0
	})
	return out
}

// round keeps files short: digits after the point.
func round(x float64, digits int) float64 {
	k := math.Pow(10, float64(digits))
	return math.Round(x*k) / k
}
