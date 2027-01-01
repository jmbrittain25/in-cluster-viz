package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// A fusion beside a tracker writes two things that the map keeps: its own
// tracks, one point an entity a round, and every version of every entity it
// holds (feed.EntityRecord). The fused tracks go into the tables of tracks
// under a dataset of their own, Fused(name), so that they never mix with the
// tracker's. The versions go into entities: a row each, with what search and
// the list of versions need in columns and the whole record beside it.

// Fused names the dataset that holds the fused tracks of a run. No dataset
// that a person can name looks like it.
func Fused(dataset string) string { return dataset + "~fused" }

var entitySchema = []string{
	`CREATE TABLE IF NOT EXISTS entities (
		dataset LowCardinality(String), entity String, version UInt32, issued DateTime64(3, 'UTC'),
		status LowCardinality(String), into String, split_from String, merged_from Array(String), split_off Array(String),
		domain LowCardinality(String), class LowCardinality(String), prob Float32, length Float32,
		name String, address String, first_seen DateTime64(3, 'UTC'), last_seen DateTime64(3, 'UTC'),
		parts Array(String), tracks Array(String), hits UInt32, images UInt32, signals UInt32, loose UInt32, reports UInt32,
		warnings Array(String), level LowCardinality(String), lon Float64, lat Float64, key String, body String CODEC(ZSTD(3)),
		INDEX by_track tracks TYPE bloom_filter(0.01) GRANULARITY 1
	) ENGINE = ReplacingMergeTree PARTITION BY dataset ORDER BY (dataset, entity, version)
	SETTINGS index_granularity = 1024, old_parts_lifetime = 30`,
	// Measurements that a track gives up when its tracker changes its mind.
	`ALTER TABLE track_files ADD COLUMN IF NOT EXISTS withdrawn Array(String)`,
	`ALTER TABLE runs ADD COLUMN IF NOT EXISTS fused_mark String, ADD COLUMN IF NOT EXISTS entity_mark String`,
}

