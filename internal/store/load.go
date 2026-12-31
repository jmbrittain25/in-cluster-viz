package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"golang.org/x/sync/errgroup"
	"gopkg.in/yaml.v3"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/orbit"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// Mapping says how a recording's files and columns relate to ours. A file
// called mapping.yaml at the prefix overrides any part of the defaults, which
// match what the simulator writes.
type Mapping struct {
	Measurements TableMap `yaml:"measurements"`
	Tracks       TableMap `yaml:"tracks"`
	Truth        TableMap `yaml:"truth"`
	Orbits       string   `yaml:"orbits"`  // folder of TLE or OMM files
	Sensors      string   `yaml:"sensors"` // folder of sensor lists
	Tasks        string   `yaml:"tasks"`   // folder of task lists
	// HalfFOVDeg applies to satellites that no sensor file names.
	HalfFOVDeg float64 `yaml:"half_fov_deg"`
	// Base is another recording, whose folders stand in for those that this one
	// does not have. It lets each run of a tracker hold only its tracks.
	Base string `yaml:"base"`
}

// holds names the kind of data that a file of the recording at prefix holds, or
// is empty for other files.
func (m *Mapping) holds(prefix, key string) string {
	for _, f := range [][2]string{{"orbits", m.Orbits}, {"sensors", m.Sensors}, {"tasks", m.Tasks},
		{"measurements", m.Measurements.Folder}, {"tracks", m.Tracks.Folder}, {"truth", m.Truth.Folder}} {
		if f[1] != "" && strings.HasPrefix(key, prefix+"/"+f[1]+"/") {
			return f[0]
		}
	}
	return ""
}

// part is the files that one recording gives to a dataset, by what they hold.
type part struct {
	Mapping
	files map[string][]objstore.Object
}

func readPart(ctx context.Context, os *objstore.Store, prefix string) (part, error) {
	p := part{files: map[string][]objstore.Object{}}
	var err error
	if p.Mapping, err = readMapping(ctx, os, prefix); err != nil {
		return p, err
	}
	files, err := os.List(ctx, prefix+"/")
	if err != nil {
		return p, err
	}
	for _, f := range files {
		if kind := p.holds(prefix, f.Key); kind != "" {
			p.files[kind] = append(p.files[kind], f)
		}
	}
	return p, nil
}

// expand lists the recordings that a prefix names: itself, those between braces
// at its end, as in archive/live/{2026-12-23,2026-12-24}, or, if it holds none
// of its own, one for each day, as the archive of live data keeps them.
func expand(prefix string, folders func(prefix string) ([]string, error)) ([]string, error) {
	if root, list, ok := strings.Cut(prefix, "{"); ok && strings.HasSuffix(list, "}") {
		var out []string
		for _, name := range strings.Split(strings.TrimSuffix(list, "}"), ",") {
			if name = strings.TrimSpace(name); name != "" && !slices.Contains(out, root+name) {
				out = append(out, root+name)
			}
		}
		return out, nil
	}
	subs, err := folders(prefix + "/")
	if err != nil {
		return nil, err
	}
	var days []string
	for _, f := range subs {
		f = strings.TrimSuffix(f, "/")
		if _, err := time.Parse(time.DateOnly, path.Base(f)); err == nil {
			days = append(days, f)
		}
	}
	if len(days) > 0 && len(days) == len(subs) {
		return days, nil
	}
	return []string{prefix}, nil
}

// NameFor is what a dataset is called when nobody names it.
func NameFor(prefix string) string {
	if _, list, ok := strings.Cut(prefix, "{"); ok {
		names := strings.Split(strings.TrimSuffix(list, "}"), ",")
		slices.Sort(names)
		return names[0] + "_to_" + names[len(names)-1]
	}
	name := path.Base(prefix)
	if name == Live {
		return strings.ReplaceAll(prefix, "/", "-")
	}
	return name
}

// readParts finds the files of the recordings that a prefix names, and those
// they take from their bases.
func readParts(ctx context.Context, os *objstore.Store, prefix string) ([]part, error) {
	prefixes, err := expand(prefix, func(p string) ([]string, error) { return os.Folders(ctx, p) })
	if err != nil {
		return nil, err
	}
	var out []part
	for _, p := range prefixes {
		ps, err := readRecording(ctx, os, p)
		if err != nil {
			return nil, err
		}
		out = append(out, ps...)
	}
	// Two that have the same base must not both bring its files.
	taken := map[string]bool{}
	for _, p := range out {
		for kind, files := range p.files {
			p.files[kind] = slices.DeleteFunc(files, func(f objstore.Object) bool {
				again := taken[f.Key]
				taken[f.Key] = true
				return again
			})
		}
	}
	return out, nil
}

