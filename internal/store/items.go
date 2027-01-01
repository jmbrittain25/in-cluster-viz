package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Shape is what the map draws of an item besides its mark.
type Shape struct {
	Ring  [][2]float64 `json:"ring,omitempty"`  // region or footprint: lon, lat, not closed
	Line  [][2]float64 `json:"line,omitempty"`  // bearing, from below the satellite outwards
	Sigma float64      `json:"sigma,omitempty"` // of the bearing, in degrees
}

// Item is one measurement file of a run, as the map needs it.
type Item struct {
	Feed      string    `json:"feed"`
	ID        string    `json:"id"`
	Collected time.Time `json:"collected"`
	Available time.Time `json:"available"`
	// Located says that Lon and Lat are a measured position. If not, they are
	// only where to put the mark: the middle of a region or an image.
	Located    bool      `json:"located"`
	Lon        float64   `json:"lon"`
	Lat        float64   `json:"lat"`
	EE, EN, NN float32   `json:"-"`
	Kind       wire.Kind `json:"kind"`
	Level      string    `json:"level"` // signals: how much it tells; imagery: optical or sar; self reports: the system
	Sensor     string    `json:"sensor"`
	Class      string    `json:"class,omitempty"` // likeliest class or emitter
	Prob       float32   `json:"prob,omitempty"`
	Name       string    `json:"name,omitempty"`
	Address    string    `json:"address,omitempty"` // that a self report gives as its own
	Ref        string    `json:"ref,omitempty"`     // the image of a classification
	Dir        float32   `json:"dir"`               // degrees: to the radar, of the object, or of the bearing
	Speed      float32   `json:"speed"`             // m/s: range rate, or over ground
	Length     float32   `json:"length,omitempty"`
	Width      float32   `json:"width,omitempty"`
	Shape      Shape     `json:"-"`
	Key        string    `json:"key"`
	Size       int64     `json:"size"`
}

// box is the area an item covers. East may run past 180.
func (m *Item) box() geo.Box {
	b := geo.NoBox()
	at := m.Lon
	if m.Located || len(m.Shape.Ring)+len(m.Shape.Line) == 0 {
		b.Add(m.Lon, m.Lat)
	}
	for _, line := range [][][2]float64{m.Shape.Ring, m.Shape.Line} {
		for _, p := range line {
			at += math.Remainder(p[0]-at, 360)
			b.Add(at, p[1])
		}
	}
	return b
}

func mercator(lon, lat float64) (mx, my uint32) {
	f := func(v float64) uint32 { return uint32(max(0, min(4294967295, math.Floor(v*4294967296)))) }
	return f(geo.MercX(lon)), f(geo.MercY(max(-geo.MaxMercLat, min(geo.MaxMercLat, lat))))
}

func (s *Store) InsertItems(ctx context.Context, dataset string, items []Item) error {
	if len(items) == 0 {
		return nil
	}
	b, err := s.Conn.PrepareBatch(ctx, `INSERT INTO items (dataset, feed, id, t, avail, located, lon, lat, mx, my, cee, cen, cnn, west, east, south, north,
		kind, level, sensor, class, prob, name, address, ref, dir, speed, length, width, shape, key, size)`)
	if err != nil {
		return err
	}
	for i := range items {
		m := &items[i]
		x := m.box()
		mx, my := mercator(m.Lon, m.Lat)
		shape := ""
		if len(m.Shape.Ring)+len(m.Shape.Line) > 0 {
			j, err := json.Marshal(m.Shape)
			if err != nil {
				return err
			}
			shape = string(j)
		}
		if err := b.Append(dataset, m.Feed, m.ID, m.Collected, m.Available, m.Located, m.Lon, m.Lat, mx, my, m.EE, m.EN, m.NN,
			float32(x.Lon0), float32(x.Lon1), float32(x.Lat0), float32(x.Lat1), m.Kind.String(), m.Level, m.Sensor, m.Class, m.Prob, m.Name, m.Address, m.Ref,
			m.Dir, m.Speed, m.Length, m.Width, shape, m.Key, uint64(m.Size)); err != nil {
			return err
		}
	}
	return b.Send()
}

// StoredItems lists the keys of the items that arrived at or after a moment:
// what a watcher that starts again must not store twice.
func (s *Store) StoredItems(ctx context.Context, dataset string, since time.Time) (map[string]bool, error) {
	return s.keys(ctx, "SELECT key FROM items WHERE dataset = "+quote(dataset)+" AND avail >= "+ts(since))
}

