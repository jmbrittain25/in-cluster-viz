package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
)

// The kinds of run_docs that hold what is known about data quality. Findings
// have a table of their own.
const (
	DocTrust   = "trust"   // the newest trust.json, under the ID "latest"
	DocTrustAt = "trustat" // what it said of sources and offsets in each hour of the run
	DocLies    = "lies"    // truth/lies.json, under the ID "all"
	DocOffsets = "offsets" // truth/offsets.json, under the ID "all"
)

// TrustID is the layout of the ID of a DocTrustAt: the start of its step of
// simulated time.
const TrustID = "2006-01-02T15:04"

// TrustBefore returns the last two steps of trust that begin by a moment, newest
// first.
func (s *Store) TrustBefore(ctx context.Context, dataset string, at time.Time) ([]Doc, error) {
	rows, err := s.Conn.Query(ctx, "SELECT id, body FROM run_docs FINAL WHERE dataset = ? AND kind = ? AND id <= ? ORDER BY id DESC LIMIT 2",
		dataset, DocTrustAt, at.UTC().Format(TrustID))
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

// SaveFindings stores findings, each version once.
func (s *Store) SaveFindings(ctx context.Context, dataset string, fs []feed.Finding) error {
	if len(fs) == 0 {
		return nil
	}
	b, err := s.Conn.PrepareBatch(ctx, "INSERT INTO findings (dataset, id, version, issued, kind, feed, source, other, entity, prob, withdrawn, detail, files, lon, lat)")
	if err != nil {
		return err
	}
	for _, f := range fs {
		if err := b.Append(dataset, f.ID, uint32(max(0, f.Version)), f.Issued, f.Kind, f.Feed, f.Source, f.Other, f.Entity, float32(f.Prob), f.Withdrawn, f.Detail, f.Files, f.Lon, f.Lat); err != nil {
			return err
		}
	}
	return b.Send()
}

// Findings returns every version of every finding, those of one finding
// together and the newest of each last.
func (s *Store) Findings(ctx context.Context, dataset string) ([]feed.Finding, error) {
	rows, err := s.Conn.Query(ctx, `SELECT id, version, issued, toString(kind), toString(feed), source, other, entity, prob, withdrawn, detail, files, lon, lat
		FROM findings FINAL WHERE dataset = `+quote(dataset)+` ORDER BY id, version, issued`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []feed.Finding
	for rows.Next() {
		var f feed.Finding
		var version uint32
		var prob float32
		if err := rows.Scan(&f.ID, &version, &f.Issued, &f.Kind, &f.Feed, &f.Source, &f.Other, &f.Entity, &prob, &f.Withdrawn, &f.Detail, &f.Files, &f.Lon, &f.Lat); err != nil {
			return nil, err
		}
		f.Version, f.Prob, f.Issued = int(version), float64(prob), f.Issued.UTC()
		out = append(out, f)
	}
	return out, rows.Err()
}

// ClearQuality removes the findings of a run and the record of what was
// falsified in it, to read them again.
func (s *Store) ClearQuality(ctx context.Context, dataset string) error {
	if err := s.Conn.Exec(ctx, "DELETE FROM findings WHERE dataset = "+quote(dataset)); err != nil {
		return err
	}
	return s.clearDocs(ctx, dataset, DocLies, DocOffsets)
}

// ClearTrust removes what the checks of a run said about trust, now and before.
func (s *Store) ClearTrust(ctx context.Context, dataset string) error {
	return s.clearDocs(ctx, dataset, DocTrust, DocTrustAt)
}

func (s *Store) clearDocs(ctx context.Context, dataset string, kinds ...string) error {
	return s.Conn.Exec(ctx, "DELETE FROM run_docs WHERE dataset = "+quote(dataset)+" AND kind IN ("+list1(kinds)+")")
}

// Sender is the newest self report that gives an address as its own.
type Sender struct {
	Address, Item, Name string
	Lon, Lat            float64
	T                   time.Time
}

// Senders finds, for each of some addresses, the newest self report measured by
// a moment that had arrived by then.
func (s *Store) Senders(ctx context.Context, dataset string, addresses []string, by time.Time) (map[string]Sender, error) {
	out := map[string]Sender{}
	if len(addresses) == 0 {
		return out, nil
	}
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT address, argMax(id, t), argMax(name, t), argMax(lon, t), argMax(lat, t), max(t) FROM items
		WHERE dataset = %s AND feed = 'self_reports' AND address IN (%s) AND t <= %s AND avail <= %[3]s GROUP BY address`, quote(dataset), list1(addresses), ts(by)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Sender
		if err := rows.Scan(&x.Address, &x.Item, &x.Name, &x.Lon, &x.Lat, &x.T); err != nil {
			return nil, err
		}
		out[x.Address] = x
	}
	return out, rows.Err()
}

// FindSenders lists the newest self report of each address whose address or name
// holds some text, the latest first.
func (s *Store) FindSenders(ctx context.Context, dataset, text string, by time.Time, limit int) ([]Sender, error) {
	rows, err := s.Conn.Query(ctx, fmt.Sprintf(`SELECT address, argMax(id, t), argMax(name, t), argMax(lon, t), argMax(lat, t), max(t) AS newest FROM items
		WHERE dataset = %s AND feed = 'self_reports' AND (positionCaseInsensitiveUTF8(address, %s) > 0 OR positionCaseInsensitiveUTF8(name, %[2]s) > 0) AND t <= %[3]s AND avail <= %[3]s
		GROUP BY address ORDER BY newest DESC, address LIMIT %d`, quote(dataset), quote(text), ts(by), limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sender
	for rows.Next() {
		var x Sender
		if err := rows.Scan(&x.Address, &x.Item, &x.Name, &x.Lon, &x.Lat, &x.T); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
