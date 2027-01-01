// Package store is the only code that talks to ClickHouse.
package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/chpool"
	"github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"go.uber.org/zap"
)

const maxConns = 24 // to ClickHouse, for each of its two clients

// Live is the name of the dataset fed by Kafka.
const Live = "live"

type Config struct {
	Addr, User, Password, Database string
	RetentionDays                  int
}

func FromEnv() Config {
	get := func(k, d string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return d
	}
	days, err := strconv.Atoi(get("VIZ_RETENTION_DAYS", "3"))
	if err != nil || days < 1 {
		days = 3
	}
	return Config{get("CLICKHOUSE_ADDR", "localhost:9000"), get("CLICKHOUSE_USER", "default"),
		os.Getenv("CLICKHOUSE_PASSWORD"), get("CLICKHOUSE_DB", "viz"), days}
}

// Store holds two clients: a general one, and a columnar one for the large
// results that become pictures.
type Store struct {
	Conn driver.Conn
	fast *chpool.Pool
	keep time.Duration // how far back live data goes
}

// Open connects, waiting for the database to come up, and creates the tables.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	dialer := &patient{}
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: strings.Split(cfg.Addr, ","), Auth: clickhouse.Auth{Database: cfg.Database, Username: cfg.User, Password: cfg.Password},
		MaxOpenConns: maxConns, MaxIdleConns: 8, DialTimeout: patience + time.Second,
		DialContext: func(ctx context.Context, addr string) (net.Conn, error) { return dialer.DialContext(ctx, "tcp", addr) },
		Settings: clickhouse.Settings{"max_execution_time": 0,
			// Ask the disk for all columns at once. On a slow or networked disk
			// that makes the first look at a moment several times faster.
			"local_filesystem_read_prefetch": 1},
	})
	if err != nil {
		return nil, err
	}
	for wait := time.Second; ; wait = min(wait*2, 10*time.Second) {
		if err = conn.Ping(ctx); err == nil {
			break
		}
		if ex := (*clickhouse.Exception)(nil); errors.As(err, &ex) && ex.Code == 516 {
			return nil, err // a wrong password will not come right by waiting
		}
		slog.Warn("waiting for ClickHouse", "err", err)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	for _, q := range schema() {
		if err := conn.Exec(ctx, q); err != nil {
			return nil, fmt.Errorf("schema: %w\n%s", err, q)
		}
	}
	if err := renewTracksView(ctx, conn); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	fast, err := chpool.New(ctx, chpool.Options{
		ClientOptions: ch.Options{Address: strings.Split(cfg.Addr, ",")[0], Database: cfg.Database, User: cfg.User, Password: cfg.Password,
			Logger: zap.NewNop(), Compression: ch.CompressionDisabled, Dialer: dialer, DialTimeout: patience + time.Second,
			Settings: []ch.Setting{{Key: "local_filesystem_read_prefetch", Value: "1"}}},
		MaxConns: maxConns, MinConns: 1,
	})
	if err != nil {
		return nil, err
	}
	return &Store{conn, fast, time.Duration(cfg.RetentionDays) * 24 * time.Hour}, nil
}

// renewTracksView gives a database from an earlier version the view of this one.
func renewTracksView(ctx context.Context, conn driver.Conn) error {
	var old uint64
	if err := conn.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'tracks_mv' AND NOT has(splitByNonAlpha(create_table_query), 'gee')").Scan(&old); err != nil || old == 0 {
		return err
	}
	for _, q := range schema() {
		if rest, ok := strings.CutPrefix(q, tracksView); ok {
			return conn.Exec(ctx, "ALTER TABLE tracks_mv MODIFY QUERY "+rest)
		}
	}
	return nil
}