func readRecording(ctx context.Context, os *objstore.Store, prefix string) ([]part, error) {
	own, err := readPart(ctx, os, prefix)
	if err != nil {
		return nil, err
	}
	if len(own.files) == 0 {
		return nil, fmt.Errorf("found no recording under %s; it should hold folders such as measurements/ and tracks/", prefix)
	}
	from := strings.Trim(own.Base, "/")
	if from == "" {
		return []part{own}, nil
	}
	base, err := readPart(ctx, os, from)
	switch {
	case err != nil:
		return nil, fmt.Errorf("base %s: %w", from, err)
	case len(base.files) == 0:
		return nil, fmt.Errorf("mapping.yaml: base says %s, but there is no recording there", from)
	case base.Base != "":
		return nil, fmt.Errorf("mapping.yaml: base says %s, which has a base itself; name that one: %s", from, base.Base)
	}
	for kind := range own.files {
		delete(base.files, kind)
	}
	return []part{own, base}, nil
}

type TableMap struct {
	Folder  string            `yaml:"folder"`
	Format  string            `yaml:"format"`  // Parquet, CSVWithNames or JSONEachRow
	Columns map[string]string `yaml:"columns"` // our name: their name
	Time    string            `yaml:"time"`    // datetime, s, ms, us or ns
	Angle   string            `yaml:"angle"`   // deg or rad
	Length  string            `yaml:"length"`  // m or km
	Frame   string            `yaml:"frame"`   // axes of covariances: ecef or enu

	listed bool     // mapping.yaml lists the columns
	needs  []string // the columns there is no doing without
}

func defaultMapping() Mapping {
	same := func(names ...string) map[string]string {
		m := map[string]string{}
		for _, n := range names {
			m[n] = n
		}
		return m
	}
	t := TableMap{Format: "Parquet", Time: "datetime", Angle: "deg", Length: "m", Frame: "ecef"}
	meas, tracks, truth := t, t, t
	meas.Folder, meas.Columns = "measurements", same("t", "lon", "lat", "alt", "cov_xx", "cov_xy", "cov_xz", "cov_yy", "cov_yz", "cov_zz", "type", "value", "sensor", "track")
	tracks.Folder, tracks.Columns = "tracks", same("track", "t", "issued", "type", "lon", "lat", "alt", "vel", "cov", "proj_t", "proj_lon", "proj_lat", "proj_alt", "proj_cov")
	truth.Folder, truth.Columns = "truth", same("object", "type", "t", "lon", "lat", "alt", "ve", "vn", "vu")
	meas.needs, tracks.needs, truth.needs = []string{"t", "lon", "lat"}, []string{"track", "t", "lon", "lat"}, []string{"object", "t", "lon", "lat"}
	return Mapping{Measurements: meas, Tracks: tracks, Truth: truth, Orbits: "orbits", Sensors: "sensors", Tasks: "tasks", HalfFOVDeg: 60}
}

func (m *Mapping) check() error {
	for name, t := range map[string]*TableMap{"measurements": &m.Measurements, "tracks": &m.Tracks, "truth": &m.Truth} {
		one := func(what, v string, allowed ...string) error {
			for _, a := range allowed {
				if v == a {
					return nil
				}
			}
			return fmt.Errorf("mapping: %s.%s is %q; it must be one of %s", name, what, v, strings.Join(allowed, ", "))
		}
		if err := errors.Join(one("format", t.Format, "Parquet", "CSVWithNames", "JSONEachRow"), one("time", t.Time, "datetime", "s", "ms", "us", "ns"),
			one("angle", t.Angle, "deg", "rad"), one("length", t.Length, "m", "km"), one("frame", t.Frame, "ecef", "enu")); err != nil {
			return err
		}
	}
	if m.Tracks.Frame != "ecef" {
		return errors.New("mapping: tracks.frame must be ecef")
	}
	return nil
}

// valid is a condition for rows that have a time and a place that can be right.
func (t TableMap) valid() string {
	return fmt.Sprintf("WHERE %s BETWEEN -90 AND 90 AND %s BETWEEN -360 AND 360 AND toYear(%s) BETWEEN 1980 AND 2100",
		t.angle(t.col("lat", "0")), t.angle(t.col("lon", "0")), t.timeSQL(t.col("t", "''")))
}

