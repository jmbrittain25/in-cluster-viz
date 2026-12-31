package store

import "strings"

// Runs of the high-fidelity simulator keep each measurement file as one row of
// items: what the map needs to draw it, and the key of the file for the rest.
// They do not go through measurements_in, whose totals are made for sources of
// 100,000 measurements a second and know neither feeds nor late arrival.
//
// The key is in order of when things were measured. A small index on avail finds
// what arrived in some span of time: most files arrive soon after, so most
// granules hold a narrow range of it.
var itemsSchema = []string{
	`CREATE TABLE IF NOT EXISTS items (
		dataset LowCardinality(String), feed LowCardinality(String), id String,
		t DateTime64(3, 'UTC') CODEC(Delta, ZSTD), avail DateTime64(3, 'UTC') CODEC(Delta, ZSTD),
		located Bool, lon Float64, lat Float64, mx UInt32, my UInt32,
		cee Float32, cen Float32, cnn Float32,
		west Float32, east Float32, south Float32, north Float32,
		kind ` + kindEnum + `, level LowCardinality(String), sensor LowCardinality(String),
		class LowCardinality(String), prob Float32, name String, ref String,
		dir Float32, speed Float32, length Float32, width Float32,
		shape String, key String, size UInt64,
		INDEX by_avail avail TYPE minmax GRANULARITY 1, INDEX by_id id TYPE bloom_filter(0.001) GRANULARITY 1,
		INDEX by_ref ref TYPE bloom_filter GRANULARITY 1
	) ENGINE = ReplacingMergeTree PARTITION BY (dataset, toDate(t))
	ORDER BY (dataset, feed, toStartOfTenMinutes(t), t, id)
	SETTINGS index_granularity = 1024, old_parts_lifetime = 30`,
	// What a track file says beyond what the tracks table holds.
	`CREATE TABLE IF NOT EXISTS track_files (
		dataset LowCardinality(String), track String, t DateTime64(3, 'UTC'), issued DateTime64(3, 'UTC'), id String, key String,
		class LowCardinality(String), prob Float32, name String, status LowCardinality(String), hits UInt32, sources Array(String),
		INDEX by_id id TYPE bloom_filter(0.001) GRANULARITY 1, INDEX by_source sources TYPE bloom_filter(0.001) GRANULARITY 1
	) ENGINE = ReplacingMergeTree PARTITION BY (dataset, toDate(t)) ORDER BY (dataset, track, t, id)
	SETTINGS index_granularity = 1024, old_parts_lifetime = 30`,
	`ALTER TABLE truth ADD COLUMN IF NOT EXISTS heading Float32, ADD COLUMN IF NOT EXISTS phase LowCardinality(String), ADD COLUMN IF NOT EXISTS site LowCardinality(String)`,
	// Which entity each file came from, from the truth of a run.
	`CREATE TABLE IF NOT EXISTS links (
		dataset LowCardinality(String), id String, entity LowCardinality(String), feed LowCardinality(String), note LowCardinality(String),
		t DateTime64(3, 'UTC'), avail DateTime64(3, 'UTC')
	) ENGINE = ReplacingMergeTree PARTITION BY (dataset, toDate(t)) ORDER BY (dataset, id, entity)
	SETTINGS index_granularity = 1024, old_parts_lifetime = 30`,
	// Entities and sites as JSON: small lists that are read as a whole.
	`CREATE TABLE IF NOT EXISTS run_docs (
		dataset LowCardinality(String), kind LowCardinality(String), id String, body String
	) ENGINE = ReplacingMergeTree ORDER BY (dataset, kind, id)`,
	// What consistency checks beside a tracker found, see feed.Finding: a row for
	// each version of each finding.
	`CREATE TABLE IF NOT EXISTS findings (
		dataset LowCardinality(String), id String, version UInt32, issued DateTime64(3, 'UTC'), kind LowCardinality(String),
		feed LowCardinality(String), source String, other String, entity String, prob Float32, withdrawn Bool, detail String,
		files Array(String), lon Float64, lat Float64
	) ENGINE = ReplacingMergeTree ORDER BY (dataset, id, version, issued)`,
	// What a track is flagged for and what it says it is, and what a self report
	// says it is: to match them to findings.
	`ALTER TABLE track_files ADD COLUMN IF NOT EXISTS warnings Array(String), ADD COLUMN IF NOT EXISTS addresses Array(String)`,
	`ALTER TABLE items ADD COLUMN IF NOT EXISTS address String`,
	// How far the watcher is with each run. The marks are the minutes from which
	// it has to look again after a restart.
	`CREATE TABLE IF NOT EXISTS runs (
		dataset String, prefix String, identity String, clock String, in_mark String, out_mark String,
		stored DateTime64(3, 'UTC'), updated DateTime64(3, 'UTC') DEFAULT now64(3)
	) ENGINE = ReplacingMergeTree(updated) ORDER BY dataset`,
}

// itemTables are those with a partition for each dataset and day, as dataTables.
var itemTables = []string{"items", "track_files", "links"}

func list1(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = quote(s)
	}
	return strings.Join(q, ",")
}
