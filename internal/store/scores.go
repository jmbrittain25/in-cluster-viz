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
	Projected []FullState
}

// TrackStates returns the reports for a moment, moved to it if they are up to
// two minutes old. It is what the scorer works from.
func (s *Store) TrackStates(ctx context.Context, dataset string, at time.Time) ([]TrackState, error) {
	from := at.Add(-2 * time.Minute)
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT track, toUInt8(kind), t, lon, lat, alt, ve, vn, vu, cee, cen, ceu, cnn, cnu, cuu,
			proj_t, proj_lon, proj_lat, proj_alt, pee, pen, peu, pnn, pnu, puu
		FROM tracks WHERE dataset = %s AND %s AND t > %s AND t <= %s ORDER BY track, t DESC LIMIT 1 BY track`,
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
		var c [6]float32
		var pt []time.Time
		var plon, plat []float64
		var palt []float32
		var p [6][]float32
		if err := rows.Scan(&t.ID, &k, &t.T, &t.Lon, &t.Lat, &t.Alt, &ve, &vn, &vu, &c[0], &c[1], &c[2], &c[3], &c[4], &c[5],
			&pt, &plon, &plat, &palt, &p[0], &p[1], &p[2], &p[3], &p[4], &p[5]); err != nil {
			return nil, err
		}
		t.Kind = wire.Kind(k)
		for i := range c {
			t.Cov[i] = float64(c[i])
		}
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
		if dt := at.Sub(t.T).Seconds(); dt > 0 {
			t.Lon, t.Lat = geo.Step(t.Lon, t.Lat, float64(ve)*dt, float64(vn)*dt)
			t.Alt += vu * float32(dt)
		}
		out = append(out, t)
	}
	return out, rows.Err()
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
}

func (s *Store) SaveScores(ctx context.Context, dataset string, at time.Time, scores []Score, matches []Match) error {
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO scores")
	if err != nil {
		return err
	}
	for _, x := range scores {
		if err := b.Append(dataset, x.T, x.Kind, x.LeadMin, x.Truth, x.Tracks, x.Matched, x.Missed, x.False, x.Switches, x.ErrMedian, x.ErrP95, x.Inside95); err != nil {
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
	return b.Send()
}

func (s *Store) Scores(ctx context.Context, dataset string) ([]Score, error) {
	rows, err := s.Conn.Query(ctx, `SELECT t, kind, lead_min, truth, tracks, matched, missed, false_tracks, switches, err_median, err_p95, inside95
		FROM scores FINAL WHERE dataset = ? ORDER BY lead_min, kind, t`, dataset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Score{}
	for rows.Next() {
		var x Score
		if err := rows.Scan(&x.T, &x.Kind, &x.LeadMin, &x.Truth, &x.Tracks, &x.Matched, &x.Missed, &x.False, &x.Switches, &x.ErrMedian, &x.ErrP95, &x.Inside95); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