// fit leaves out the columns that a file does not have, if we can do without.
func (t TableMap) fit(has []string) (TableMap, error) {
	cols := map[string]string{}
	for ours, theirs := range t.Columns {
		if slices.Contains(has, theirs) || t.listed {
			cols[ours] = theirs
		} else if slices.Contains(t.needs, ours) {
			return t, fmt.Errorf("it has no column called %q; mapping.yaml can say which of its columns that is: %s", theirs, strings.Join(has, ", "))
		}
	}
	t.Columns = cols
	return t, nil
}

// col is SQL for one of their columns, or a constant if it is not mapped.
func (t TableMap) col(name, missing string) string {
	if c := t.Columns[name]; c != "" {
		return ident(c)
	}
	return missing
}

func (t TableMap) timeSQL(e string) string {
	switch t.Time {
	case "s":
		return "fromUnixTimestamp64Milli(toInt64(round(" + e + " * 1000)), 'UTC')"
	case "ms":
		return "fromUnixTimestamp64Milli(toInt64(" + e + "), 'UTC')"
	case "us":
		return "fromUnixTimestamp64Milli(intDiv(toInt64(" + e + "), 1000), 'UTC')"
	case "ns":
		return "fromUnixTimestamp64Milli(intDiv(toInt64(" + e + "), 1000000), 'UTC')"
	}
	if t.Format == "Parquet" {
		return "toDateTime64(" + e + ", 3, 'UTC')"
	}
	return "parseDateTime64BestEffortOrNull(toString(" + e + "), 3, 'UTC')"
}

func (t TableMap) angle(e string) string {
	if t.Angle == "rad" {
		return "degrees(" + e + ")"
	}
	return e
}

func (t TableMap) length(e string, power int) string {
	if t.Length == "km" && e != "0" {
		return e + " * " + [3]string{"1", "1e3", "1e6"}[power]
	}
	return e
}

func (t TableMap) measurementsSQL(dataset, source string) string {
	tm := t.timeSQL(t.col("t", "''"))
	recv := tm
	if t.Columns["received"] != "" {
		recv = t.timeSQL(t.col("received", ""))
	}
	cov := ""
	for _, c := range []string{"xx", "xy", "xz", "yy", "yz", "zz"} {
		cov += t.length(t.col("cov_"+c, "0"), 2) + ", "
	}
	return fmt.Sprintf(`INSERT INTO measurements_in (dataset, t, t_recv, lon, lat, alt, xx, xy, xz, yy, yz, zz, local, kind, value, sensor, track)
		SELECT %s, %s, %s, %s, %s, %s, %s %t, toString(%s), %s, toString(%s), toString(%s) FROM %s %s`,
		quote(dataset), tm, recv, t.angle(t.col("lon", "0")), t.angle(t.col("lat", "0")), t.length(t.col("alt", "0"), 1), cov, t.Frame == "enu",
		t.col("type", "''"), t.col("value", "0"), t.col("sensor", "''"), t.col("track", "''"), source, t.valid())
}

func (t TableMap) tracksSQL(dataset, source string) string {
	arr := func(name string, f func(string) string) string {
		if t.Columns[name] == "" {
			return "[]"
		}
		return "arrayMap(x -> " + f("x") + ", " + t.col(name, "") + ")"
	}
	// Projected times are plain milliseconds inside a list in Parquet.
	pt := t
	if pt.Time == "datetime" && pt.Format == "Parquet" {
		pt.Time = "ms"
	}
	issued := "issued"
	if t.Columns["issued"] == "" {
		issued = "t"
	}
	return fmt.Sprintf(`INSERT INTO tracks_in (dataset, track, t, issued, kind, lon, lat, alt, vel, cov, proj_t, proj_lon, proj_lat, proj_alt, proj_cov)
		SELECT %s, toString(%s), %s, %s, toString(%s), %s, %s, %s, %s, %s, %s, %s, %s, %s, %s FROM %s %s`,
		quote(dataset), t.col("track", "''"), t.timeSQL(t.col("t", "''")), t.timeSQL(t.col(issued, "''")), t.col("type", "''"),
		t.angle(t.col("lon", "0")), t.angle(t.col("lat", "0")), t.length(t.col("alt", "0"), 1),
		arr("vel", func(x string) string { return t.length(x, 1) }), arr("cov", func(x string) string { return t.length(x, 2) }),
		arr("proj_t", pt.timeSQL), arr("proj_lon", t.angle), arr("proj_lat", t.angle),
		arr("proj_alt", func(x string) string { return t.length(x, 1) }), arr("proj_cov", func(x string) string { return t.length(x, 2) }), source, t.valid())
}

