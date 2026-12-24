package store

import (
	"context"
	"fmt"
	"math/bits"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/proto"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// View is a rectangle of pixels on a square web-mercator world that is
// 2^Level pixels wide. X0 may lie outside the world; it wraps.
type View struct {
	Level  uint
	X0, Y0 int64
	W, H   int
}

func (v View) World() int64 { return 1 << v.Level }

// Box is the part of the Earth in view.
func (v View) Box() geo.Box {
	w := float64(v.World())
	b := geo.Box{Lon0: geo.MercLon(float64(v.X0) / w), Lon1: geo.MercLon((float64(v.X0) + float64(v.W)) / w),
		Lat0: geo.MercLat((float64(v.Y0) + float64(v.H)) / w), Lat1: geo.MercLat(float64(v.Y0) / w)}
	// The map draws what lies beyond its top and bottom on those edges.
	if b.Lat0 <= -geo.MaxMercLat {
		b.Lat0 = -90
	}
	if b.Lat1 >= geo.MaxMercLat {
		b.Lat1 = 90
	}
	return b
}

// Window is a span of time, including From but not To.
type Window struct{ From, To time.Time }

type cellRange struct{ lo, hi uint64 }

const cellBits = 16 // cells are 1/65536 of the world

// cover lists the ranges of Morton-ordered cells that hold a view. It may take
// in a little more than the view, never less.
func (v View) cover() []cellRange {
	world := v.World()
	w := int64(v.W)
	y0, y1 := max(0, v.Y0), min(world, v.Y0+int64(v.H))
	if y0 >= y1 {
		return nil
	}
	x0 := ((v.X0 % world) + world) % world
	spans := [][2]int64{{x0, min(x0+w, world)}}
	if w >= world {
		spans = [][2]int64{{0, world}}
	} else if x0+w > world {
		spans = append(spans, [2]int64{0, x0 + w - world})
	}
	// Stop splitting at squares about an eighth of the longer side.
	stop := int(v.Level) - bits.Len64(uint64(max(w, y1-y0))) + 4
	stop = max(0, min(stop, cellBits))
	var out []cellRange
	for _, s := range spans {
		var walk func(depth int, x, y int64)
		walk = func(depth int, x, y int64) {
			// This square's bounds in view pixels. Above the view's own level a
			// square is smaller than a pixel, so compare on a finer grid.
			sh := uint(cellBits - depth)
			toCell := func(p int64) int64 { // pixel edge to cell units, rounded outwards by the caller
				if v.Level <= cellBits {
					return p << (cellBits - v.Level)
				}
				return p >> (v.Level - cellBits)
			}
			ax, bx, ay, by := toCell(s[0]), toCell(s[1]-1)+1, toCell(y0), toCell(y1-1)+1
			if v.Level < cellBits {
				bx, by = toCell(s[1]), toCell(y1)
			}
			cx0, cx1, cy0, cy1 := x<<sh, (x+1)<<sh, y<<sh, (y+1)<<sh
			if cx1 <= ax || cx0 >= bx || cy1 <= ay || cy0 >= by {
				return
			}
			inside := cx0 >= ax && cx1 <= bx && cy0 >= ay && cy1 <= by
			if inside || depth >= stop {
				lo := morton(uint32(cx0), uint32(cy0))
				out = append(out, cellRange{lo, lo + 1<<(2*sh) - 1})
				return
			}
			for q := int64(0); q < 4; q++ {
				walk(depth+1, x*2+q&1, y*2+q>>1)
			}
		}
		walk(0, 0, 0)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].lo < out[j].lo })
	merged := out[:0]
	for _, r := range out {
		if n := len(merged); n > 0 && r.lo <= merged[n-1].hi+1 {
			merged[n-1].hi = max(merged[n-1].hi, r.hi)
		} else {
			merged = append(merged, r)
		}
	}
	return merged
}

