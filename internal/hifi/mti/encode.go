package mti

import (
	"math"
	"strconv"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

func round(p *feed.Position) {
	p.Lon, p.Lat, p.Alt = to(p.Lon, 7), to(p.Lat, 7), to(p.Alt, 1)
}

func to(x float64, digits int) float64 {
	k := math.Pow10(digits)
	return math.Round(x*k) / k
}

// writer builds JSON with a fixed number of digits. It is some times faster than
// encoding/json and the files are half as long.
type writer []byte

func (w *writer) key(k string) {
	b := *w
	if n := len(b); b[n-1] != '{' {
		b = append(b, ',')
	}
	*w = append(append(append(b, '"'), k...), '"', ':')
}

func (w *writer) text(k, v string) { w.key(k); *w = strconv.AppendQuote(*w, v) }
func (w *writer) num(k string, v float64, digits int) {
	w.key(k)
	*w = number(*w, v, digits)
}
func (w *writer) time(k string, t time.Time) {
	w.key(k)
	*w = append(t.UTC().AppendFormat(append(*w, '"'), "2006-01-02T15:04:05.000Z07:00"), '"')
}

func (w *writer) list(k string, v []float64, digits int) {
	w.key(k)
	*w = append(*w, '[')
	for i, x := range v {
		if i > 0 {
			*w = append(*w, ',')
		}
		*w = number(*w, x, digits)
	}
	*w = append(*w, ']')
}

func (w *writer) open(k string) { w.key(k); *w = append(*w, '{') }
func (w *writer) close()        { *w = append(*w, '}') }

// number writes a value with at most so many digits after the point.
func number(b []byte, v float64, digits int) []byte {
	return strconv.AppendFloat(b, to(v, digits), 'f', -1, 64)
}

// encode writes a detection as encoding/json would, with rounded numbers.
func encode(d *feed.Detection) []byte {
	w := writer(make([]byte, 0, 1500+7*len(d.HRR.Profile)))
	w = append(w, '{')
	w.text("id", d.ID)
	w.text("feed", d.Feed)
	w.time("collected", d.Collected)
	w.time("available", d.Available)
	w.text("sensor", d.Sensor)
	w.text("mode", d.Mode)
	w.text("dwell", d.Dwell)
	w.open("position")
	w.num("lon", d.Position.Lon, 7)
	w.num("lat", d.Position.Lat, 7)
	w.num("alt", d.Position.Alt, 1)
	w.list("cov_ecef", d.Position.Cov[:], 2)
	w.close()
	w.open("platform")
	w.list("pos_ecef", d.Platform.Pos[:], 1)
	w.list("vel_ecef", d.Platform.Vel[:], 3)
	w.close()
	w.num("range_m", d.Range, 2)
	w.num("range_sigma_m", d.RangeSigma, 2)
	w.num("cross_range_sigma_m", d.CrossSigma, 1)
	w.num("range_rate_mps", d.RangeRate, 3)
	w.num("range_rate_sigma_mps", d.RateSigma, 3)
	w.num("snr_db", d.SNR, 1)
	w.num("rcs_dbsm", d.RCS, 1)
	w.num("rcs_sigma_db", d.RCSSigma, 1)
	w.num("grazing_deg", d.Grazing, 2)
	w.num("bearing_to_radar_deg", d.LookBearing, 2)
	w.num("frequency_hz", d.Frequency, 0)
	w.text("polarization", d.Polarization)
	w.num("dwell_s", d.DwellSeconds, 4)
	w.key("pfa")
	w = strconv.AppendFloat(w, d.FalseAlarmPFA, 'g', -1, 64)
	w.open("hrr")
	w.num("bandwidth_hz", d.HRR.Bandwidth, 0)
	w.num("resolution_m", d.HRR.Resolution, 3)
	w.num("bin_m", d.HRR.BinSpacing, 4)
	w.text("window", d.HRR.Window)
	w.num("ref_bin", d.HRR.RefBin, 1)
	w.num("noise_dbsm", d.HRR.Noise, 1)
	w.key("profile_dbsm")
	w = append(w, '[')
	for i, x := range d.HRR.Profile {
		if i > 0 {
			w = append(w, ',')
		}
		w = number(w, float64(x), 1)
	}
	w = append(w, ']')
	w.close()
	w.close()
	return w
}