func (t TableMap) truthSQL(dataset, source string) string {
	return fmt.Sprintf(`INSERT INTO truth (dataset, object, kind, t, lon, lat, alt, ve, vn, vu)
		SELECT %s, toString(%s), %s, %s, %s, %s, %s, %s, %s, %s FROM %s %s`,
		quote(dataset), t.col("object", "''"), kindSQL("toString("+t.col("type", "''")+")"), t.timeSQL(t.col("t", "''")),
		t.angle(t.col("lon", "0")), t.angle(t.col("lat", "0")), t.length(t.col("alt", "0"), 1),
		t.length(t.col("ve", "0"), 1), t.length(t.col("vn", "0"), 1), t.length(t.col("vu", "0"), 1), source, t.valid())
}

func readMapping(ctx context.Context, os *objstore.Store, prefix string) (Mapping, error) {
	m := defaultMapping()
	b, err := os.Get(ctx, prefix+"/mapping.yaml")
	if objstore.IsMissing(err) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	return parseMapping(b)
}

func parseMapping(b []byte) (Mapping, error) {
	m, d := defaultMapping(), defaultMapping()
	// A list of columns replaces the default list. Merging the two would ask
	// for default columns that the files do not have.
	m.Measurements.Columns, m.Tracks.Columns, m.Truth.Columns = nil, nil, nil
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("mapping.yaml: %w", err)
	}
	for _, t := range [][2]*TableMap{{&m.Measurements, &d.Measurements}, {&m.Tracks, &d.Tracks}, {&m.Truth, &d.Truth}} {
		if t[0].listed = t[0].Columns != nil; !t[0].listed {
			t[0].Columns = t[1].Columns
		}
		for c := range t[0].Columns {
			if _, ok := t[1].Columns[c]; !ok && c != "received" {
				return m, fmt.Errorf("mapping.yaml: %s has no column called %q", t[1].Folder, c)
			}
		}
	}
	return m, m.check()
}

// stale reports whether files that were loaded have been written again since, as
// by another run of a tracker, or now come from this recording and not its base.
// Files that are gone from S3 do not count: they may have been tidied away.
func stale(parts []part, loaded map[string]string) bool {
	now := map[string]string{}
	for _, p := range parts {
		for _, fs := range p.files {
			for _, f := range fs {
				now[f.Key] = f.ETag
			}
		}
	}
	based := func(key string) bool {
		return slices.ContainsFunc(parts, func(p part) bool {
			base := strings.Trim(p.Base, "/")
			return base != "" && strings.HasPrefix(key, base+"/")
		})
	}
	for key, etag := range loaded {
		if is, ok := now[key]; ok && is != etag || !ok && based(key) {
			return true
		}
	}
	return false
}

// ErrLoading means that this dataset is being loaded already, here or by another
// copy of the service.
var ErrLoading = errors.New("this dataset is loading already")

// held is true for a claim whose owner is still at work. An owner that dies
// stops renewing its claim, and the next one can take over.
const held = "NOT done AND beat > now64(3) - INTERVAL 30 SECOND"

// claim makes sure that only one program loads a dataset at a time. The oldest
// claim wins. The caller holds it until release.
func (s *Store) claim(ctx context.Context, name string) (release func(), err error) {
	owner := rand.Text()
	var since time.Time
	if err := s.Conn.QueryRow(ctx, "SELECT now64(3)").Scan(&since); err != nil {
		return nil, err
	}
	renew := func(done bool) error {
		return s.Conn.Exec(context.WithoutCancel(ctx), "INSERT INTO loads (dataset, owner, since, done) VALUES (?, ?, ?, ?)", name, owner, since, done)
	}
	if err := renew(false); err != nil {
		return nil, err
	}
	// Let a claim made at the same moment arrive before looking who was first.
	time.Sleep(300 * time.Millisecond)
	var first string
	if err := s.Conn.QueryRow(ctx, "SELECT argMin(owner, (since, owner)) FROM loads FINAL WHERE dataset = ? AND "+held, name).Scan(&first); err != nil || first != owner {
		renew(true)
		if err == nil {
			err = ErrLoading
		}
		return nil, err
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Second):
				if err := renew(false); err != nil {
					slog.Warn("could not renew the claim on a dataset", "dataset", name, "err", err)
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-stopped
		if err := renew(true); err != nil {
			slog.Warn("could not end the claim on a dataset", "dataset", name, "err", err)
		}
	}, nil
}