func morton(x, y uint32) uint64 {
	s := func(v uint32) uint64 {
		n := uint64(v & 0xffff)
		n = (n | n<<8) & 0x00ff00ff
		n = (n | n<<4) & 0x0f0f0f0f
		n = (n | n<<2) & 0x33333333
		n = (n | n<<1) & 0x55555555
		return n
	}
	return s(x) | s(y)<<1
}

func coverSQL(rs []cellRange, shift uint) string {
	if len(rs) == 1 && rs[0].lo == 0 && rs[0].hi == 1<<32-1 {
		return ""
	}
	var parts []string
	for _, r := range rs {
		parts = append(parts, fmt.Sprintf("cell BETWEEN %d AND %d", r.lo>>shift, r.hi>>shift))
	}
	return " AND (" + strings.Join(parts, " OR ") + ")"
}

// Filter narrows measurements. Kinds is answered from the totals; a sensor
// needs the raw rows and is slower.
type Filter struct {
	Kinds  []wire.Kind // empty means all
	Sensor string
}

func (f Filter) kindSQL() string {
	if len(f.Kinds) == 0 {
		return ""
	}
	var k []string
	for _, x := range f.Kinds {
		k = append(k, quote(x.String()))
	}
	return " AND kind IN (" + strings.Join(k, ",") + ")"
}

func ceil(t time.Time, d time.Duration) time.Time {
	if f := t.Truncate(d); !f.Equal(t) {
		return f.Add(d)
	}
	return t
}

// pieces builds a UNION over the cheapest tables that answer a window exactly:
// whole hours and minutes (and six hours at a time) from the totals, ragged ends from raw rows. Every
// piece yields p (pixel index), kind, n, last, sigma and value.
func pieces(dataset string, v View, w Window, f Filter) string {
	cover := v.cover()
	if len(cover) == 0 || !w.From.Before(w.To) {
		return ""
	}
	width := min(int64(v.W), v.World())
	pixel := func(x, y string) (p, where string) {
		px := fmt.Sprintf("bitAnd(%s - (%d), %d)", x, v.X0, v.World()-1)
		py := fmt.Sprintf("(%s - (%d))", y, v.Y0)
		return fmt.Sprintf("toUInt32(%s * %d + %s)", py, width, px),
			fmt.Sprintf(" AND %s < %d AND %s >= 0 AND %s < %d", px, width, py, py, v.H)
	}
	var out []string
	ds := quote(dataset)
	raw := func(from, to time.Time) {
		if !from.Before(to) {
			return
		}
		sh := 32 - v.Level
		p, where := pixel(fmt.Sprintf("bitShiftRight(mx, %d)", sh), fmt.Sprintf("bitShiftRight(my, %d)", sh))
		if f.Sensor != "" {
			where += " AND sensor = " + quote(f.Sensor)
		}
		out = append(out, fmt.Sprintf(`SELECT %s AS p, kind, 1::UInt64 AS n, t AS last, %s AS sigma, value FROM measurements
			WHERE dataset = %s AND toStartOfTenMinutes(t) BETWEEN toStartOfTenMinutes(%s) AND toStartOfTenMinutes(%s)
			AND t >= %s AND t < %s%s%s%s`, p, SigmaSQL, ds, ts(from), ts(to), ts(from), ts(to), coverSQL(cover, 0), where, f.kindSQL()))
	}
	totals := func(table string, level uint, from, to time.Time) {
		if !from.Before(to) {
			return
		}
		sh := level - v.Level
		p, where := pixel(fmt.Sprintf("bitShiftRight(cx, %d)", sh), fmt.Sprintf("bitShiftRight(cy, %d)", sh))
		out = append(out, fmt.Sprintf(`SELECT %s AS p, kind, n, last, sigma, value FROM %s
			WHERE dataset = %s AND t >= toDateTime(%d, 'UTC') AND t < toDateTime(%d, 'UTC')%s%s%s`,
			p, table, ds, from.Unix(), to.Unix(), coverSQL(cover, 2*(cellBits-level)), where, f.kindSQL()))
	}
	h0, h1 := ceil(w.From, time.Hour), w.To.Truncate(time.Hour)
	s0, s1 := ceil(w.From, 6*time.Hour), w.To.Truncate(6*time.Hour)
	m0, m1 := ceil(w.From, time.Minute), w.To.Truncate(time.Minute)
	switch {
	case f.Sensor != "" || v.Level > FineLevel || !m0.Before(m1):
		raw(w.From, w.To)
	case v.Level > MinuteLevel:
		if !h0.Before(h1) {
			raw(w.From, w.To)
			break
		}
		raw(w.From, h0)
		totals("cells_hour_fine", FineLevel, h0, h1)
		raw(h1, w.To)
	default:
		raw(w.From, m0)
		if h0.Before(h1) {
			totals("cells_minute", MinuteLevel, m0, h0)
			hours, six, level := "cells_hour", "cells_six_hours", uint(MinuteLevel)
			if v.Level <= CoarseLevel {
				hours, six, level = "cells_hour_coarse", "cells_six_hours_coarse", CoarseLevel
			}
			if s0.Before(s1) {
				totals(hours, level, h0, s0)
				totals(six, level, s0, s1)
				totals(hours, level, s1, h1)
			} else {
				totals(hours, level, h0, h1)
			}
			totals("cells_minute", MinuteLevel, h1, m1)
		} else {
			totals("cells_minute", MinuteLevel, m0, m1)
		}
		raw(m1, w.To)
	}
	return strings.Join(out, " UNION ALL ")
}

