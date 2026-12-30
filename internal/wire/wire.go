// Package wire defines the records that cross between systems: the JSON sent
// on Kafka and served by the tasking API, and the Parquet rows kept in S3.
// Times are Unix milliseconds. Positions are WGS84 degrees and metres.
// Velocities and covariances use Earth-fixed axes (metres, seconds).
package wire

import (
	"strconv"
	"time"
)

const (
	TopicMeasurements = "measurements"
	TopicTracks       = "tracks"
	TopicOrbits       = "orbits" // one OMM object a message
)

// Kind is the domain of an object.
type Kind uint8

const (
	Unknown Kind = iota
	Ground
	Maritime
	Air
)

var kindNames = [4]string{"unknown", "ground", "maritime", "air"}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return kindNames[0]
}

func ParseKind(s string) Kind {
	for i, n := range kindNames {
		if n == s {
			return Kind(i)
		}
	}
	return Unknown
}

func (k Kind) MarshalText() ([]byte, error)  { return []byte(k.String()), nil }
func (k *Kind) UnmarshalText(b []byte) error { *k = ParseKind(string(b)); return nil }

// Measurement is one detection. Cov is xx, xy, xz, yy, yz, zz.
type Measurement struct {
	T      int64      `json:"t"`
	Lon    float64    `json:"lon"`
	Lat    float64    `json:"lat"`
	Alt    float32    `json:"alt"`
	Cov    [6]float32 `json:"cov"`
	Kind   Kind       `json:"type"`
	Value  float32    `json:"value"`
	Sensor string     `json:"sensor"`
	Track  string     `json:"track,omitempty"`
}

// AppendJSON encodes without reflection, for high message rates.
func (m *Measurement) AppendJSON(b []byte) []byte {
	f := func(v float64, prec int) { b = strconv.AppendFloat(b, v, 'f', prec, 64) }
	b = append(b, `{"t":`...)
	b = strconv.AppendInt(b, m.T, 10)
	b = append(b, `,"lon":`...)
	f(m.Lon, 7)
	b = append(b, `,"lat":`...)
	f(m.Lat, 7)
	b = append(b, `,"alt":`...)
	f(float64(m.Alt), 1)
	b = append(b, `,"cov":[`...)
	for i, c := range m.Cov {
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendFloat(b, float64(c), 'g', 6, 32)
	}
	b = append(b, `],"type":"`...)
	b = append(b, m.Kind.String()...)
	b = append(b, `","value":`...)
	f(float64(m.Value), 2)
	b = append(b, `,"sensor":`...)
	b = strconv.AppendQuote(b, m.Sensor)
	if m.Track != "" {
		b = append(b, `,"track":`...)
		b = strconv.AppendQuote(b, m.Track)
	}
	return append(b, '}')
}

// State is a position and velocity with its 6x6 covariance. Cov holds the
// upper triangle, row by row, in the order x, y, z, vx, vy, vz.
type State struct {
	T   int64       `json:"t"`
	Lon float64     `json:"lon"`
	Lat float64     `json:"lat"`
	Alt float32     `json:"alt"`
	Vel [3]float32  `json:"vel"`
	Cov [21]float32 `json:"cov"`
}

// Track is one report from the tracker: the current state and its projections.
type Track struct {
	ID     string `json:"track"`
	Issued int64  `json:"issued"`
	Kind   Kind   `json:"type"`
	State
	Projected []State `json:"projected,omitempty"`
}

// Task is one version of a planned collection.
type Task struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Polygon   [][2]float64 `json:"polygon"` // lon, lat; not closed
	Start     time.Time    `json:"start"`
	End       time.Time    `json:"end"`
	Satellite string       `json:"satellite,omitempty"`
	Priority  int          `json:"priority"`
	Status    string       `json:"status"` // planned or cancelled
	Version   int          `json:"version"`
	Updated   time.Time    `json:"updated"`
}

// Sensor gives the fixed field of view of a satellite.
type Sensor struct {
	Satellite  string  `json:"satellite"`
	HalfFOVDeg float64 `json:"half_fov_deg"`
}

// Truth is the exact state of a simulated object. It is written only to S3.
type Truth struct {
	Object     string
	Kind       Kind
	T          int64
	Lon, Lat   float64
	Alt        float32
	VE, VN, VU float32
}