// Load brings a recording into the database as a named dataset. Files already
// loaded are skipped, so loading again picks up only what is new; fresh starts
// from nothing instead. It calls began, if there is one, once the list of
// datasets shows that the load is under way.
func (s *Store) Load(ctx context.Context, os *objstore.Store, name, prefix string, fresh bool, began func()) (err error) {
	if !ValidName(name) || name == Live {
		return fmt.Errorf("%q cannot be used as a dataset name", name)
	}
	release, err := s.claim(ctx, name)
	if err != nil {
		return err
	}
	defer release()
	prefix = strings.Trim(prefix, "/")
	d := Dataset{Name: name, Prefix: prefix, Status: "loading", Created: time.Now().UTC(), From: time.Unix(0, 0), To: time.Unix(0, 0)}
	existing, err := s.Datasets(ctx)
	if err != nil {
		return err
	}
	for _, e := range existing {
		if e.Name == name && e.Run {
			// Saved under it, the two would take turns in one dataset.
			return fmt.Errorf("%q is a run of the simulator: give the recording another name", name)
		}
		if e.Name == name {
			d.Created, d.From, d.To = e.Created, e.From, e.To
			d.Measurements, d.Tracks, d.Truth = e.Measurements, e.Tracks, e.Truth
			if e.Prefix != prefix {
				fresh = true
			}
		}
	}
	save := func() { // must record a failure even if ctx was cancelled
		if e := s.SaveDataset(context.WithoutCancel(ctx), d); e != nil {
			slog.Error("saving dataset", "err", e)
		}
	}
	defer func() {
		if err != nil {
			text := err.Error()
			if key := os.Config.SecretKey; key != "" && strings.Contains(text, key) {
				// The database may repeat a query in its answer, and everyone sees this.
				text = strings.ReplaceAll(text, key, "[hidden]")
				err = errors.New(text)
			}
			d.Status, d.Message = "failed", text
			save()
		}
	}()
	d.Message = "Reading the file list"
	save()
	if began != nil {
		began()
	}
	if !fresh {
		// A load that stopped in the middle of a file left part of it behind,
		// and reading that file again would count those rows twice.
		var broken uint64
		if err = s.Conn.QueryRow(ctx, "SELECT count() FROM loaded_files FINAL WHERE dataset = ? AND NOT done", name).Scan(&broken); err != nil {
			return err
		}
		fresh = broken > 0
	}
	if fresh {
		if err = s.Clear(ctx, name); err != nil {
			return err
		}
	}
	parts, err := readParts(ctx, os, prefix)
	if err != nil {
		return err
	}
	loaded := map[string]string{} // key to ETag
	rows, err := s.Conn.Query(ctx, "SELECT key, etag FROM loaded_files FINAL WHERE dataset = ?", name)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k, etag string
		if err = rows.Scan(&k, &etag); err != nil {
			return err
		}
		loaded[k] = etag
	}
	rows.Close()
	if !fresh && stale(parts, loaded) {
		if err = s.Clear(ctx, name); err != nil {
			return err
		}
		fresh = true
		clear(loaded)
	}

	var rowsFound atomic.Uint64
	rowsOf := func(t TableMap, sql func(t TableMap, dataset, source string) string, files []objstore.Object) func(context.Context) error {
		return func(ctx context.Context) error {
			alike, err := s.alike(ctx, os.Config, t, files)
			if err != nil {
				return err
			}
			for _, a := range alike {
				from := s3Source(os.Config, t.Format, a.keys...)
				var n uint64
				if err := s.Conn.QueryRow(ctx, "SELECT count() FROM "+from).Scan(&n); err != nil {
					return culprit(err, a.keys)
				}
				rowsFound.Add(n)
				if err := s.Conn.Exec(ctx, sql(a.table, name, from)); err != nil {
					return culprit(err, a.keys)
				}
			}
			return nil
		}
	}
	type job struct {
		files []objstore.Object
		size  int64
		run   func(context.Context) error
	}
	var jobs []job
	var total int64
	count := 0
	for _, p := range parts {
		for kind, files := range p.files {
			files = slices.DeleteFunc(slices.Clone(files), func(f objstore.Object) bool { _, ok := loaded[f.Key]; return ok })
			slices.SortFunc(files, func(a, b objstore.Object) int { return strings.Compare(a.Key, b.Key) })
			one := func(f func(ctx context.Context, key string) error) func([]objstore.Object) func(context.Context) error {
				return func(files []objstore.Object) func(context.Context) error {
					return func(ctx context.Context) error {
						for _, o := range files {
							if err := f(ctx, o.Key); err != nil {
								return fmt.Errorf("%s: %w", path.Base(o.Key), err)
							}
						}
						return nil
					}
				}
			}
			var run func([]objstore.Object) func(context.Context) error
			switch kind {
			case "orbits":
				run = one(func(ctx context.Context, key string) error { return s.loadOrbits(ctx, os, name, key, p.HalfFOVDeg) })
			case "sensors":
				run = one(func(ctx context.Context, key string) error { return s.loadSensors(ctx, os, name, key) })
			case "tasks":
				run = one(func(ctx context.Context, key string) error { return s.loadTasks(ctx, os, name, key) })
			case "measurements":
				run = func(fs []objstore.Object) func(context.Context) error {
					return rowsOf(p.Measurements, TableMap.measurementsSQL, fs)
				}
			case "tracks":
				run = func(fs []objstore.Object) func(context.Context) error {
					return rowsOf(p.Tracks, TableMap.tracksSQL, fs)
				}
			case "truth":
				run = func(fs []objstore.Object) func(context.Context) error { return rowsOf(p.Truth, TableMap.truthSQL, fs) }
			}
			for _, fs := range bundles(files) {
				j := job{files: fs, run: run(fs)}
				for _, f := range fs {
					j.size += f.Size
				}
				jobs = append(jobs, j)
				total += j.size
				count += len(fs)
			}
		}
	}
	// The same order each time, oldest first where names hold the time.
	slices.SortFunc(jobs, func(a, b job) int { return strings.Compare(a.files[0].Key, b.files[0].Key) })

	begun := time.Now()
	before := d.Measurements + d.Tracks + d.Truth
	if fresh {
		before = 0
	}
	var done atomic.Int64
	if err = s.room(ctx); err != nil {
		return err
	}
	loading, halt := context.WithCancelCause(ctx)
	defer halt(nil)
	g, gctx := errgroup.WithContext(loading)
	g.SetLimit(3)
	stop := make(chan struct{})
	ticked := make(chan struct{})
	go func() { // show progress, and let the data so far be viewed
		defer close(ticked)
		for {
			select {
			case <-stop:
				return
			case <-time.After(3 * time.Second):
			}
			if err := s.room(ctx); errors.Is(err, errFull) {
				halt(err)
				return
			}
			d.Message = fmt.Sprintf("Loaded %d%% of %s", 100*done.Load()/max(total, 1), size(total))
			if s.Extent(ctx, &d) == nil {
				save()
			}
		}
	}()
	for _, j := range jobs {
		g.Go(func() error {
			mark := func(done bool) error {
				b, err := s.Conn.PrepareBatch(gctx, "INSERT INTO loaded_files (dataset, key, size, done, etag)")
				if err != nil {
					return err
				}
				for _, f := range j.files {
					if err := b.Append(name, f.Key, uint64(f.Size), done, f.ETag); err != nil {
						return err
					}
				}
				return b.Send()
			}
			if err := mark(false); err != nil {
				return err
			}
			if err := j.run(gctx); err != nil {
				return err
			}
			done.Add(j.size)
			return mark(true)
		})
	}
	err = g.Wait()
	close(stop)
	<-ticked
	if cause := context.Cause(loading); errors.Is(cause, errFull) {
		err = cause
	}
	if errors.Is(err, errFull) {
		// Live data needs the room more than half a recording does.
		if e := s.Clear(context.WithoutCancel(ctx), name); e != nil {
			slog.Error("clearing a dataset", "dataset", name, "err", e)
		}
		d.Measurements, d.Tracks, d.Truth = 0, 0, 0
	}
	if err != nil {
		return err
	}
	if err = s.Extent(ctx, &d); err != nil {
		return err
	}
	d.Status, d.Message = "ready", ""
	if found, kept := rowsFound.Load(), d.Measurements+d.Tracks+d.Truth-before; found > 0 && kept == 0 {
		return fmt.Errorf("none of its %d rows has a valid time and place; check time and angle in mapping.yaml", found)
	} else if found > kept {
		d.Message = fmt.Sprintf("Left out %d of %d rows, which have no valid time or place.", found-kept, found)
	}
	save()
	slog.Info("dataset loaded", "name", name, "files", count, "measurements", d.Measurements, "took", time.Since(begun).Round(100*time.Millisecond))
	return nil
}