// ask runs a query for data. After ClickHouse restarts, each connection still
// in the pool fails once, which nobody should notice: ask again while the
// answer has not begun.
func (s *Store) ask(ctx context.Context, q ch.Query) error {
	begun := false
	take := q.OnResult
	q.OnResult = func(ctx context.Context, b proto.Block) error {
		begun = begun || b.Rows > 0
		return take(ctx, b)
	}
	for try := 0; ; try++ {
		err := s.fast.Do(ctx, q)
		if err == nil || begun || try > maxConns || ctx.Err() != nil {
			return err
		}
		if ch.IsException(err) && !ch.IsErr(err, proto.ErrQueryWasCancelled) { // which is what it says when it shuts down
			return err
		}
		if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
			return err // it stayed away
		}
	}
}

// patient connects like net.Dialer, but gives a database that is restarting a
// few seconds to come back, so that people see a pause and not an error.
type patient struct{ net.Dialer }

const patience = 8 * time.Second

func (p *patient) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for {
		c, err := p.Dialer.DialContext(ctx, network, addr)
		if err == nil {
			return c, nil
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (s *Store) Close() { s.fast.Close(); s.Conn.Close() }

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

// ValidName reports whether a dataset name is safe to use anywhere.
func ValidName(s string) bool { return nameRE.MatchString(s) }

// quote makes a ClickHouse string literal.
func quote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// ident quotes a column name.
func ident(s string) string {
	return "`" + strings.NewReplacer(`\`, `\\`, "`", "\\`").Replace(s) + "`"
}

func ts(t time.Time) string { return fmt.Sprintf("fromUnixTimestamp64Milli(%d, 'UTC')", t.UnixMilli()) }

// Dataset describes one body of data the user can view.
type Dataset struct {
	Name         string    `json:"name"`
	Prefix       string    `json:"prefix"`
	Status       string    `json:"status"` // live, loading, ready or failed
	Message      string    `json:"message"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	Measurements uint64    `json:"measurements"`
	Tracks       uint64    `json:"tracks"`
	Truth        uint64    `json:"truth"`
	Created      time.Time `json:"created"`
	Updated      time.Time `json:"updated"`
	// Run says that a run of the high-fidelity simulator is behind it, which the
	// watcher follows. Its status may be running or paused, too.
	Run bool `json:"run"`
}

// Growing reports whether a run is still being written.
func (d *Dataset) Growing() bool { return d.Run && d.Status != "ready" }

// Key tells apart what a dataset held at different times, for anything kept in
// memory. Live data only grows, so there it is the same throughout.
func (d *Dataset) Key() string {
	if d.Status == "live" {
		return d.Name
	}
	if d.Growing() { // each time it starts over, it is created anew
		return fmt.Sprintf("%s@%d", d.Name, d.Created.UnixMilli())
	}
	return fmt.Sprintf("%s@%d", d.Name, d.Updated.UnixMilli())
}

func (s *Store) Datasets(ctx context.Context) ([]Dataset, error) {
	rows, err := s.Conn.Query(ctx, `SELECT name, prefix,
		if(status = 'loading' AND name NOT IN (SELECT dataset FROM loads FINAL WHERE `+held+`), 'failed', status) AS st,
		if(st = 'failed' AND status = 'loading', 'The load was interrupted. Load it again to continue.', message), t_min, t_max, measurements, tracks, truth, created, updated,
		name IN (SELECT dataset FROM runs FINAL) AS run
		FROM datasets FINAL WHERE NOT deleted ORDER BY created DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dataset
	for rows.Next() {
		var d Dataset
		if err := rows.Scan(&d.Name, &d.Prefix, &d.Status, &d.Message, &d.From, &d.To, &d.Measurements, &d.Tracks, &d.Truth, &d.Created, &d.Updated, &d.Run); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SaveDataset(ctx context.Context, d Dataset) error {
	return s.Conn.Exec(ctx, `INSERT INTO datasets (name, prefix, status, message, t_min, t_max, measurements, tracks, truth, created)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, d.Name, d.Prefix, d.Status, d.Message, d.From, d.To, d.Measurements, d.Tracks, d.Truth, d.Created)
}

// Extent finds the time range and size of a dataset from its data.
func (s *Store) Extent(ctx context.Context, d *Dataset) error {
	q := quote(d.Name)
	err := s.Conn.QueryRow(ctx, "SELECT min(t), max(last), sum(n) FROM cells_hour WHERE dataset = "+q).Scan(&d.From, &d.To, &d.Measurements)
	if err != nil {
		return err
	}
	var a, b time.Time
	for _, t := range []struct {
		name string
		n    *uint64
	}{{"tracks", &d.Tracks}, {"truth", &d.Truth}} {
		if err := s.Conn.QueryRow(ctx, "SELECT min(t), max(t), count() FROM "+t.name+" WHERE dataset = "+q).Scan(&a, &b, t.n); err != nil {
			return err
		}
		if *t.n > 0 && d.Measurements == 0 {
			d.From, d.To = a, b
		}
	}
	if d.Measurements > 0 {
		// Hourly totals start on the hour; find the true start.
		return s.Conn.QueryRow(ctx, "SELECT min(t) FROM measurements WHERE dataset = "+q+
			" AND t < "+ts(d.From.Add(time.Hour))).Scan(&d.From)
	}
	return nil
}

var dataTables = []string{"measurements", "cells_minute", "cells_hour", "cells_six_hours", "cells_hour_coarse", "cells_six_hours_coarse", "cells_hour_fine", "tracks", "truth"}

// drop removes the days of a dataset that come before a time.
func (s *Store) drop(ctx context.Context, name string, before time.Time) (dropped int, err error) {
	for _, t := range append(slices.Clone(dataTables), itemTables...) {
		rows, err := s.Conn.Query(ctx, `SELECT DISTINCT partition_id FROM system.parts
			WHERE database = currentDatabase() AND table = ? AND active AND startsWith(partition, ?)
				AND toDate(extract(partition, '\\d{4}-\\d\\d-\\d\\d')) < toDate(?)`, t, "('"+name+"',", before.UTC().Format(time.DateOnly))
		if err != nil {
			return dropped, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return dropped, err
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if err := s.Conn.Exec(ctx, "ALTER TABLE "+t+" DROP PARTITION ID "+quote(id)); err != nil {
				return dropped, err
			}
			dropped++
		}
	}
	return dropped, nil
}

// Expire removes live data that is too old to keep, a whole day at a time.
func (s *Store) Expire(ctx context.Context) error {
	cut := time.Now().Add(-s.keep)
	n, err := s.drop(ctx, Live, cut)
	if err != nil {
		return err
	}
	if n > 0 {
		slog.Info("dropped live data past its time", "before", cut.UTC().Format(time.DateOnly), "parts", n)
	}
	// The last orbit from before then still says where a satellite was after.
	q, at := quote(Live), ts(cut)
	return errors.Join(
		s.Conn.Exec(ctx, "DELETE FROM orbits WHERE dataset = "+q+" AND epoch < "+at+
			" AND (sat, epoch) NOT IN (SELECT sat, max(epoch) FROM orbits WHERE dataset = "+q+" AND epoch < "+at+" GROUP BY sat)"),
		s.Conn.Exec(ctx, "DELETE FROM tasks WHERE dataset = "+q+
			" AND id IN (SELECT id FROM tasks WHERE dataset = "+q+" GROUP BY id HAVING max(t_end) < "+at+")"))
}

// Clear removes a dataset's data, so that it can be loaded afresh.
func (s *Store) Clear(ctx context.Context, name string) error {
	for _, n := range []string{name, Fused(name)} {
		if _, err := s.drop(ctx, n, time.Date(2149, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
			return err
		}
	}
	for _, t := range []string{"orbits", "sensors", "tasks", "loaded_files", "scores", "matches", "faults", "run_docs", "findings", "entities"} {
		if err := s.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE dataset = "+quote(name)); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes a dataset and its data.
func (s *Store) Delete(ctx context.Context, name string) error {
	if err := s.Conn.Exec(ctx, `INSERT INTO datasets (name, deleted, created) VALUES (?, true, ?)`, name, time.Now()); err != nil {
		return err
	}
	return s.Clear(ctx, name)
}
