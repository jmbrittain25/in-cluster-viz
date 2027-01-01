package store

import (
	"fmt"
	"strings"
)

// Everything enters through the two "_in" tables, whichever source it came
// from. They store nothing: a view on each turns the covariance into local
// east, north, up axes, projects the position and passes the row on. Three
// more views keep running totals per map cell. Live and offline data therefore
// share one path and one set of tables.
//
// Map cells: mx and my are web-mercator coordinates scaled to 32 bits, so the
// pixel at any zoom is a bit shift. cell interleaves the top 16 bits of each
// (Morton order), so any map tile is one contiguous range of the sort key.

//
// old_parts_lifetime is short because merged-away parts otherwise wait eight
// minutes on disk, which at full rate is tens of gigabytes.

const (
	CoarseLevel = 10 // cell size of the hourly totals for views of the whole world
	MinuteLevel = 12 // cell size of the coarse totals: 1/4096 of the world
	FineLevel   = 15 // cell size of the fine hourly totals
)

// quad returns SQL for aᵀ C b, one element of a rotated covariance. sfx is
// appended to each covariance column name, for array elements.
func quad(a, b [3]string, c [6]string) string {
	m := [3][3]int{{0, 1, 2}, {1, 3, 4}, {2, 4, 5}}
	var t []string
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			if a[i] != "0" && b[j] != "0" {
				t = append(t, fmt.Sprintf("%s*%s*%s", a[i], b[j], c[m[i][j]]))
			}
		}
	}
	return "toFloat32(" + strings.Join(t, " + ") + ")"
}

// enu gives the rows of the Earth-fixed to local rotation for a position.
func enu(lon, lat string) (e, n, u [3]string) {
	so, co := "sin(radians("+lon+"))", "cos(radians("+lon+"))"
	sl, cl := "sin(radians("+lat+"))", "cos(radians("+lat+"))"
	return [3]string{"(-" + so + ")", co, "0"},
		[3]string{"(-" + sl + "*" + co + ")", "(-" + sl + "*" + so + ")", cl},
		[3]string{"(" + cl + "*" + co + ")", "(" + cl + "*" + so + ")", sl}
}

// rotated returns SQL for the six local covariance elements ee, en, eu, nn, nu, uu.
func rotated(lon, lat string, c [6]string) [6]string {
	e, n, u := enu(lon, lat)
	return [6]string{quad(e, e, c), quad(e, n, c), quad(e, u, c), quad(n, n, c), quad(n, u, c), quad(u, u, c)}
}

func dot(a [3]string, v [3]string) string {
	var t []string
	for i := range a {
		if a[i] != "0" {
			t = append(t, a[i]+"*"+v[i])
		}
	}
	return "toFloat32(" + strings.Join(t, " + ") + ")"
}

const (
	sqlMX = "toUInt32(least(4294967295., greatest(0., floor((lon / 360 + 0.5) * 4294967296.))))"
	sqlMY = "toUInt32(least(4294967295., greatest(0., floor((0.5 - asinh(tan(radians(least(85.0511287798, greatest(-85.0511287798, lat))))) / (2 * pi())) * 4294967296.))))"
	// SigmaSQL is the one-sigma semi-major axis of the horizontal ellipse.
	SigmaSQL = "sqrt(greatest(0, (cee + cnn) / 2 + sqrt(pow((cee - cnn) / 2, 2) + cen * cen)))"
	kindEnum = "Enum8('unknown' = 0, 'ground' = 1, 'maritime' = 2, 'air' = 3)"
)

func kindSQL(col string) string {
	return fmt.Sprintf("CAST(if(lower(%[1]s) IN ('ground','maritime','air'), lower(%[1]s), 'unknown') AS %[2]s)", col, kindEnum)
}

// tracksView starts the statement that makes the view behind tracks_in.
const tracksView = "CREATE MATERIALIZED VIEW IF NOT EXISTS tracks_mv TO tracks AS"