// StoredTracks lists the same for track files.
func (s *Store) StoredTracks(ctx context.Context, dataset string, since time.Time) (map[string]bool, error) {
	// The tracks go in before what lies beside them. Those of an attempt that
	// stopped in between would come twice.
	q := quote(dataset)
	if err := s.Conn.Exec(ctx, fmt.Sprintf("DELETE FROM tracks WHERE dataset = %[1]s AND issued >= %[2]s AND (track, t, issued) NOT IN (SELECT track, t, issued FROM track_files WHERE dataset = %[1]s AND issued >= %[2]s)", q, ts(since))); err != nil {
		return nil, err
	}
	return s.keys(ctx, "SELECT key FROM track_files WHERE dataset = "+quote(dataset)+" AND issued >= "+ts(since))
}

func (s *Store) keys(ctx context.Context, q string) (map[string]bool, error) {
	rows, err := s.Conn.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// ItemFilter chooses items by time, feed and more.
type ItemFilter struct {
	Feeds []string
	Window
	// ByArrival takes Window as when files arrived instead of when they were
	// measured.
	ByArrival bool
	// Known, if set, leaves out what had not arrived by then.
	Known time.Time
	Filter
	Ref string // only those that belong to this image
}

// sql is the condition. The window holds both its ends, so that what arrives at
// the very moment shown is there.
func (f ItemFilter) sql(dataset string) string {
	q := "dataset = " + quote(dataset) + " AND feed IN (" + list1(f.Feeds) + ")"
	if len(f.Feeds) == 0 {
		return q + " AND 0"
	}
	if f.ByArrival {
		q += fmt.Sprintf(" AND avail >= %s AND avail <= %s AND toStartOfTenMinutes(t) <= toStartOfTenMinutes(%s)", ts(f.From), ts(f.To), ts(f.To))
	} else {
		q += fmt.Sprintf(" AND %s AND t >= %s AND t <= %s", buckets(f.From, f.To), ts(f.From), ts(f.To))
	}
	if !f.Known.IsZero() {
		q += " AND avail <= " + ts(f.Known)
	}
	if len(f.Kinds) > 0 {
		var k []string
		for _, x := range f.Kinds {
			k = append(k, x.String())
		}
		// Signals and images are of no one kind.
		q += " AND kind IN (" + list1(append(k, "unknown")) + ")"
	}
	if f.Sensor != "" {
		q += " AND sensor = " + quote(f.Sensor)
	}
	if f.Ref != "" {
		q += " AND ref = " + quote(f.Ref)
	}
	return q
}

// inBox is the condition that an item's area may show in a box.
func inBox(b geo.Box) string {
	q := fmt.Sprintf(" AND south <= %g AND north >= %g", b.Lat1, b.Lat0)
	if b.Lon1-b.Lon0 >= 360 {
		return q
	}
	var parts []string
	for _, d := range [3]float64{-360, 0, 360} {
		parts = append(parts, fmt.Sprintf("(west <= %g AND east >= %g)", b.Lon1+d, b.Lon0+d))
	}
	return q + " AND (" + strings.Join(parts, " OR ") + ")"
}

const itemColumns = `toString(feed), id, t, avail, located, lon, lat, cee, cen, cnn, toUInt8(kind), toString(level), toString(sensor), toString(class), prob, name, address, ref, dir, speed, length, width, shape, key, size`

func (s *Store) items(ctx context.Context, where string) ([]Item, error) {
	rows, err := s.Conn.Query(ctx, "SELECT "+itemColumns+" FROM items WHERE "+where)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		var m Item
		var k uint8
		var shape string
		var size uint64
		if err := rows.Scan(&m.Feed, &m.ID, &m.Collected, &m.Available, &m.Located, &m.Lon, &m.Lat, &m.EE, &m.EN, &m.NN, &k, &m.Level, &m.Sensor, &m.Class, &m.Prob,
			&m.Name, &m.Address, &m.Ref, &m.Dir, &m.Speed, &m.Length, &m.Width, &shape, &m.Key, &size); err != nil {
			return nil, err
		}
		m.Kind, m.Size = wire.Kind(k), int64(size)
		if shape != "" {
			if err := json.Unmarshal([]byte(shape), &m.Shape); err != nil {
				return nil, err
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Items returns what shows in a view, newest first. Of points that would lie on
// each other it returns the newest: cell is the width in pixels within which
// they count as one.
func (s *Store) Items(ctx context.Context, dataset string, v View, f ItemFilter, cell, limit int) ([]Item, error) {
	sh := 32 - v.Level
	by := "t"
	if f.ByArrival {
		by = "avail"
	}
	// Footprints and lines at one place differ, so only points are thinned.
	one := fmt.Sprintf(`if(shape = '', intDiv(bitShiftRight(mx, %d), %d)::UInt64, cityHash64(id)), if(shape = '', intDiv(bitShiftRight(my, %[1]d), %[2]d), 0)`, sh, max(1, cell))
	return s.items(ctx, fmt.Sprintf("%s%s ORDER BY %s DESC, id LIMIT 1 BY feed, kind, level, %s LIMIT %d", f.sql(dataset), inBox(v.Box()), by, one, limit))
}

// CountItems counts what is in view, by feed.
func (s *Store) CountItems(ctx context.Context, dataset string, v View, f ItemFilter) (map[string]uint64, error) {
	rows, err := s.Conn.Query(ctx, "SELECT toString(feed), count() FROM items WHERE "+f.sql(dataset)+inBox(v.Box())+" GROUP BY feed")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var k string
		var n uint64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// NewestItems tells when the newest file of each feed that had arrived by a
// moment did so, or was measured. The times are in milliseconds.
func (s *Store) NewestItems(ctx context.Context, dataset string, feeds []string, by time.Time, byArrival bool) (map[string]int64, error) {
	col := "t"
	if byArrival {
		col = "avail"
	}
	rows, err := s.Conn.Query(ctx, fmt.Sprintf("SELECT toString(feed), toUnixTimestamp64Milli(max(%s)) FROM items WHERE dataset = %s AND feed IN (%s) AND avail <= %s GROUP BY feed",
		col, quote(dataset), list1(feeds), ts(by)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var t int64
		if err := rows.Scan(&k, &t); err != nil {
			return nil, err
		}
		out[k] = t
	}
	return out, rows.Err()
}

// ItemsByID returns items in no given order. Those that are not there are left out.
func (s *Store) ItemsByID(ctx context.Context, dataset string, ids ...string) ([]Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.items(ctx, "dataset = "+quote(dataset)+" AND id IN ("+list1(ids)+") LIMIT 1 BY id")
}

// ItemsOf returns the classifications of an image.
func (s *Store) ItemsOf(ctx context.Context, dataset, image string) ([]Item, error) {
	return s.items(ctx, "dataset = "+quote(dataset)+" AND feed = 'classification' AND ref = "+quote(image)+" ORDER BY prob DESC, id LIMIT 1 BY id LIMIT 5000")
}

// FeedBin counts the files of one feed in one step of time.
type FeedBin struct {
	Feed string    `json:"feed"`
	T    time.Time `json:"t"`
	N    uint64    `json:"n"`
}

// FeedDelay is how long the files of one feed took to arrive.
type FeedDelay struct {
	Feed string  `json:"feed"`
	N    uint64  `json:"n"`
	Min  float64 `json:"min"` // seconds, as the rest
	P10  float64 `json:"p10"`
	P50  float64 `json:"p50"`
	P90  float64 `json:"p90"`
	Max  float64 `json:"max"`
	// Bins counts files by delay: bin i starts at 10^(i/4) seconds.
	Bins []uint64 `json:"bins"`
}

const delayBins = 25 // up to about 12 days

// ItemHistogram counts files over time, by when they were measured or arrived.
func (s *Store) ItemHistogram(ctx context.Context, dataset string, w Window, step time.Duration, byArrival bool) ([]FeedBin, error) {
	col, sec := "t", max(60, int(step.Seconds()))
	if byArrival {
		col = "avail"
	}
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT toString(feed), toDateTime(intDiv(toUnixTimestamp64Milli(%[1]s), %[2]d) * %[3]d, 'UTC') AS b, count() FROM items
		WHERE dataset = %[4]s AND %[1]s >= %[5]s AND %[1]s <= %[6]s GROUP BY feed, b ORDER BY feed, b`, col, sec*1000, sec, quote(dataset), ts(w.From), ts(w.To)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FeedBin{}
	for rows.Next() {
		var b FeedBin
		if err := rows.Scan(&b.Feed, &b.T, &b.N); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) ItemDelays(ctx context.Context, dataset string, w Window) ([]FeedDelay, error) {
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT toString(feed), count(), toFloat64(min(d)), arrayMap(x -> toFloat64(x), quantiles(0.1, 0.5, 0.9)(d)), toFloat64(max(d)),
			arrayMap(i -> countEqual(groupArray(b), i), range(%d))
		FROM (SELECT feed, (toUnixTimestamp64Milli(avail) - toUnixTimestamp64Milli(t)) / 1000 AS d, toUInt8(least(%d, greatest(0, floor(log10(greatest(d, 1)) * 4)))) AS b
			FROM items WHERE dataset = %s AND avail >= %s AND avail <= %s) GROUP BY feed ORDER BY feed`, delayBins, delayBins-1, quote(dataset), ts(w.From), ts(w.To)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FeedDelay{}
	for rows.Next() {
		var d FeedDelay
		var q []float64
		if err := rows.Scan(&d.Feed, &d.N, &d.Min, &q, &d.Max, &d.Bins); err != nil {
			return nil, err
		}
		d.P10, d.P50, d.P90 = q[0], q[1], q[2]
		out = append(out, d)
	}
	return out, rows.Err()
}
