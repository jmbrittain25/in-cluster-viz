package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/akhenakh/sgp4"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Projection is one future state of a track.
type Projection struct {
	T          time.Time
	Lon, Lat   float64
	Alt        float32
	EE, EN, NN float32
}

// Track is the state of a track at the newest report known at some moment.
type Track struct {
	ID            string
	Kind          wire.Kind
	T, Issued     time.Time
	Lon, Lat      float64
	Alt           float32
	VE, VN, VU    float32
	EE, EN, NN    float32
	UU            float32
	VEE, VEN, VNN float32
	GEE, GEN, GNN float32 // how position and velocity errors go together, see Grown
	Projected     []Projection
	Note          TrackNote // only for runs
}

// Title is what to call a track on the map: the name it reported, if any.
func (t *Track) Title() string {
	if t.Note.Name != "" {
		return t.Note.Name
	}
	return t.ID
}

// Toward gives the state at a moment between two states of one track.
func (a Projection) Toward(b Projection, at time.Time) Projection {
	span := b.T.Sub(a.T).Seconds()
	if span <= 0 {
		return a
	}
	k := at.Sub(a.T).Seconds() / span
	lon, lat := between(a.Lon, a.Lat, b.Lon, b.Lat, k)
	m := func(x, y float32, k float64) float32 { return x + (y-x)*float32(k) }
	c := widened(float64(a.EE+a.NN), float64(b.EE+b.NN), k)
	return Projection{T: at, Lon: lon, Lat: lat, Alt: m(a.Alt, b.Alt, k), EE: m(a.EE, b.EE, c), EN: m(a.EN, b.EN, c), NN: m(a.NN, b.NN, c)}
}

// widened tells how far one covariance has turned into the next at a part k of
// the time between two projected states, from the size of each. Far ahead,
// uncertainty grows about as time cubed, so its cube root grows evenly.
func widened(a, b, k float64) float64 {
	if a <= 0 || b <= a {
		return k
	}
	r := math.Cbrt(a) + (math.Cbrt(b)-math.Cbrt(a))*k
	return (r*r*r - a) / (b - a)
}

// between gives the place at a part k of the way between two others.
func between(lon1, lat1, lon2, lat2, k float64) (lon, lat float64) {
	lon, lat, _ = geo.GreatCircle(lon1, lat1, geo.Bearing(lon1, lat1, lon2, lat2), geo.Distance(lon1, lat1, lon2, lat2)*k)
	return lon, lat
}

// Grown is one element of the position covariance dt seconds after a report. It
// was p there and is next at the first projection, span seconds after it. In
// between it follows the motion: velocity errors add up over time (vel), as do
// those that go together with a position error (cross). What the tracker allows
// for on top, such as for turns, grows as time cubed. A straight line between
// the two covariances would be far too wide. Without a projection, span is 0.
func Grown(p, cross, vel, next, dt, span float64) float64 {
	still := func(t float64) float64 { return p + cross*t + vel*t*t }
	if span <= 0 {
		return still(dt)
	}
	f := dt / span
	return still(dt) + (next-still(span))*f*f*f
}

func buckets(from, to time.Time) string {
	return fmt.Sprintf("toStartOfTenMinutes(t) BETWEEN toStartOfTenMinutes(%s) AND toStartOfTenMinutes(%s)", ts(from), ts(to))
}

func kindIn(kinds []wire.Kind) string { return Filter{Kinds: kinds}.kindSQL() }

// Block is how much of the track history is fetched and cached at a time. It
// matches the sort key's time step.
const Block = 10 * time.Minute

// Reports returns every track report whose state time is in one block, sorted
// by track and then time.
func (s *Store) Reports(ctx context.Context, dataset string, block time.Time) ([]Track, error) {
	return s.reports(ctx, fmt.Sprintf("dataset = %s AND toStartOfTenMinutes(t) = %s ORDER BY track, t", quote(dataset), ts(block)))
}