// Entity is what the columns of entities hold of one version.
type Entity struct {
	Entity     string    `json:"entity"`
	Version    int       `json:"version"`
	Issued     time.Time `json:"issued"`
	Status     string    `json:"status"`
	Into       string    `json:"into,omitempty"`
	SplitFrom  string    `json:"split_from,omitempty"`
	MergedFrom []string  `json:"merged_from,omitempty"`
	SplitOff   []string  `json:"split_off,omitempty"`
	Domain     string    `json:"domain"`
	Class      string    `json:"class,omitempty"` // likeliest
	Prob       float32   `json:"prob,omitempty"`
	Length     float32   `json:"length,omitempty"`
	Name       string    `json:"name,omitempty"`
	Address    string    `json:"address,omitempty"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
	Parts      []string  `json:"parts"`  // track#part, in order
	Tracks     []string  `json:"tracks"` // the tracker's tracks, each once
	Hits       int       `json:"hits"`
	Images     int       `json:"images"`
	Signals    int       `json:"signals"`
	Loose      int       `json:"loose"`
	Reports    int       `json:"reports"`
	Warnings   []string  `json:"warnings,omitempty"`
	Level      string    `json:"level,omitempty"` // of the settings that applied
	Lon        float64   `json:"lon"`             // the last place of its path
	Lat        float64   `json:"lat"`
	Key        string    `json:"key"`
}

// Summary takes what the columns hold from a record.
func Summary(r *feed.EntityRecord, key string) Entity {
	e := Entity{Entity: r.Entity, Version: r.Version, Issued: r.Issued.UTC(), Status: r.Status, Into: r.Into, SplitFrom: r.SplitFrom,
		MergedFrom: nonNil(r.MergedFrom), SplitOff: nonNil(r.SplitOff), Domain: r.Domain, Length: float32(r.Length), Name: r.Name, Address: r.Address,
		FirstSeen: r.FirstSeen.UTC(), LastSeen: r.LastSeen.UTC(), Parts: []string{}, Tracks: []string{}, Images: len(r.Images), Signals: len(r.Emitters),
		Loose: len(r.Loose), Reports: r.Reports, Warnings: nonNil(r.Warnings), Key: key}
	if len(r.Classes) > 0 {
		e.Class, e.Prob = r.Classes[0].Name, float32(r.Classes[0].Prob)
	}
	for _, p := range r.Parts {
		e.Parts = append(e.Parts, fmt.Sprintf("%s#%d", p.Track, p.Part))
		if !slices.Contains(e.Tracks, p.Track) {
			e.Tracks = append(e.Tracks, p.Track)
		}
		e.Hits += p.Hits
	}
	if r.Settings != nil {
		e.Level = r.Settings.Level
	}
	if n := len(r.Path); n > 0 {
		e.Lon, e.Lat = r.Path[n-1].Lon, r.Path[n-1].Lat
	}
	return e
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// SaveEntities stores versions of entities, with the files they came in.
func (s *Store) SaveEntities(ctx context.Context, dataset string, recs []feed.EntityRecord, bodies [][]byte, files []feed.File) error {
	if len(recs) == 0 {
		return nil
	}
	b, err := s.Conn.PrepareBatch(ctx, `INSERT INTO entities (dataset, entity, version, issued, status, into, split_from, merged_from, split_off,
		domain, class, prob, length, name, address, first_seen, last_seen, parts, tracks, hits, images, signals, loose, reports, warnings, level, lon, lat, key, body)`)
	if err != nil {
		return err
	}
	for i := range recs {
		e := Summary(&recs[i], files[i].Key)
		if err := b.Append(dataset, e.Entity, uint32(max(0, e.Version)), e.Issued, e.Status, e.Into, e.SplitFrom, e.MergedFrom, e.SplitOff,
			e.Domain, e.Class, e.Prob, e.Length, e.Name, e.Address, e.FirstSeen, e.LastSeen, e.Parts, e.Tracks, uint32(e.Hits), uint32(e.Images),
			uint32(e.Signals), uint32(e.Loose), uint32(e.Reports), e.Warnings, e.Level, e.Lon, e.Lat, e.Key, string(bodies[i])); err != nil {
			return err
		}
	}
	return b.Send()
}

// StoredEntities lists the keys of the versions issued at or after a moment.
func (s *Store) StoredEntities(ctx context.Context, dataset string, since time.Time) (map[string]bool, error) {
	return s.keys(ctx, "SELECT key FROM entities WHERE dataset = "+quote(dataset)+" AND issued >= "+ts(since))
}

// ClearEntities removes what is known of the entities of a run.
func (s *Store) ClearEntities(ctx context.Context, dataset string) error {
	return s.Conn.Exec(ctx, "DELETE FROM entities WHERE dataset = "+quote(dataset))
}

const entityColumns = `entity, version, issued, status, into, split_from, merged_from, split_off, domain, class, prob, length,
	name, address, first_seen, last_seen, parts, tracks, hits, images, signals, loose, reports, warnings, level, lon, lat, key`

func (s *Store) entities(ctx context.Context, q string) ([]Entity, error) {
	rows, err := s.Conn.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entity{}
	for rows.Next() {
		var e Entity
		var version, hits, images, signals, loose, reports uint32
		if err := rows.Scan(&e.Entity, &version, &e.Issued, &e.Status, &e.Into, &e.SplitFrom, &e.MergedFrom, &e.SplitOff, &e.Domain, &e.Class, &e.Prob, &e.Length,
			&e.Name, &e.Address, &e.FirstSeen, &e.LastSeen, &e.Parts, &e.Tracks, &hits, &images, &signals, &loose, &reports, &e.Warnings, &e.Level, &e.Lon, &e.Lat, &e.Key); err != nil {
			return nil, err
		}
		e.Version, e.Hits, e.Images, e.Signals, e.Loose, e.Reports = int(version), int(hits), int(images), int(signals), int(loose), int(reports)
		e.Issued, e.FirstSeen, e.LastSeen = e.Issued.UTC(), e.FirstSeen.UTC(), e.LastSeen.UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// believed is the newest version of each entity issued by a moment, or the
// newest of all if the moment is zero.
func believed(dataset string, at time.Time) string {
	q := "SELECT " + entityColumns + " FROM entities WHERE dataset = " + quote(dataset)
	if !at.IsZero() {
		q += " AND issued <= " + ts(at)
	}
	return q + " ORDER BY entity, version DESC LIMIT 1 BY entity"
}

// FindEntities lists the entities, as believed at a moment, whose ID, name or
// address holds some text, or that have a part of a track of that name. Those
// that are open come first, then those last seen latest. A zero moment means
// as known now.
func (s *Store) FindEntities(ctx context.Context, dataset, text string, at time.Time, limit int) ([]Entity, error) {
	t := quote(strings.TrimSpace(text))
	return s.entities(ctx, fmt.Sprintf(`SELECT * FROM (%s) WHERE positionCaseInsensitiveUTF8(entity, %[2]s) > 0 OR positionCaseInsensitiveUTF8(name, %[2]s) > 0
		OR positionCaseInsensitiveUTF8(address, %[2]s) > 0 OR has(tracks, %[2]s)
		ORDER BY has(tracks, %[2]s) OR lower(entity) = lower(%[2]s) DESC, status = 'merged', last_seen DESC, entity LIMIT %d`, believed(dataset, at), t, limit))
}

// EntitiesOfTrack lists the entities, as believed at a moment, that have a part
// of a track.
func (s *Store) EntitiesOfTrack(ctx context.Context, dataset, track string, at time.Time) ([]Entity, error) {
	return s.entities(ctx, fmt.Sprintf(`SELECT * FROM (%s) WHERE has(tracks, %s) ORDER BY status = 'merged', last_seen DESC, entity LIMIT 20`, believed(dataset, at), quote(track)))
}

// EntityVersions returns every version of some entities, oldest first.
func (s *Store) EntityVersions(ctx context.Context, dataset string, ids ...string) ([]Entity, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.entities(ctx, fmt.Sprintf("SELECT %s FROM entities WHERE dataset = %s AND entity IN (%s) ORDER BY entity, version, issued LIMIT 1 BY entity, version",
		entityColumns, quote(dataset), list1(ids)))
}

// CountEntities tells how many entities a run has, and how many versions.
func (s *Store) CountEntities(ctx context.Context, dataset string) (entities, versions uint64, err error) {
	err = s.Conn.QueryRow(ctx, "SELECT uniqExact(entity), uniqExact(entity, version) FROM entities WHERE dataset = "+quote(dataset)).Scan(&entities, &versions)
	return
}

// EntityBody returns one version as the fusion wrote it.
func (s *Store) EntityBody(ctx context.Context, dataset, entity string, version int) ([]byte, error) {
	var b string
	err := s.Conn.QueryRow(ctx, fmt.Sprintf("SELECT body FROM entities WHERE dataset = %s AND entity = %s AND version = %d LIMIT 1", quote(dataset), quote(entity), version)).Scan(&b)
	return []byte(b), err
}

// Stretch is one stretch of one track.
type Stretch struct {
	Track    string
	From, To time.Time
}

// partsSQL is the condition that a point of a track, at t, lies in one of
// some stretches.
func partsSQL(track, t string, ps []Stretch) string {
	var or []string
	for _, p := range ps {
		or = append(or, fmt.Sprintf("(%s = %s AND %s >= %s AND %s <= %s)", track, quote(p.Track), t, ts(p.From), t, ts(p.To)))
	}
	if len(or) == 0 {
		return "0"
	}
	return "(" + strings.Join(or, " OR ") + ")"
}

// span is the time from the first stretch to the last.
func span(ps []Stretch) (lo, hi time.Time) {
	for i, p := range ps {
		if i == 0 || p.From.Before(lo) {
			lo = p.From
		}
		if i == 0 || p.To.After(hi) {
			hi = p.To
		}
	}
	return lo, hi
}

func tracksOf(ps []Stretch) []string {
	var out []string
	for _, p := range ps {
		if !slices.Contains(out, p.Track) {
			out = append(out, p.Track)
		}
	}
	return out
}

// big lets a query carry long lists.
func big(ctx context.Context) context.Context {
	return clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"max_query_size": 16 << 20}))
}

// OwnedSQL selects the IDs of the measurements that belong to some stretches of
// tracks, as the points issued by a moment say: those that a point of a track
// in a stretch names as a source, unless another track named them since or a
// later point of the same track gave them up. The newest point that names a
// measurement says where it belongs, and a withdrawal counts only from the
// track that named it last. A zero moment takes all points.
func OwnedSQL(dataset string, ps []Stretch, by time.Time) string {
	if len(ps) == 0 {
		return "SELECT '' WHERE 0"
	}
	lo, _ := span(ps)
	// What a point names was measured after the point before it of the same
	// track, which came at most this much earlier.
	lo = lo.Add(-time.Hour)
	limit := ""
	if !by.IsZero() {
		limit = " AND issued <= " + ts(by)
	}
	d := quote(dataset)
	return fmt.Sprintf(`SELECT m FROM (
		SELECT p.1 AS m, argMaxIf(track, issued, p.2) AS owner, argMaxIf(t, issued, p.2) AS at, maxIf(issued, p.2) AS named,
			groupArrayIf((track, issued), NOT p.2) AS gone
		FROM track_files ARRAY JOIN arrayConcat(arrayMap(x -> (x, true), sources), arrayMap(x -> (x, false), withdrawn)) AS p
		WHERE dataset = %[1]s AND issued >= %[2]s%[3]s
			AND p.1 IN (SELECT arrayJoin(sources) FROM track_files WHERE dataset = %[1]s AND track IN (%[4]s)%[3]s AND %[5]s)
		GROUP BY m
	) WHERE NOT arrayExists(x -> x.1 = owner AND x.2 > named, gone) AND %[6]s`, d, ts(lo), limit, list1(tracksOf(ps)), partsSQL("track", "t", ps), partsSQL("owner", "at", ps))
}

// Owned returns the IDs of the measurements of some stretches of tracks, as
// OwnedSQL says.
func (s *Store) Owned(ctx context.Context, dataset string, ps []Stretch, by time.Time) ([]string, error) {
	rows, err := s.Conn.Query(big(ctx), OwnedSQL(dataset, ps, by))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out, rows.Err()
}

// EntityFiles gives the measurement files that belong to an entity: the
// detections of its stretches of tracks, the self reports of its address
// between two moments, and files it names. With by set, only what had arrived
// by then counts, and only what the tracker had said by then.
type EntityFiles struct {
	Stretches  []Stretch
	System     string // of the self reports, such as AIS
	Address    string // as the items hold it, without the system
	From, To   time.Time
	IDs        []string // images, signals and detections without a track
	By         time.Time
	TrackFiles string // the dataset of the tracker's points, usually the run itself
}

// ItemsOfEntity returns the files that belong to an entity, oldest first.
func (s *Store) ItemsOfEntity(ctx context.Context, dataset string, f EntityFiles) ([]Item, error) {
	var or []string
	if len(f.Stretches) > 0 {
		lo, hi := span(f.Stretches)
		or = append(or, fmt.Sprintf("(feed = 'mti' AND t >= %s AND t <= %s AND id IN (%s))", ts(lo.Add(-time.Hour)), ts(hi), OwnedSQL(cmpOr(f.TrackFiles, dataset), f.Stretches, f.By)))
	}
	if f.Address != "" && !f.To.Before(f.From) {
		q := fmt.Sprintf("(feed = 'self_reports' AND address = %s AND t >= %s AND t <= %s", quote(f.Address), ts(f.From), ts(f.To))
		if f.System != "" {
			q += " AND level = " + quote(f.System)
		}
		or = append(or, q+")")
	}
	if len(f.IDs) > 0 {
		or = append(or, "id IN ("+list1(f.IDs)+")")
	}
	if len(or) == 0 {
		return []Item{}, nil
	}
	where := "dataset = " + quote(dataset) + " AND (" + strings.Join(or, " OR ") + ")"
	if !f.By.IsZero() {
		where += " AND avail <= " + ts(f.By)
	}
	out, err := s.items(big(ctx), where+" ORDER BY t, id LIMIT 1 BY id LIMIT 200000")
	if out == nil {
		out = []Item{}
	}
	return out, err
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Spot is a place of a track at a moment.
type Spot struct {
	T        int64 // milliseconds
	Lon, Lat float64
}

// Stretches returns the places of some stretches of tracks, each of their
// points once, as the points issued by a moment say (all for a zero moment).
func (s *Store) Stretches(ctx context.Context, dataset string, ps []Stretch, by time.Time) (map[string][]Spot, error) {
	out := map[string][]Spot{}
	if len(ps) == 0 {
		return out, nil
	}
	limit := ""
	if !by.IsZero() {
		limit = " AND issued <= " + ts(by)
	}
	rows, err := s.Conn.Query(big(ctx), fmt.Sprintf(`SELECT track, toUnixTimestamp64Milli(t), argMax(lon, issued), argMax(lat, issued) FROM tracks
		WHERE dataset = %s AND track IN (%s)%s AND %s GROUP BY track, t ORDER BY track, t`, quote(dataset), list1(tracksOf(ps)), limit, partsSQL("track", "t", ps)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var p Spot
		if err := rows.Scan(&id, &p.T, &p.Lon, &p.Lat); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}

// EntitiesAt returns some entities as believed at a moment, or as known now for
// a zero moment. Those not issued by then are left out.
func (s *Store) EntitiesAt(ctx context.Context, dataset string, ids []string, at time.Time) ([]Entity, error) {
	if len(ids) == 0 {
		return []Entity{}, nil
	}
	q := "SELECT " + entityColumns + " FROM entities WHERE dataset = " + quote(dataset) + " AND entity IN (" + list1(ids) + ")"
	if !at.IsZero() {
		q += " AND issued <= " + ts(at)
	}
	return s.entities(ctx, q+" ORDER BY entity, version DESC LIMIT 1 BY entity")
}