// Mode is what a measurement pixel shows.
type Mode string

const (
	ByType  Mode = "type"  // domain and age band of the newest measurement
	ByAge   Mode = "age"   // age of the newest measurement
	ByCount Mode = "count" // how many
	BySigma Mode = "sigma" // mean uncertainty
	ByValue Mode = "value" // mean value
)

// The fixed colour scales. Fixed scales keep a colour's meaning while the user
// zooms or scrubs. Counts run 1 to 10,000 and uncertainty 10 m to 10 km, both
// logarithmic.
const ValueMax = 40

// Pixels is a sparse picture: V[i] is the code of pixel P[i]. For ByType the
// code is age band * 4 + kind; otherwise it runs 0..255 along the scale.
type Pixels struct {
	P []uint32
	V []uint8
	// Width is the row length the pixel indexes use.
	Width int
}

func (s *Store) Pixels(ctx context.Context, dataset string, v View, w Window, f Filter, m Mode) (*Pixels, error) {
	out := &Pixels{Width: int(min(int64(v.W), v.World()))}
	src := pieces(dataset, v, w, f)
	if src == "" {
		return out, nil
	}
	span := max(1, w.To.Sub(w.From).Milliseconds())
	age := fmt.Sprintf("greatest(0, %d - toUnixTimestamp64Milli(max(last)))", w.To.UnixMilli())
	var code string
	switch m {
	case ByAge:
		code = fmt.Sprintf("least(255, %s * 255 / %d)", age, span)
	case ByCount:
		code = "least(255, log10(sum(n)) * 63.75)"
	case BySigma:
		code = "least(255, greatest(0, log10(greatest(1, sum(sigma) / sum(n))) - 1) * 85)"
	case ByValue:
		code = fmt.Sprintf("least(255, greatest(0, sum(value) / sum(n) * 255 / %d))", ValueMax)
	default:
		code = fmt.Sprintf("least(3, intDiv(%s * 4, %d)) * 4 + toUInt8(argMax(kind, last))", age, span)
	}
	var p proto.ColUInt32
	var c proto.ColUInt8
	err := s.fast.Do(ctx, ch.Query{
		Body:     "SELECT p, toUInt8(" + code + ") AS v FROM (" + src + ") GROUP BY p ORDER BY p",
		Settings: []ch.Setting{ch.SettingInt("max_execution_time", 30)},
		Result:   proto.Results{{Name: "p", Data: &p}, {Name: "v", Data: &c}},
		OnResult: func(context.Context, proto.Block) error {
			out.P = append(out.P, p...)
			out.V = append(out.V, c...)
			return nil
		},
	})
	return out, err
}