// ReportsBetween returns the reports after one moment and up to another, in any
// order. That is quicker than whole blocks to look at a moment once.
func (s *Store) ReportsBetween(ctx context.Context, dataset string, from, to time.Time) ([]Track, error) {
	return s.reports(ctx, fmt.Sprintf("dataset = %s AND %s AND t > %s AND t <= %s", quote(dataset), buckets(from, to), ts(from), ts(to)))
}

// Newest returns each track's latest report in a window, of those issued by its
// end. The database picks them, which beats reading every report when tracks
// report often.
func (s *Store) Newest(ctx context.Context, dataset string, from, to time.Time) ([]Track, error) {
	where := fmt.Sprintf("dataset = %s AND %s AND t > %s AND t <= %s AND issued <= %[4]s", quote(dataset), buckets(from, to), ts(from), ts(to))
	return s.reports(ctx, fmt.Sprintf("%s AND (track, t) IN (SELECT track, max(t) FROM tracks WHERE %[1]s GROUP BY track)", where))
}

// CountReports tells how many reports one block holds.
func (s *Store) CountReports(ctx context.Context, dataset string, block time.Time) (n uint64, err error) {
	err = s.Conn.QueryRow(ctx, fmt.Sprintf("SELECT count() FROM tracks WHERE dataset = %s AND toStartOfTenMinutes(t) = %s", quote(dataset), ts(block))).Scan(&n)
	return n, err
}

func (s *Store) reports(ctx context.Context, where string) ([]Track, error) {
	var (
		id                  proto.ColStr
		kind                proto.ColUInt8
		t, issued           proto.ColInt64
		lon, lat            proto.ColFloat64
		f                   [14]proto.ColFloat32
		pt                  list[int64, proto.ColInt64, *proto.ColInt64]
		plon, plat          list[float64, proto.ColFloat64, *proto.ColFloat64]
		palt, pee, pen, pnn list[float32, proto.ColFloat32, *proto.ColFloat32]
	)
	cols := []string{"track", "toUInt8(kind)", "toUnixTimestamp64Milli(t)", "toUnixTimestamp64Milli(issued)", "lon", "lat"}
	data := []proto.ColResult{&id, &kind, &t, &issued, &lon, &lat}
	for i, c := range []string{"alt", "ve", "vn", "vu", "cee", "cen", "cnn", "cuu", "vee", "ven", "vnn", "gee", "gen", "gnn"} {
		cols, data = append(cols, c), append(data, &f[i])
	}
	cols = append(cols, "arrayMap(x -> toUnixTimestamp64Milli(x), proj_t)", "proj_lon", "proj_lat", "proj_alt", "pee", "pen", "pnn")
	data = append(data, pt.col(), plon.col(), plat.col(), palt.col(), pee.col(), pen.col(), pnn.col())
	res := make(proto.Results, len(cols))
	for i := range cols {
		name := fmt.Sprintf("c%d", i)
		cols[i] += " AS " + name
		res[i] = proto.ResultColumn{Name: name, Data: data[i]}
	}
	var out []Track
	err := s.ask(ctx, ch.Query{
		Body:   "SELECT " + strings.Join(cols, ", ") + " FROM tracks WHERE " + where,
		Result: res,
		OnResult: func(context.Context, proto.Block) error {
			all := make([]Projection, 0, len(pt.data)) // one piece of memory for the whole block
			for i := 0; i < id.Rows(); i++ {
				r := Track{ID: id.Row(i), Kind: wire.Kind(kind[i]), T: time.UnixMilli(t[i]).UTC(), Issued: time.UnixMilli(issued[i]).UTC(), Lon: lon[i], Lat: lat[i],
					Alt: f[0][i], VE: f[1][i], VN: f[2][i], VU: f[3][i], EE: f[4][i], EN: f[5][i], NN: f[6][i], UU: f[7][i], VEE: f[8][i], VEN: f[9][i], VNN: f[10][i],
					GEE: f[11][i], GEN: f[12][i], GNN: f[13][i]}
				if n := len(out); n > 0 && out[n-1].ID == r.ID {
					r.ID = out[n-1].ID // one string for a track, not one for each report
				}
				pts, x, y, z, a, b, c := pt.row(i), plon.row(i), plat.row(i), palt.row(i), pee.row(i), pen.row(i), pnn.row(i)
				from := len(all)
				for k := range min(len(pts), len(x), len(y), len(z), len(a), len(b), len(c)) {
					all = append(all, Projection{time.UnixMilli(pts[k]).UTC(), x[k], y[k], z[k], a[k], b[k], c[k]})
				}
				r.Projected = all[from:len(all):len(all)]
				out = append(out, r)
			}
			return nil
		},
	})
	return out, err
}

