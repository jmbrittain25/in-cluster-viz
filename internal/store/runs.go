package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Run is how far the watcher is with a run of the simulator.
type Run struct {
	Dataset, Prefix string
	// Identity tells one run from the next that takes its place.
	Identity        string
	Clock           feed.Clock
	InMark, OutMark string // minute folders, as in keys, from which to look again
	// The same for the fused tracks and the entities of a fusion beside the tracker.
	FusedMark, EntityMark string
	Stored                time.Time // everything available before this is in the database
	Updated               time.Time
}

func (s *Store) SaveRun(ctx context.Context, r Run) error {
	c, err := json.Marshal(r.Clock)
	if err != nil {
		return err
	}
	return s.Conn.Exec(ctx, "INSERT INTO runs (dataset, prefix, identity, clock, in_mark, out_mark, stored, fused_mark, entity_mark) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		r.Dataset, r.Prefix, r.Identity, string(c), r.InMark, r.OutMark, r.Stored, r.FusedMark, r.EntityMark)
}

// Runs lists all runs that the watcher has seen, by dataset.
func (s *Store) Runs(ctx context.Context) (map[string]Run, error) {
	rows, err := s.Conn.Query(ctx, "SELECT dataset, prefix, identity, clock, in_mark, out_mark, stored, updated, fused_mark, entity_mark FROM runs FINAL")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Run{}
	for rows.Next() {
		var r Run
		var c string
		if err := rows.Scan(&r.Dataset, &r.Prefix, &r.Identity, &c, &r.InMark, &r.OutMark, &r.Stored, &r.Updated, &r.FusedMark, &r.EntityMark); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(c), &r.Clock); err != nil {
			return nil, err
		}
		out[r.Dataset] = r
	}
	return out, rows.Err()
}

// ForgetRun removes the entry of a run, so that the watcher starts it afresh.
func (s *Store) ForgetRun(ctx context.Context, dataset string) error {
	return s.Conn.Exec(ctx, "DELETE FROM runs WHERE dataset = "+quote(dataset))
}

// Removed reports whether a person took a dataset off the list.
func (s *Store) Removed(ctx context.Context, dataset string) (gone bool, err error) {
	err = s.Conn.QueryRow(ctx, "SELECT deleted FROM datasets FINAL WHERE name = ?", dataset).Scan(&gone)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return gone, err
}

// CountRun fills in how much a run holds.
func (s *Store) CountRun(ctx context.Context, d *Dataset) error {
	q := quote(d.Name)
	return s.Conn.QueryRow(ctx, fmt.Sprintf(`SELECT (SELECT count() FROM items WHERE dataset = %[1]s), (SELECT count() FROM tracks WHERE dataset = %[1]s), (SELECT count() FROM truth WHERE dataset = %[1]s)`, q)).
		Scan(&d.Measurements, &d.Tracks, &d.Truth)
}

// SaveTrackPoints stores track files: the tracks as those from Kafka, and the
// rest beside them.
func (s *Store) SaveTrackPoints(ctx context.Context, dataset string, points []feed.TrackPoint, files []feed.File) error {
	if len(points) == 0 {
		return nil
	}
	// Both parts or none: a watcher that is told to stop finishes this first.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	ts := make([]wire.Track, len(points))
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO track_files (dataset, track, t, issued, id, key, class, prob, name, status, hits, sources, warnings, addresses, withdrawn)")
	if err != nil {
		return err
	}
	for i, p := range points {
		ts[i] = p.Track
		class, prob := "", 0.0
		if len(p.Classes) > 0 {
			class, prob = p.Classes[0].Name, p.Classes[0].Prob
		}
		if err := b.Append(dataset, p.ID, time.UnixMilli(p.T), time.UnixMilli(p.Issued), files[i].ID, files[i].Key, class, float32(prob), p.Name, p.Status, uint32(max(0, p.Hits)), p.Sources, p.Warnings, p.Names, nonNil(p.Withdrawn)); err != nil {
			return err
		}
	}
	if err := s.InsertTracks(ctx, dataset, ts); err != nil {
		return err
	}
	return b.Send()
}

// ClearTracks removes the tracks of a run and what was made from them.
func (s *Store) ClearTracks(ctx context.Context, dataset string) error {
	if err := s.ClearScores(ctx, dataset); err != nil {
		return err
	}
	for _, t := range []string{"tracks", "track_files"} {
		if err := s.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE dataset = "+quote(dataset)); err != nil {
			return err
		}
	}
	return nil
}