// MeasurementRow is a Measurement as stored in Parquet.
type MeasurementRow struct {
	T      int64   `parquet:"t,timestamp(millisecond),delta"`
	Lon    float64 `parquet:"lon"`
	Lat    float64 `parquet:"lat"`
	Alt    float32 `parquet:"alt"`
	XX     float32 `parquet:"cov_xx"`
	XY     float32 `parquet:"cov_xy"`
	XZ     float32 `parquet:"cov_xz"`
	YY     float32 `parquet:"cov_yy"`
	YZ     float32 `parquet:"cov_yz"`
	ZZ     float32 `parquet:"cov_zz"`
	Kind   string  `parquet:"type,dict"`
	Value  float32 `parquet:"value"`
	Sensor string  `parquet:"sensor,dict"`
	Track  string  `parquet:"track,dict"`
}

func (m *Measurement) Row() MeasurementRow {
	c := m.Cov
	return MeasurementRow{m.T, m.Lon, m.Lat, m.Alt, c[0], c[1], c[2], c[3], c[4], c[5],
		m.Kind.String(), m.Value, m.Sensor, m.Track}
}

// Measurement is the inverse of Row.
func (r *MeasurementRow) Measurement() Measurement {
	return Measurement{T: r.T, Lon: r.Lon, Lat: r.Lat, Alt: r.Alt, Cov: [6]float32{r.XX, r.XY, r.XZ, r.YY, r.YZ, r.ZZ},
		Kind: ParseKind(r.Kind), Value: r.Value, Sensor: r.Sensor, Track: r.Track}
}

// TrackRow is a Track as stored in Parquet. Projections are parallel lists,
// with 3 velocity and 21 covariance numbers for each projected state.
type TrackRow struct {
	Track   string    `parquet:"track,dict"`
	T       int64     `parquet:"t,timestamp(millisecond)"`
	Issued  int64     `parquet:"issued,timestamp(millisecond)"`
	Kind    string    `parquet:"type,dict"`
	Lon     float64   `parquet:"lon"`
	Lat     float64   `parquet:"lat"`
	Alt     float32   `parquet:"alt"`
	Vel     []float32 `parquet:"vel,list"`
	Cov     []float32 `parquet:"cov,list"`
	ProjT   []int64   `parquet:"proj_t,list"`
	ProjLon []float64 `parquet:"proj_lon,list"`
	ProjLat []float64 `parquet:"proj_lat,list"`
	ProjAlt []float32 `parquet:"proj_alt,list"`
	ProjVel []float32 `parquet:"proj_vel,list"`
	ProjCov []float32 `parquet:"proj_cov,list"`
}

func (t *Track) Row() TrackRow {
	r := TrackRow{Track: t.ID, T: t.T, Issued: t.Issued, Kind: t.Kind.String(),
		Lon: t.Lon, Lat: t.Lat, Alt: t.Alt, Vel: t.Vel[:], Cov: t.Cov[:]}
	for i := range t.Projected {
		p := &t.Projected[i]
		r.ProjT = append(r.ProjT, p.T)
		r.ProjLon = append(r.ProjLon, p.Lon)
		r.ProjLat = append(r.ProjLat, p.Lat)
		r.ProjAlt = append(r.ProjAlt, p.Alt)
		r.ProjVel = append(r.ProjVel, p.Vel[:]...)
		r.ProjCov = append(r.ProjCov, p.Cov[:]...)
	}
	return r
}

// TruthRow is a Truth as stored in Parquet.
type TruthRow struct {
	Object string  `parquet:"object,dict"`
	Kind   string  `parquet:"type,dict"`
	T      int64   `parquet:"t,timestamp(millisecond),delta"`
	Lon    float64 `parquet:"lon"`
	Lat    float64 `parquet:"lat"`
	Alt    float32 `parquet:"alt"`
	VE     float32 `parquet:"ve"`
	VN     float32 `parquet:"vn"`
	VU     float32 `parquet:"vu"`
}

func (t *Truth) Row() TruthRow {
	return TruthRow{t.Object, t.Kind.String(), t.T, t.Lon, t.Lat, t.Alt, t.VE, t.VN, t.VU}
}