// list is a column of lists that gives its rows without copying them.
type list[T any, C ~[]T, P interface {
	*C
	proto.ColumnOf[T]
}] struct {
	arr  *proto.ColArr[T]
	data C
}

func (l *list[T, C, P]) col() *proto.ColArr[T] {
	l.arr = proto.NewArray[T](P(&l.data))
	return l.arr
}

func (l *list[T, C, P]) row(i int) []T {
	from, to := uint64(0), l.arr.Offsets[i]
	if i > 0 {
		from = l.arr.Offsets[i-1]
	}
	return l.data[from:to:to]
}

// Trail is the path of one track or true object.
type Trail struct {
	ID       string
	Kind     wire.Kind
	T        []int64 // milliseconds
	Lon, Lat []float64
}

// Trails returns paths within a window, thinned to one point each step. table
// is "tracks" or "truth"; id narrows it to one path.
func (s *Store) Trails(ctx context.Context, table, id string, dataset string, w Window, kinds []wire.Kind, step time.Duration) ([]Trail, error) {
	col := "track"
	if table == "truth" {
		col = "object"
	}
	where := kindIn(kinds)
	if id != "" {
		where += " AND " + col + " = " + quote(id)
	}
	sec := max(1, int(step.Seconds()))
	var (
		ids      proto.ColStr
		kind     proto.ColUInt8
		ms       list[int64, proto.ColInt64, *proto.ColInt64]
		lon, lat list[float64, proto.ColFloat64, *proto.ColFloat64]
	)
	var out []Trail
	err := s.ask(ctx, ch.Query{
		Body: fmt.Sprintf(`SELECT id, any(k) AS kind, groupArray(ms) AS t, groupArray(x) AS lon, groupArray(y) AS lat FROM (
			SELECT %s AS id, toUInt8(kind) AS k, toUnixTimestamp64Milli(t) AS ms, lon AS x, lat AS y FROM %s
			WHERE dataset = %s AND %s AND t >= %s AND t <= %s%s
			ORDER BY id, ms LIMIT 1 BY id, intDiv(ms, %d)
		) GROUP BY id`, col, table, quote(dataset), buckets(w.From, w.To), ts(w.From), ts(w.To), where, sec*1000),
		Result: proto.Results{{Name: "id", Data: &ids}, {Name: "kind", Data: &kind}, {Name: "t", Data: ms.col()}, {Name: "lon", Data: lon.col()}, {Name: "lat", Data: lat.col()}},
		OnResult: func(context.Context, proto.Block) error {
			for i := range ids.Rows() {
				out = append(out, Trail{ID: ids.Row(i), Kind: wire.Kind(kind[i]), T: ms.row(i), Lon: lon.row(i), Lat: lat.row(i)})
			}
			// The trails keep this memory; the next block needs its own.
			ms.data, lon.data, lat.data = nil, nil, nil
			return nil
		},
	})
	return out, err
}