func schema() []string {
	covIn := [6]string{"xx", "xy", "xz", "yy", "yz", "zz"}
	names := [6]string{"cee", "cen", "ceu", "cnn", "cnu", "cuu"}
	measCov := make([]string, 6)
	for i, r := range rotated("lon", "lat", covIn) {
		measCov[i] = fmt.Sprintf("if(local, %s, %s) AS %s", covIn[i], r, names[i])
	}

	// The 6x6 upper triangle holds position at 1,2,3,7,8,12 and velocity at
	// 16..21 (counting from one).
	at := func(arr string, idx [6]int, base string) (o [6]string) {
		for i, k := range idx {
			o[i] = fmt.Sprintf("%s[%s%d]", arr, base, k)
		}
		return
	}
	pos, vel := [6]int{1, 2, 3, 7, 8, 12}, [6]int{16, 17, 18, 19, 20, 21}
	var trackCols []string
	e, n, u := enu("lon", "lat")
	v := [3]string{"vel[1]", "vel[2]", "vel[3]"}
	for i, a := range [3][3]string{e, n, u} {
		trackCols = append(trackCols, dot(a, v)+" AS "+[3]string{"ve", "vn", "vu"}[i])
	}
	for i, r := range rotated("lon", "lat", at("cov", pos, "")) {
		trackCols = append(trackCols, r+" AS "+names[i])
	}
	for i, r := range rotated("lon", "lat", at("cov", vel, "")) {
		trackCols = append(trackCols, r+" AS v"+names[i][1:])
	}
	// Position and velocity errors that go together make the position less
	// certain with time. What counts is their block plus its transpose.
	cross := [6]string{"2 * cov[4]", "(cov[5] + cov[9])", "(cov[6] + cov[13])", "2 * cov[10]", "(cov[11] + cov[14])", "2 * cov[15]"}
	for i, r := range rotated("lon", "lat", cross) {
		trackCols = append(trackCols, r+" AS g"+names[i][1:])
	}
	for i, r := range rotated("proj_lon[i]", "proj_lat[i]", at("proj_cov", pos, "(i - 1) * 21 + ")) {
		trackCols = append(trackCols, fmt.Sprintf("arrayMap(i -> %s, arrayEnumerate(proj_t)) AS p%s", r, names[i][1:]))
	}

	totals := func(name string) string {
		return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			dataset LowCardinality(String), t DateTime('UTC') CODEC(Delta, ZSTD), cell UInt32 CODEC(Delta, ZSTD),
			kind %s, cx SimpleAggregateFunction(any, UInt16), cy SimpleAggregateFunction(any, UInt16),
			n SimpleAggregateFunction(sum, UInt64), last SimpleAggregateFunction(max, DateTime64(3, 'UTC')),
			sigma SimpleAggregateFunction(sum, Float64), value SimpleAggregateFunction(sum, Float64)
		) ENGINE = AggregatingMergeTree PARTITION BY (dataset, toDate(t)) ORDER BY (dataset, t, cell, kind)
		SETTINGS index_granularity = 4096, old_parts_lifetime = 30`, name, kindEnum)
	}
	total := func(name, step string, level int) []string {
		sh := 16 - level
		return []string{totals(name),
			fmt.Sprintf(`CREATE MATERIALIZED VIEW IF NOT EXISTS %[1]s_mv TO %[1]s AS
				SELECT dataset, %[2]s(measurements.t) AS t, bitShiftRight(measurements.cell, %[3]d)::UInt32 AS cell, kind,
					any(bitShiftRight(mx, %[4]d))::UInt16 AS cx, any(bitShiftRight(my, %[4]d))::UInt16 AS cy,
					count() AS n, max(measurements.t) AS last, sum(%[5]s) AS sigma, sum(measurements.value) AS value
				FROM measurements GROUP BY dataset, t, cell, kind`, name, step, 2*sh, 32-level, SigmaSQL),
		}
	}
	// Six-hour totals add up hourly ones as those are written, which costs far
	// less than going through the measurements again.
	sixHours := func(name, hours string) []string {
		return []string{totals(name),
			fmt.Sprintf(`CREATE MATERIALIZED VIEW IF NOT EXISTS %[1]s_mv TO %[1]s AS
			SELECT dataset, toStartOfInterval(h.t, INTERVAL 6 HOUR, 'UTC') AS t, cell, kind, any(h.cx) AS cx, any(h.cy) AS cy,
				sum(h.n) AS n, max(h.last) AS last, sum(h.sigma) AS sigma, sum(h.value) AS value
			FROM %[2]s AS h GROUP BY dataset, t, cell, kind`, name, hours)}
	}

	out := []string{
		`CREATE TABLE IF NOT EXISTS measurements_in (
			dataset LowCardinality(String), t DateTime64(3, 'UTC'), t_recv DateTime64(3, 'UTC'),
			lon Float64, lat Float64, alt Float32,
			xx Float32, xy Float32, xz Float32, yy Float32, yz Float32, zz Float32, local Bool,
			kind LowCardinality(String), value Float32, sensor LowCardinality(String), track LowCardinality(String)
		) ENGINE = Null`,
		`CREATE TABLE IF NOT EXISTS measurements (
			dataset LowCardinality(String),
			t DateTime64(3, 'UTC') CODEC(Delta, ZSTD), t_recv DateTime64(3, 'UTC') CODEC(Delta, ZSTD),
			cell UInt32 CODEC(Delta, ZSTD), mx UInt32 CODEC(Delta, ZSTD), my UInt32 CODEC(Delta, ZSTD),
			lon Float32, lat Float32, alt Float32,
			cee Float32, cen Float32, ceu Float32, cnn Float32, cnu Float32, cuu Float32,
			kind ` + kindEnum + `, value Float32,
			sensor LowCardinality(String), track LowCardinality(String)
		) ENGINE = MergeTree PARTITION BY (dataset, toDate(t))
		ORDER BY (dataset, toStartOfTenMinutes(t), cell, t)
		SETTINGS old_parts_lifetime = 30`,
		`CREATE MATERIALIZED VIEW IF NOT EXISTS measurements_mv TO measurements AS
			SELECT dataset, t, t_recv, ` + sqlMX + ` AS mx, ` + sqlMY + ` AS my,
				mortonEncode(bitShiftRight(mx, 16)::UInt16, bitShiftRight(my, 16)::UInt16)::UInt32 AS cell,
				lon, lat, alt, ` + strings.Join(measCov, ", ") + `,
				` + kindSQL("measurements_in.kind") + ` AS kind, value, sensor, track
			FROM measurements_in`,
		`CREATE TABLE IF NOT EXISTS tracks_in (
			dataset LowCardinality(String), track String, t DateTime64(3, 'UTC'), issued DateTime64(3, 'UTC'),
			kind LowCardinality(String), lon Float64, lat Float64, alt Float32, vel Array(Float32), cov Array(Float32),
			proj_t Array(DateTime64(3, 'UTC')), proj_lon Array(Float64), proj_lat Array(Float64), proj_alt Array(Float32),
			proj_cov Array(Float32)
		) ENGINE = Null`,
		`CREATE TABLE IF NOT EXISTS tracks (
			dataset LowCardinality(String), track String,
			t DateTime64(3, 'UTC') CODEC(Delta, ZSTD), issued DateTime64(3, 'UTC') CODEC(Delta, ZSTD),
			kind ` + kindEnum + `, lon Float64, lat Float64, alt Float32, ve Float32, vn Float32, vu Float32,
			cee Float32, cen Float32, ceu Float32, cnn Float32, cnu Float32, cuu Float32,
			vee Float32, ven Float32, veu Float32, vnn Float32, vnu Float32, vuu Float32,
			gee Float32, gen Float32, geu Float32, gnn Float32, gnu Float32, guu Float32,
			proj_t Array(DateTime64(3, 'UTC')), proj_lon Array(Float64), proj_lat Array(Float64), proj_alt Array(Float32),
			pee Array(Float32), pen Array(Float32), peu Array(Float32), pnn Array(Float32), pnu Array(Float32), puu Array(Float32),
			INDEX by_track track TYPE bloom_filter GRANULARITY 1
		) ENGINE = MergeTree PARTITION BY (dataset, toDate(t))
		ORDER BY (dataset, toStartOfTenMinutes(t), track, t)
		SETTINGS index_granularity = 1024, old_parts_lifetime = 30`,
		`ALTER TABLE tracks ADD COLUMN IF NOT EXISTS gee Float32, ADD COLUMN IF NOT EXISTS gen Float32, ADD COLUMN IF NOT EXISTS geu Float32,
			ADD COLUMN IF NOT EXISTS gnn Float32, ADD COLUMN IF NOT EXISTS gnu Float32, ADD COLUMN IF NOT EXISTS guu Float32`,
		tracksView + `
			SELECT dataset, track, t, issued, ` + kindSQL("tracks_in.kind") + ` AS kind, lon, lat, alt,
				` + strings.Join(trackCols, ",\n") + `,
				proj_t, proj_lon, proj_lat, proj_alt
			FROM tracks_in`,
		`CREATE TABLE IF NOT EXISTS truth (
			dataset LowCardinality(String), object String, kind ` + kindEnum + `,
			t DateTime64(3, 'UTC') CODEC(Delta, ZSTD), lon Float64, lat Float64, alt Float32,
			ve Float32, vn Float32, vu Float32,
			INDEX by_object object TYPE bloom_filter GRANULARITY 1
		) ENGINE = MergeTree PARTITION BY (dataset, toDate(t))
		ORDER BY (dataset, toStartOfTenMinutes(t), object, t) SETTINGS index_granularity = 1024, old_parts_lifetime = 30`,
		`CREATE TABLE IF NOT EXISTS orbits (
			dataset LowCardinality(String), sat String, epoch DateTime64(3, 'UTC'), t_recv DateTime64(3, 'UTC'), omm String
		) ENGINE = ReplacingMergeTree ORDER BY (dataset, sat, epoch, t_recv)`,
		`CREATE TABLE IF NOT EXISTS sensors (
			dataset LowCardinality(String), sat String, half_fov Float64, updated DateTime64(3, 'UTC') DEFAULT now64(3)
		) ENGINE = ReplacingMergeTree(updated) ORDER BY (dataset, sat)`,
		`CREATE TABLE IF NOT EXISTS tasks (
			dataset LowCardinality(String), id String, version UInt32, t_recv DateTime64(3, 'UTC'), name String,
			t_start DateTime64(3, 'UTC'), t_end DateTime64(3, 'UTC'), status LowCardinality(String), priority UInt8,
			sat String, polygon Array(Tuple(Float64, Float64))
		) ENGINE = ReplacingMergeTree ORDER BY (dataset, id, version, t_recv)`,
		`CREATE TABLE IF NOT EXISTS datasets (
			name String, prefix String, status LowCardinality(String), message String,
			t_min DateTime64(3, 'UTC'), t_max DateTime64(3, 'UTC'), measurements UInt64, tracks UInt64, truth UInt64,
			created DateTime64(3, 'UTC'), updated DateTime64(3, 'UTC') DEFAULT now64(3), deleted Bool DEFAULT false
		) ENGINE = ReplacingMergeTree(updated) ORDER BY name`,
		`CREATE TABLE IF NOT EXISTS loaded_files (
			dataset String, key String, size UInt64, done Bool DEFAULT true, at DateTime64(3) DEFAULT now64(3),
			etag String
		) ENGINE = ReplacingMergeTree(at) ORDER BY (dataset, key)`,
		`ALTER TABLE loaded_files ADD COLUMN IF NOT EXISTS etag String`,
		// Who is loading what. See claim.
		`CREATE TABLE IF NOT EXISTS loads (
			dataset String, owner String, since DateTime64(3), beat DateTime64(3) DEFAULT now64(3), done Bool DEFAULT false
		) ENGINE = ReplacingMergeTree(beat) ORDER BY (dataset, owner) TTL toDateTime(beat) + INTERVAL 1 DAY`,
		// How well the tracker did, at each scored moment.
		`CREATE TABLE IF NOT EXISTS scores (
			dataset LowCardinality(String), t DateTime('UTC'), kind LowCardinality(String), lead_min UInt16,
			truth UInt32, tracks UInt32, matched UInt32, missed UInt32, false_tracks UInt32, switches UInt32,
			err_median Float32, err_p95 Float32, inside95 Float32
		) ENGINE = ReplacingMergeTree ORDER BY (dataset, lead_min, kind, t)`,
		`ALTER TABLE scores ADD COLUMN IF NOT EXISTS vel_median Float32, ADD COLUMN IF NOT EXISTS vel_inside95 Float32`,
		`CREATE TABLE IF NOT EXISTS matches (
			dataset LowCardinality(String), t DateTime('UTC'), track String, object String, err Float32
		) ENGINE = ReplacingMergeTree PARTITION BY dataset ORDER BY (dataset, t, track)`,
		// What went wrong at each scored moment: a track with no object, an
		// object with no track, or an object that changed tracks.
		`CREATE TABLE IF NOT EXISTS faults (
			dataset LowCardinality(String), t DateTime('UTC'), fault LowCardinality(String), id String
		) ENGINE = ReplacingMergeTree ORDER BY (dataset, fault, id, t)`,
	}
	out = append(out, itemsSchema...)
	out = append(out, entitySchema...)
	out = append(out, total("cells_minute", "toStartOfMinute", MinuteLevel)...)
	out = append(out, total("cells_hour", "toStartOfHour", MinuteLevel)...)
	out = append(out, sixHours("cells_six_hours", "cells_hour")...)
	out = append(out, total("cells_hour_coarse", "toStartOfHour", CoarseLevel)...)
	out = append(out, sixHours("cells_six_hours_coarse", "cells_hour_coarse")...)
	out = append(out, total("cells_hour_fine", "toStartOfHour", FineLevel)...)
	return out
}
