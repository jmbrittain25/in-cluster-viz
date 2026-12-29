package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// FullState is an estimated position with its whole local covariance.
type FullState struct {
	T        time.Time
	Lon, Lat float64
	Alt      float32
	Cov      geo.Cov3
}

type TrackState struct {
	ID   string
	Kind wire.Kind
	FullState
	Vel       geo.Vec3 // east, north and up, m/s
	VelCov    geo.Cov3
	Cross     geo.Cov3 // how position and velocity errors go together, see Grown
	Projected []FullState
}

// TrackStates returns the reports for a moment, moved to it if they are up to
// stale old. Like the map, it leaves out what was issued only later: a late file
// lets a tracker say where something was, not where it is. It is what the scorer
// works from.
func (s *Store) TrackStates(ctx context.Context, dataset string, at time.Time, stale time.Duration) ([]TrackState, error) {
	from := at.Add(-stale)
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT track, toUInt8(kind), t, lon, lat, alt, ve, vn, vu, cee, cen, ceu, cnn, cnu, cuu, vee, ven, veu, vnn, vnu, vuu, gee, gen, geu, gnn, gnu, guu,
			proj_t, proj_lon, proj_lat, proj_alt, pee, pen, peu, pnn, pnu, puu
		FROM tracks WHERE dataset = %s AND %s AND t > %s AND t <= %s AND issued <= %[4]s ORDER BY track, t DESC, issued DESC LIMIT 1 BY track`,
		quote(dataset), buckets(from, at), ts(from), ts(at)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrackState
	for rows.Next() {
		var t TrackState
		var k uint8
		var ve, vn, vu float32
		var c, v, g [6]float32
		var pt []time.Time
		var plon, plat []float64
		var palt []float32
		var p [6][]float32
		if err := rows.Scan(&t.ID, &k, &t.T, &t.Lon, &t.Lat, &t.Alt, &ve, &vn, &vu, &c[0], &c[1], &c[2], &c[3], &c[4], &c[5],
			&v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &g[0], &g[1], &g[2], &g[3], &g[4], &g[5], &pt, &plon, &plat, &palt, &p[0], &p[1], &p[2], &p[3], &p[4], &p[5]); err != nil {
			return nil, err
		}
		t.Kind = wire.Kind(k)
		for i := range c {
			t.Cov[i], t.VelCov[i], t.Cross[i] = float64(c[i]), float64(v[i]), float64(g[i])
		}
		t.Vel = geo.Vec3{float64(ve), float64(vn), float64(vu)}
		for i := range pt {
			f := FullState{T: pt[i], Lon: plon[i], Lat: plat[i], Alt: palt[i]}
			for j := range p {
				if i >= len(p[j]) {
					return nil, fmt.Errorf("track %s: projected covariances are incomplete", t.ID)
				}
				f.Cov[j] = float64(p[j][i])
			}
			t.Projected = append(t.Projected, f)
		}
		t.moveTo(at)
		out = append(out, t)
	}
	return out, rows.Err()
}

// moveTo moves a report on to a later moment, by the tracker's own projections
// as far as they go. T stays the time of the report.
func (t *TrackState) moveTo(at time.Time) {
	from, to := t.FullState, t.FullState
	for _, p := range t.Projected {
		to = p
		if !p.T.Before(at) {
			break
		}
		from = p
	}
	report, dt := from.T.Equal(t.T), at.Sub(from.T).Seconds()
	if dt <= 0 {
		t.Lon, t.Lat, t.Alt, t.Cov = from.Lon, from.Lat, from.Alt, from.Cov
		return
	}
	span := to.T.Sub(from.T).Seconds() // 0 after the last projection
	if span > 0 {
		t.Lon, t.Lat = between(from.Lon, from.Lat, to.Lon, to.Lat, dt/span)
		t.Alt = from.Alt + (to.Alt-from.Alt)*float32(dt/span)
	} else {
		t.Lon, t.Lat = geo.Step(from.Lon, from.Lat, t.Vel[0]*dt, t.Vel[1]*dt)
		t.Alt = from.Alt + float32(t.Vel[2]*dt)
	}
	size := func(c geo.Cov3) float64 { return c[0] + c[3] }
	wider := widened(size(from.Cov), size(to.Cov), dt/max(span, dt))
	for i := range t.Cov {
		switch {
		case report:
			t.Cov[i] = Grown(from.Cov[i], t.Cross[i], t.VelCov[i], to.Cov[i], dt, span)
		case span > 0:
			t.Cov[i] = from.Cov[i] + (to.Cov[i]-from.Cov[i])*wider
		default:
			t.Cov[i] = from.Cov[i]
		}
	}
}

// Score is how the tracker did for one domain and look-ahead at one moment.
type Score struct {
	T         time.Time `json:"t"`
	Kind      string    `json:"kind"`
	LeadMin   uint16    `json:"lead"`
	Truth     uint32    `json:"truth"`
	Tracks    uint32    `json:"tracks"`
	Matched   uint32    `json:"matched"`
	Missed    uint32    `json:"missed"`
	False     uint32    `json:"false"`
	Switches  uint32    `json:"switches"`
	ErrMedian float32   `json:"median"`
	ErrP95    float32   `json:"p95"`
	Inside95  float32   `json:"inside95"`
	// The same for velocity, in m/s. Only at look-ahead zero.
	VelMedian   float32 `json:"velMedian"`
	VelInside95 float32 `json:"velInside95"`
}

// ClearScores makes way for a dataset to be scored again, perhaps at other moments.
func (s *Store) ClearScores(ctx context.Context, dataset string) error {
	for _, t := range []string{"scores", "matches", "faults"} {
		if err := s.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE dataset = "+quote(dataset)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SaveScores(ctx context.Context, dataset string, at time.Time, scores []Score, matches []Match, faults []Fault) error {
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO scores")
	if err != nil {
		return err
	}
	for _, x := range scores {
		if err := b.Append(dataset, x.T, x.Kind, x.LeadMin, x.Truth, x.Tracks, x.Matched, x.Missed, x.False, x.Switches, x.ErrMedian, x.ErrP95, x.Inside95, x.VelMedian, x.VelInside95); err != nil {
			return err
		}
	}
	if err := b.Send(); err != nil {
		return err
	}
	if b, err = s.Conn.PrepareBatch(ctx, "INSERT INTO matches"); err != nil {
		return err
	}
	for _, m := range matches {
		if err := b.Append(dataset, at, m.Track, m.Object, m.Err); err != nil {
			return err
		}
	}
	if err := b.Send(); err != nil || len(faults) == 0 {
		return err
	}
	if b, err = s.Conn.PrepareBatch(ctx, "INSERT INTO faults"); err != nil {
		return err
	}
	for _, f := range faults {
		if err := b.Append(dataset, at, f.Fault, f.ID); err != nil {
			return err
		}
	}
	return b.Send()
}

// The ways a tracker can go wrong. The ID of a fault is a track for FalseTrack
// and FarOff, and a true object for the others.
const (
	FarOff     = "error"
	FalseTrack = "false"
	Missed     = "missed"
	Switched   = "switch"
)

type Fault struct {
	Fault string    `json:"fault"`
	ID    string    `json:"id"`
	T     time.Time `json:"t"`     // when to look: at the worst, or at the first
	Value float64   `json:"value"` // metres for FarOff, else the number of scored moments
}

// Worst lists the tracks and objects that did worst in each way.
func (s *Store) Worst(ctx context.Context, dataset string, each int) ([]Fault, error) {
	rows, err := s.Conn.Query(ctx, `SELECT * FROM (
		SELECT 'error' AS fault, track AS id, argMax(t, err) AS at, toFloat64(max(err)) AS value
		FROM matches FINAL WHERE dataset = ? GROUP BY id ORDER BY value DESC, id LIMIT ?
		UNION ALL
		SELECT toString(fault), id, min(t) AS at, toFloat64(count()) AS value
		FROM faults FINAL WHERE dataset = ? GROUP BY fault, id ORDER BY value DESC, id LIMIT ? BY fault
	) ORDER BY fault, value DESC, id`, dataset, each, dataset, each)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Fault{}
	for rows.Next() {
		var f Fault
		if err := rows.Scan(&f.Fault, &f.ID, &f.T, &f.Value); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) Scores(ctx context.Context, dataset string) ([]Score, error) {
	rows, err := s.Conn.Query(ctx, `SELECT t, kind, lead_min, truth, tracks, matched, missed, false_tracks, switches, err_median, err_p95, inside95, vel_median, vel_inside95
		FROM scores FINAL WHERE dataset = ? ORDER BY lead_min, kind, t`, dataset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Score{}
	for rows.Next() {
		var x Score
		if err := rows.Scan(&x.T, &x.Kind, &x.LeadMin, &x.Truth, &x.Tracks, &x.Matched, &x.Missed, &x.False, &x.Switches, &x.ErrMedian, &x.ErrP95, &x.Inside95, &x.VelMedian, &x.VelInside95); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