// Satellites returns the orbit history and field of view of each satellite.
func (s *Store) Satellites(ctx context.Context, dataset string) ([]*orbit.History, error) {
	fov := map[string]float64{}
	rows, err := s.Conn.Query(ctx, "SELECT sat, half_fov FROM sensors FINAL WHERE dataset = ?", dataset)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var n string
		var f float64
		if err := rows.Scan(&n, &f); err != nil {
			return nil, err
		}
		fov[n] = f
	}
	rows.Close()
	rows, err = s.Conn.Query(ctx, "SELECT sat, t_recv, omm FROM orbits FINAL WHERE dataset = ? ORDER BY sat, t_recv", dataset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*orbit.History
	for rows.Next() {
		var n, omm string
		var recv time.Time
		if err := rows.Scan(&n, &recv, &omm); err != nil {
			return nil, err
		}
		var o sgp4.OMM
		if err := json.Unmarshal([]byte(omm), &o); err != nil {
			return nil, err
		}
		e, err := orbit.FromOMM(o, recv)
		if err != nil {
			continue
		}
		if len(out) == 0 || out[len(out)-1].Sat != n {
			out = append(out, &orbit.History{Sat: n, HalfFOV: fov[n]})
		}
		out[len(out)-1].Add(e)
	}
	return out, rows.Err()
}

// Tasks returns every stored version of every task, oldest version first.
func (s *Store) Tasks(ctx context.Context, dataset string) ([]wire.Task, error) {
	rows, err := s.Conn.Query(ctx, `SELECT id, version, t_recv, name, t_start, t_end, status, priority, sat,
		arrayMap(p -> p.1, polygon), arrayMap(p -> p.2, polygon) FROM tasks FINAL WHERE dataset = ? ORDER BY id, t_recv, version`, dataset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []wire.Task
	for rows.Next() {
		var t wire.Task
		var v uint32
		var p uint8
		var xs, ys []float64
		if err := rows.Scan(&t.ID, &v, &t.Updated, &t.Name, &t.Start, &t.End, &t.Status, &p, &t.Satellite, &xs, &ys); err != nil {
			return nil, err
		}
		t.Version, t.Priority = int(v), int(p)
		for i := range xs {
			x := xs[i]
			if i > 0 { // run on past 180 rather than jump across the date line
				last := t.Polygon[i-1][0]
				x = last + math.Remainder(x-last, 360)
			}
			t.Polygon = append(t.Polygon, [2]float64{x, ys[i]})
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Match pairs a track with the true object it follows.
type Match struct {
	Track, Object string
	Err           float32
}

// MatchFor finds the pairing of a track or object nearest before a moment.
func (s *Store) MatchFor(ctx context.Context, dataset, track, object string, at time.Time) (*Match, error) {
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT track, object, err FROM matches
		WHERE dataset = %s AND t <= toDateTime(%d, 'UTC') AND t > toDateTime(%d, 'UTC') AND (track = %s OR object = %s) ORDER BY t DESC LIMIT 1`,
		quote(dataset), at.Unix(), at.Add(-20*time.Minute).Unix(), quote(track), quote(object)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var m Match
	return &m, rows.Scan(&m.Track, &m.Object, &m.Err)
}

// Search finds track ids that contain some text, newest first.
func (s *Store) Search(ctx context.Context, dataset, text string, at time.Time) ([]string, error) {
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT DISTINCT track FROM tracks WHERE dataset = %s AND %s
		AND positionCaseInsensitive(track, %s) > 0 ORDER BY track LIMIT 20`,
		quote(dataset), buckets(at.Add(-20*time.Minute), at), quote(strings.TrimSpace(text))))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TruthAt returns the newest true state of every object in the five minutes up
// to a moment.
func (s *Store) TruthAt(ctx context.Context, dataset string, at time.Time, kinds []wire.Kind) ([]wire.Truth, error) {
	from := at.Add(-5 * time.Minute)
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT object, toUInt8(kind), toUnixTimestamp64Milli(t), lon, lat, alt, ve, vn, vu FROM truth
		WHERE dataset = %s AND %s AND t > %s AND t <= %s%s ORDER BY object, t DESC LIMIT 1 BY object`,
		quote(dataset), buckets(from, at), ts(from), ts(at), kindIn(kinds)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []wire.Truth
	for rows.Next() {
		var t wire.Truth
		var k uint8
		if err := rows.Scan(&t.Object, &k, &t.T, &t.Lon, &t.Lat, &t.Alt, &t.VE, &t.VN, &t.VU); err != nil {
			return nil, err
		}
		t.Kind = wire.Kind(k)
		out = append(out, t)
	}
	return out, rows.Err()
}