// Count is the number of measurements in a view.
func (s *Store) Count(ctx context.Context, dataset string, v View, w Window, f Filter) (uint64, error) {
	src := pieces(dataset, v, w, f)
	if src == "" {
		return 0, nil
	}
	var n uint64
	err := s.Conn.QueryRow(ctx, "SELECT sum(n) FROM ("+src+")").Scan(&n)
	return n, err
}

// Measurement is one stored row.
type Measurement struct {
	T        time.Time `json:"t"`
	Received time.Time `json:"received"`
	Lon      float32   `json:"lon"`
	Lat      float32   `json:"lat"`
	Alt      float32   `json:"alt"`
	EE       float32   `json:"ee"`
	EN       float32   `json:"en"`
	NN       float32   `json:"nn"`
	UU       float32   `json:"uu"`
	Kind     string    `json:"type"`
	Value    float32   `json:"value"`
	Sensor   string    `json:"sensor"`
	Track    string    `json:"track"`
}

// Measurements returns up to limit raw rows in a view, newest first if asked.
func (s *Store) Measurements(ctx context.Context, dataset string, v View, w Window, f Filter, limit int, newest bool) ([]Measurement, error) {
	cover := v.cover()
	if len(cover) == 0 {
		return nil, nil
	}
	sh := 32 - v.Level
	px := fmt.Sprintf("bitAnd(bitShiftRight(mx, %d) - (%d), %d)", sh, v.X0, v.World()-1)
	py := fmt.Sprintf("(bitShiftRight(my, %d) - (%d))", sh, v.Y0)
	q := fmt.Sprintf(`SELECT t, t_recv, lon, lat, alt, cee, cen, cnn, cuu, toString(kind), value, toString(sensor), toString(track) FROM measurements
		WHERE dataset = %s AND toStartOfTenMinutes(t) BETWEEN toStartOfTenMinutes(%s) AND toStartOfTenMinutes(%s)
		AND t >= %s AND t < %s%s AND %s < %d AND %s >= 0 AND %s < %d%s`, quote(dataset), ts(w.From), ts(w.To), ts(w.From), ts(w.To),
		coverSQL(cover, 0), px, v.W, py, py, v.H, f.kindSQL())
	if f.Sensor != "" {
		q += " AND sensor = " + quote(f.Sensor)
	}
	if newest {
		q += " ORDER BY t DESC"
	}
	rows, err := s.Conn.Query(ctx, q+fmt.Sprintf(" LIMIT %d", limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Measurement
	for rows.Next() {
		var m Measurement
		if err := rows.Scan(&m.T, &m.Received, &m.Lon, &m.Lat, &m.Alt, &m.EE, &m.EN, &m.NN, &m.UU, &m.Kind, &m.Value, &m.Sensor, &m.Track); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Bin is the number of measurements in one step of a histogram.
type Bin struct {
	T time.Time `json:"t"`
	N uint64    `json:"n"`
}

// Histogram counts measurements over time for the slider's background.
func (s *Store) Histogram(ctx context.Context, dataset string, w Window, step time.Duration) ([]Bin, error) {
	table := "cells_minute"
	if step >= time.Hour {
		table = "cells_hour"
	}
	sec := max(60, int(step.Seconds()))
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT toDateTime(intDiv(toUnixTimestamp(t), %d) * %d, 'UTC') AS b, sum(n) FROM %s
		WHERE dataset = %s AND t >= toDateTime(%d, 'UTC') AND t < toDateTime(%d, 'UTC') GROUP BY b ORDER BY b`,
		sec, sec, table, quote(dataset), w.From.Unix(), w.To.Unix()+1))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bin
	for rows.Next() {
		var b Bin
		if err := rows.Scan(&b.T, &b.N); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