// TrackFile is what a track file says beyond the state.
type TrackFile struct {
	Track   string    `json:"track"`
	ID      string    `json:"id"`
	Key     string    `json:"key"`
	T       time.Time `json:"t"`
	Issued  time.Time `json:"issued"`
	Class   string    `json:"class"`
	Prob    float32   `json:"prob"`
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Hits    uint32    `json:"hits"`
	Sources []string  `json:"sources"`
	// Withdrawn are sources of earlier points that the tracker gave up.
	Withdrawn []string `json:"withdrawn,omitempty"`
}

func (s *Store) trackFiles(ctx context.Context, where string) ([]TrackFile, error) {
	rows, err := s.Conn.Query(ctx, "SELECT track, id, key, t, issued, toString(class), prob, name, toString(status), hits, sources, withdrawn FROM track_files WHERE "+where)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrackFile{}
	for rows.Next() {
		var f TrackFile
		if err := rows.Scan(&f.Track, &f.ID, &f.Key, &f.T, &f.Issued, &f.Class, &f.Prob, &f.Name, &f.Status, &f.Hits, &f.Sources, &f.Withdrawn); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// TrackFiles returns the last points of a track that were issued by a moment,
// newest first.
func (s *Store) TrackFiles(ctx context.Context, dataset, track string, by time.Time, limit int) ([]TrackFile, error) {
	return s.trackFiles(ctx, fmt.Sprintf("dataset = %s AND track = %s AND issued <= %s ORDER BY t DESC, issued DESC LIMIT 1 BY id LIMIT %d", quote(dataset), quote(track), ts(by), limit))
}

// TrackFileByID finds one track file.
func (s *Store) TrackFileByID(ctx context.Context, dataset, id string) (*TrackFile, error) {
	fs, err := s.trackFiles(ctx, fmt.Sprintf("dataset = %s AND id = %s LIMIT 1", quote(dataset), quote(id)))
	if err != nil || len(fs) == 0 {
		return nil, err
	}
	return &fs[0], nil
}

// UsedBy lists the track files that name a measurement as a source.
func (s *Store) UsedBy(ctx context.Context, dataset, item string) ([]TrackFile, error) {
	return s.trackFiles(ctx, fmt.Sprintf("dataset = %s AND has(sources, %s) ORDER BY issued LIMIT 1 BY track LIMIT 8", quote(dataset), quote(item)))
}

// TrackNote is what labels say about a track.
type TrackNote struct {
	Class, Name, Status string
	// Warnings are what a consistency check flags about what it says of itself,
	// and Addresses those that it sends.
	Warnings, Addresses []string
}

// TrackNotes gives the newest note of every track with a point in a window. The
// newest is the one issued last: the point that ends a track has the time of its
// last measurement, which is before that of the point that said it was coasting.
func (s *Store) TrackNotes(ctx context.Context, dataset string, w Window) (map[string]TrackNote, error) {
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT track, toString(argMax(class, (issued, status = 'dropped'))), argMax(name, (issued, status = 'dropped')), toString(argMax(status, (issued, status = 'dropped'))),
			argMax(warnings, (issued, status = 'dropped')), argMax(addresses, (issued, status = 'dropped')) FROM track_files
		WHERE dataset = %s AND (t >= %s OR issued >= %[2]s) AND t <= %[3]s AND issued <= %[3]s GROUP BY track`, quote(dataset), ts(w.From), ts(w.To)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TrackNote{}
	for rows.Next() {
		var id string
		var n TrackNote
		if err := rows.Scan(&id, &n.Class, &n.Name, &n.Status, &n.Warnings, &n.Addresses); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// RunState is a true state as a run records it.
type RunState struct {
	wire.Truth
	Heading     float32
	Phase, Site string
}

// SaveRunStates stores true states that no earlier call has stored. Those that
// a stopped attempt left behind for the same span of time go first.
func (s *Store) SaveRunStates(ctx context.Context, dataset string, states []RunState) error {
	if len(states) == 0 {
		return nil
	}
	lo, hi := states[0].T, states[0].T
	for _, x := range states {
		lo, hi = min(lo, x.T), max(hi, x.T)
	}
	w := fmt.Sprintf("dataset = %s AND t >= %s AND t <= %s", quote(dataset), ts(time.UnixMilli(lo)), ts(time.UnixMilli(hi)))
	var there uint64
	if err := s.Conn.QueryRow(ctx, "SELECT count() FROM truth WHERE "+w).Scan(&there); err != nil {
		return err
	}
	if there == uint64(len(states)) {
		return nil
	}
	if there > 0 {
		if err := s.Conn.Exec(ctx, "DELETE FROM truth WHERE "+w); err != nil {
			return err
		}
	}
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO truth (dataset, object, kind, t, lon, lat, alt, ve, vn, vu, heading, phase, site)")
	if err != nil {
		return err
	}
	for _, x := range states {
		if err := b.Append(dataset, x.Object, x.Kind.String(), time.UnixMilli(x.T), x.Lon, x.Lat, x.Alt, x.VE, x.VN, x.VU, x.Heading, x.Phase, x.Site); err != nil {
			return err
		}
	}
	return b.Send()
}

// ItemLink says which entity a file came from.
type ItemLink struct {
	ID        string    `json:"id"`
	Entity    string    `json:"entity"`
	Feed      string    `json:"feed"`
	Note      string    `json:"note"`
	Collected time.Time `json:"collected"`
	Available time.Time `json:"available"`
}

func (s *Store) SaveLinks(ctx context.Context, dataset string, ls []ItemLink) error {
	if len(ls) == 0 {
		return nil
	}
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO links (dataset, id, entity, feed, note, t, avail)")
	if err != nil {
		return err
	}
	for _, l := range ls {
		if err := b.Append(dataset, l.ID, l.Entity, l.Feed, l.Note, l.Collected, l.Available); err != nil {
			return err
		}
	}
	return b.Send()
}

func (s *Store) links(ctx context.Context, where string) ([]ItemLink, error) {
	rows, err := s.Conn.Query(ctx, "SELECT id, toString(entity), toString(feed), toString(note), t, avail FROM links WHERE "+where)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemLink{}
	for rows.Next() {
		var l ItemLink
		if err := rows.Scan(&l.ID, &l.Entity, &l.Feed, &l.Note, &l.Collected, &l.Available); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LinksOf returns the entities behind some files.
func (s *Store) LinksOf(ctx context.Context, dataset string, ids ...string) ([]ItemLink, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.links(ctx, fmt.Sprintf("dataset = %s AND id IN (%s) ORDER BY id, entity LIMIT 1 BY id, entity", quote(dataset), list1(ids)))
}

// LinksTo returns the files that came from one entity, measured in a window,
// newest first.
func (s *Store) LinksTo(ctx context.Context, dataset, entity string, w Window, limit int) ([]ItemLink, error) {
	return s.links(ctx, fmt.Sprintf("dataset = %s AND entity = %s AND t >= %s AND t <= %s ORDER BY t DESC, id LIMIT 1 BY id LIMIT %d", quote(dataset), quote(entity), ts(w.From), ts(w.To), limit))
}

// Seen gives when each entity was last measured, among the files with a
// position of its own that had arrived by a moment.
func (s *Store) Seen(ctx context.Context, dataset string, by, since time.Time) (map[string]time.Time, error) {
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT toString(entity), max(t) FROM links WHERE dataset = %s AND entity != '' AND feed IN ('mti', 'classification', 'self_reports')
		AND t >= %s AND avail <= %s GROUP BY entity`, quote(dataset), ts(since), ts(by)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var e string
		var t time.Time
		if err := rows.Scan(&e, &t); err != nil {
			return nil, err
		}
		out[e] = t
	}
	return out, rows.Err()
}

// Doc is a small thing of a run that is kept as JSON: an entity or a site.
type Doc struct {
	ID   string
	Body json.RawMessage
}

func (s *Store) SaveDocs(ctx context.Context, dataset, kind string, docs []Doc) error {
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO run_docs (dataset, kind, id, body)")
	if err != nil {
		return err
	}
	for _, d := range docs {
		if err := b.Append(dataset, kind, d.ID, string(d.Body)); err != nil {
			return err
		}
	}
	return b.Send()
}

func (s *Store) Docs(ctx context.Context, dataset, kind string) ([]Doc, error) {
	rows, err := s.Conn.Query(ctx, "SELECT id, body FROM run_docs FINAL WHERE dataset = ? AND kind = ? ORDER BY id", dataset, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Doc
	for rows.Next() {
		var d Doc
		var b string
		if err := rows.Scan(&d.ID, &b); err != nil {
			return nil, err
		}
		d.Body = json.RawMessage(b)
		out = append(out, d)
	}
	return out, rows.Err()
}

// StateAt is where a true object was at a moment, between its recorded states.
type StateAt struct {
	Object      string    `json:"object"`
	Kind        wire.Kind `json:"kind"`
	Lon         float64   `json:"lon"`
	Lat         float64   `json:"lat"`
	Alt         float64   `json:"alt"`
	Speed       float64   `json:"speed"`
	VE          float64   `json:"ve"`
	VN          float64   `json:"vn"`
	Heading     float64   `json:"heading"`
	Phase, Site string
}

// StatesAt finds where objects were at a moment. States are recorded once a
// minute; between two, a curve through both places with both velocities follows
// turns far better than a straight line.
func (s *Store) StatesAt(ctx context.Context, dataset string, at time.Time, objects ...string) (map[string]StateAt, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	const reach = 3 * time.Minute
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT object, toUInt8(kind), toUnixTimestamp64Milli(t), lon, lat, alt, ve, vn, vu, heading, toString(phase), toString(site) FROM truth
		WHERE dataset = %s AND %s AND t >= %s AND t <= %s AND object IN (%s) ORDER BY object, t`,
		quote(dataset), buckets(at.Add(-reach), at.Add(reach)), ts(at.Add(-reach)), ts(at.Add(reach)), list1(objects)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type pair struct{ before, after *RunState }
	all := map[string]*pair{}
	for rows.Next() {
		var r RunState
		var k uint8
		if err := rows.Scan(&r.Object, &k, &r.T, &r.Lon, &r.Lat, &r.Alt, &r.VE, &r.VN, &r.VU, &r.Heading, &r.Phase, &r.Site); err != nil {
			return nil, err
		}
		r.Kind = wire.Kind(k)
		p := all[r.Object]
		if p == nil {
			p = &pair{}
			all[r.Object] = p
		}
		if r.T <= at.UnixMilli() {
			p.before = &r
		} else if p.after == nil {
			p.after = &r
		}
	}
	out := map[string]StateAt{}
	for id, p := range all {
		out[id] = blend(p.before, p.after, at)
	}
	return out, rows.Err()
}

func blend(a, b *RunState, at time.Time) StateAt {
	near := a
	if a == nil || b != nil && b.T-at.UnixMilli() < at.UnixMilli()-a.T {
		near = b
	}
	o := StateAt{Object: near.Object, Kind: near.Kind, VE: float64(near.VE), VN: float64(near.VN), Heading: float64(near.Heading), Phase: near.Phase, Site: near.Site}
	if a == nil || b == nil {
		dt := float64(at.UnixMilli()-near.T) / 1000
		o.Lon, o.Lat = geo.Step(near.Lon, near.Lat, o.VE*dt, o.VN*dt)
		o.Alt = float64(near.Alt) + float64(near.VU)*dt
	} else {
		h := float64(b.T-a.T) / 1000
		u := float64(at.UnixMilli()-a.T) / 1000 / h
		// Cubic Hermite: positions and velocities at both ends.
		curve := func(p1, v0, v1 float64) float64 {
			return (u*u*u-2*u*u+u)*h*v0 + (3*u*u-2*u*u*u)*p1 + (u*u*u-u*u)*h*v1
		}
		speed := func(p1, v0, v1 float64) float64 {
			return (3*u*u-4*u+1)*v0 + (6*u-6*u*u)*p1/h + (3*u*u-2*u)*v1
		}
		e, n := geo.Offset(a.Lon, a.Lat, b.Lon, b.Lat)
		o.Lon, o.Lat = geo.Step(a.Lon, a.Lat, curve(e, float64(a.VE), float64(b.VE)), curve(n, float64(a.VN), float64(b.VN)))
		o.Alt = float64(a.Alt) + curve(float64(b.Alt-a.Alt), float64(a.VU), float64(b.VU))
		o.VE, o.VN = speed(e, float64(a.VE), float64(b.VE)), speed(n, float64(a.VN), float64(b.VN))
	}
	o.Speed = math.Hypot(o.VE, o.VN)
	return o
}

// LoadedFiles lists the files that MarkLoaded has noted for a dataset.
func (s *Store) LoadedFiles(ctx context.Context, dataset string) (map[string]bool, error) {
	return s.keys(ctx, "SELECT key FROM loaded_files FINAL WHERE done AND dataset = "+quote(dataset))
}

func (s *Store) MarkLoaded(ctx context.Context, dataset string, o objstore.Object) error {
	return s.Conn.Exec(ctx, "INSERT INTO loaded_files (dataset, key, size, etag) VALUES (?, ?, ?, ?)", dataset, o.Key, uint64(o.Size), o.ETag)
}

// Claim makes sure that only one program does some work at a time. It returns
// ErrLoading while another one does.
func (s *Store) Claim(ctx context.Context, name string) (release func(), err error) {
	return s.claim(ctx, name)
}

// LastTruth is the time of the newest true state.
func (s *Store) LastTruth(ctx context.Context, dataset string) (t time.Time, err error) {
	err = s.Conn.QueryRow(ctx, "SELECT max(t) FROM truth WHERE dataset = ?", dataset).Scan(&t)
	return t, err
}
