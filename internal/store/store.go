// Package store is the only code that talks to ClickHouse.
package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/ch-go"
	"github.com/ClickHouse/ch-go/chpool"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"go.uber.org/zap"
)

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
}

// Open connects, waiting for the database to come up, and creates the tables.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: strings.Split(cfg.Addr, ","), Auth: clickhouse.Auth{Database: cfg.Database, Username: cfg.User, Password: cfg.Password},
		MaxOpenConns: 24, MaxIdleConns: 8, DialTimeout: 5 * time.Second,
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
	for _, q := range schema(cfg.RetentionDays) {
		if err := conn.Exec(ctx, q); err != nil {
			return nil, fmt.Errorf("schema: %w\n%s", err, q)
		}
	}
	fast, err := chpool.New(ctx, chpool.Options{
		ClientOptions: ch.Options{Address: strings.Split(cfg.Addr, ",")[0], Database: cfg.Database, User: cfg.User, Password: cfg.Password,
			Logger: zap.NewNop(), Compression: ch.CompressionDisabled,
			Settings: []ch.Setting{{Key: "local_filesystem_read_prefetch", Value: "1"}}},
		MaxConns: 24, MinConns: 1,
	})
	if err != nil {
		return nil, err
	}
	return &Store{conn, fast}, nil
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
}

func (s *Store) Datasets(ctx context.Context) ([]Dataset, error) {
	rows, err := s.Conn.Query(ctx, `SELECT name, prefix,
		if(status = 'loading' AND name NOT IN (SELECT dataset FROM loads FINAL WHERE `+held+`), 'failed', status) AS st,
		if(st = 'failed' AND status = 'loading', 'The load was interrupted. Load it again to continue.', message), t_min, t_max, measurements, tracks, truth, created
		FROM datasets FINAL WHERE NOT deleted ORDER BY created DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dataset
	for rows.Next() {
		var d Dataset
		if err := rows.Scan(&d.Name, &d.Prefix, &d.Status, &d.Message, &d.From, &d.To, &d.Measurements, &d.Tracks, &d.Truth, &d.Created); err != nil {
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

// Clear removes a dataset's data, so that it can be loaded afresh.
func (s *Store) Clear(ctx context.Context, name string) error {
	for _, t := range dataTables {
		rows, err := s.Conn.Query(ctx, `SELECT DISTINCT partition_id FROM system.parts
			WHERE database = currentDatabase() AND table = ? AND active AND startsWith(partition, ?)`, t, "('"+name+"',")
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if err := s.Conn.Exec(ctx, "ALTER TABLE "+t+" DROP PARTITION ID "+quote(id)); err != nil {
				return err
			}
		}
	}
	for _, t := range []string{"orbits", "sensors", "tasks", "loaded_files", "scores", "matches", "faults"} {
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