// spare is how much disk loading a recording leaves for live data.
const spare = 3 << 30

var errFull = errors.New("the database has too little disk space left for this recording; remove others, or give it more disk")

// room returns errFull if the database is about to run out of disk.
func (s *Store) room(ctx context.Context) error {
	var free uint64
	if err := s.Conn.QueryRow(ctx, "SELECT min(unreserved_space) FROM system.disks").Scan(&free); err != nil {
		return err
	}
	if free < spare {
		return errFull
	}
	return nil
}

// bundles splits files into groups to load at once. Small files take the
// database about as long as large ones, so many of those go together.
func bundles(files []objstore.Object) [][]objstore.Object {
	const most, enough = 100, 16 << 20 // files, bytes
	var out [][]objstore.Object
	var size int64
	alone := false
	for _, f := range files {
		// A list of names cannot hold one with a comma or such.
		was := alone
		alone = escape(f.Key) != f.Key
		if n := len(out); n > 0 && !alone && !was && len(out[n-1]) < most && size+f.Size <= enough {
			out[n-1] = append(out[n-1], f)
			size += f.Size
		} else {
			out = append(out, []objstore.Object{f})
			size = f.Size
		}
	}
	return out
}

// set is files that hold the same columns, and how to read those.
type set struct {
	table TableMap
	keys  []string
}

// alike sorts files by the columns they have. Read together, a column that some
// of them lack would be zero in those without a word.
func (s *Store) alike(ctx context.Context, c objstore.Config, t TableMap, files []objstore.Object) ([]set, error) {
	has, typed := make([][]string, len(files)), make([]string, len(files))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i, f := range files {
		if f.Size == 0 {
			continue
		}
		g.Go(func() (err error) {
			if has[i], typed[i], err = s.columns(gctx, s3Source(c, t.Format, f.Key)); err != nil {
				return culprit(err, []string{f.Key})
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	var out []set
	at := map[string]int{}
	for i, f := range files {
		if has[i] == nil {
			continue
		}
		k, ok := at[typed[i]]
		if !ok {
			fit, err := t.fit(has[i])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path.Base(f.Key), err)
			}
			k, at[typed[i]] = len(out), len(out)
			out = append(out, set{table: fit})
		}
		out[k].keys = append(out[k].keys, f.Key)
	}
	return out, nil
}

// culprit says which of some files made a query fail, as far as is known.
func culprit(err error, keys []string) error {
	name := path.Base(keys[0])
	if len(keys) > 1 {
		name = fmt.Sprintf("one of the %d files from %s to %s", len(keys), name, path.Base(keys[len(keys)-1]))
		for _, k := range keys {
			if strings.Contains(err.Error(), k) {
				name = path.Base(k)
				break
			}
		}
	}
	return fmt.Errorf("%s: %w", name, plain(err))
}

// s3Source is a ClickHouse table expression for some objects.
func s3Source(c objstore.Config, format string, keys ...string) string {
	auth := ""
	if c.AccessKey != "" {
		auth = quote(c.AccessKey) + ", " + quote(c.SecretKey) + ", "
	}
	// A key may hold characters that s3() would read as a pattern.
	all := make([]string, len(keys))
	for i, k := range keys {
		all[i] = escape(k)
	}
	one := all[0]
	if len(all) > 1 {
		one = "{" + strings.Join(all, ",") + "}"
	}
	return fmt.Sprintf("s3(%s, %s%s)", quote(c.URL(one)), auth, quote(format))
}

// escape writes a key as a URL path in which nothing has a special meaning.
func escape(key string) string {
	var b strings.Builder
	for _, c := range []byte(key) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("/-_.~=", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// columns gives the names of a file's columns, and all of those with their types.
func (s *Store) columns(ctx context.Context, source string) (names []string, typed string, err error) {
	rows, err := s.Conn.Query(ctx, "DESCRIBE TABLE "+source)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	about := make([]string, len(rows.Columns())) // name and type come first
	into := make([]any, len(about))
	for i := range about {
		into[i] = &about[i]
	}
	for rows.Next() {
		if err := rows.Scan(into...); err != nil {
			return nil, "", err
		}
		names = append(names, about[0])
		typed += about[0] + " " + about[1] + "\n"
	}
	return names, typed, rows.Err()
}

// plain puts the errors that a wrong recording causes in words for the person
// who loads it.
func plain(err error) error {
	var e *clickhouse.Exception
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case 243: // NOT_ENOUGH_SPACE
		return errFull
	case 252: // TOO_MANY_PARTS
		return errors.New("its times are spread over more than 100 days; check time in mapping.yaml")
	case 636, 117: // CANNOT_EXTRACT_TABLE_STRUCTURE, INCORRECT_DATA
		return errors.New("it cannot be read; it may be damaged, or format in mapping.yaml may be wrong")
	}
	text, _, _ := strings.Cut(e.Message, ". In scope")
	text, _, _ = strings.Cut(text, "\n")
	return errors.New(text)
}

func size(n int64) string {
	if n < 1e9 {
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

// Orbit is a stored element set.
type Orbit struct {
	Sat, OMM        string
	Epoch, Received time.Time
}

func (s *Store) SaveOrbits(ctx context.Context, dataset string, os []Orbit) error {
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO orbits (dataset, sat, epoch, t_recv, omm)")
	if err != nil {
		return err
	}
	for _, o := range os {
		if err := b.Append(dataset, o.Sat, o.Epoch, o.Received, o.OMM); err != nil {
			return err
		}
	}
	return b.Send()
}

func (s *Store) loadOrbits(ctx context.Context, os *objstore.Store, dataset, key string, halfFOV float64) error {
	data, err := os.Get(ctx, key)
	if err != nil {
		return err
	}
	omms, err := orbit.Parse(data)
	if err != nil {
		return err
	}
	var out []Orbit
	skipped := 0
	for _, o := range omms {
		e, err := orbit.FromOMM(o, time.Time{})
		if err != nil {
			skipped++ // for example a deep-space orbit
			slog.Warn("orbit skipped", "satellite", o.ObjectName, "err", err)
			continue
		}
		out = append(out, Orbit{e.Sat, e.JSON(), e.Epoch, e.Received})
	}
	if len(out) == 0 {
		return nil
	}
	sensors := make([]wire.Sensor, len(out))
	for i := range out {
		sensors[i] = wire.Sensor{Satellite: out[i].Sat, HalfFOVDeg: halfFOV}
	}
	return errors.Join(s.SaveOrbits(ctx, dataset, out), s.SaveSensors(ctx, dataset, sensors, true))
}

// SaveSensors stores fields of view. A fallback never replaces a known value.
func (s *Store) SaveSensors(ctx context.Context, dataset string, in []wire.Sensor, fallback bool) error {
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO sensors (dataset, sat, half_fov, updated)")
	if err != nil {
		return err
	}
	at := time.Now()
	if fallback {
		at = time.Unix(0, 0)
	}
	for _, x := range in {
		if err := b.Append(dataset, x.Satellite, x.HalfFOVDeg, at); err != nil {
			return err
		}
	}
	return b.Send()
}

func (s *Store) loadSensors(ctx context.Context, os *objstore.Store, dataset, key string) error {
	data, err := os.Get(ctx, key)
	if err != nil {
		return err
	}
	var in []wire.Sensor
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	return s.SaveSensors(ctx, dataset, in, false)
}

func (s *Store) loadTasks(ctx context.Context, os *objstore.Store, dataset, key string) error {
	data, err := os.Get(ctx, key)
	if err != nil {
		return err
	}
	var in []wire.Task
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	good := in[:0]
	for _, t := range in {
		if err := t.Check(); err != nil {
			slog.Warn("left out a task", "file", key, "id", t.ID, "why", err)
			continue
		}
		good = append(good, t)
	}
	return s.SaveTasks(ctx, dataset, good)
}

// SaveTasks stores task versions; every version is kept.
func (s *Store) SaveTasks(ctx context.Context, dataset string, in []wire.Task) error {
	if len(in) == 0 {
		return nil
	}
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO tasks (dataset, id, version, t_recv, name, t_start, t_end, status, priority, sat, polygon)")
	if err != nil {
		return err
	}
	for _, t := range in {
		poly := make([][]any, len(t.Polygon))
		for i, p := range t.Polygon {
			poly[i] = []any{p[0], p[1]}
		}
		if err := b.Append(dataset, t.ID, uint32(t.Version), t.Updated, t.Name, t.Start, t.End, t.Status, uint8(t.Priority), t.Satellite, poly); err != nil {
			return err
		}
	}
	return b.Send()
}
