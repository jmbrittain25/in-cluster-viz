package runs

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/score"
	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// keepScore compares the tracks with the truth as far as both are there, again
// and again while the run goes on.
func (f *follower) keepScore(ctx context.Context) error {
	var s *score.Scorer
	tracks := "" // the mark that the tracks had at the last look
	var moved, scored time.Time
	for {
		if err := pause(ctx, 10*time.Second); err != nil {
			return err
		}
		f.mu.Lock()
		c, stored, mark := f.run.Clock, f.run.Stored, f.run.OutMark
		f.mu.Unlock()
		if mark < tracks { // they were removed, and with them the scores
			s = nil
		}
		if mark > tracks {
			moved = time.Now()
			if tracks != "" && scored.After(since(mark)) {
				s = nil // a tracker that seemed to be done goes on
			}
		}
		tracks = mark
		until := time.UnixMilli(f.truth.Load())
		if until.Year() < 2000 || mark == "" {
			until, _ = f.st.LastTruth(ctx, f.name)
			f.truth.CompareAndSwap(0, until.UnixMilli())
			if mark == "" {
				continue
			}
		}
		// A tracker may be behind the measurements: leave out what it has yet to do.
		// After the end of the run, it is done once it has written nothing for a while.
		if t := since(mark); t.Before(until) && (c.State != "done" || time.Since(moved) < 90*time.Second) {
			until = t
		}
		if stored.Before(until) {
			until = stored
		}
		if s == nil {
			var err error
			if s, err = f.scorer(ctx, c.Start, c.End); err != nil {
				slog.Warn("scoring a run", "run", f.prefix, "err", err)
				s = nil
				continue
			}
		}
		if n, err := s.Advance(ctx, until); err != nil && ctx.Err() == nil {
			slog.Warn("scoring a run", "run", f.prefix, "err", err)
			s = nil
		} else if n > 0 {
			scored = until
			slog.Info("tracker scored", "run", f.prefix, "moments", n, "until", until.Format(time.RFC3339))
		}
	}
}

func (f *follower) scorer(ctx context.Context, from, to time.Time) (*score.Scorer, error) {
	docs, err := f.st.Docs(ctx, f.name, "entity")
	if err != nil {
		return nil, err
	}
	kinds := map[string]wire.Kind{}
	for _, d := range docs {
		var e run.Entry
		if err := json.Unmarshal(d.Body, &e); err != nil {
			return nil, err
		}
		kinds[e.ID] = wire.ParseKind(e.Kind)
	}
	if err := f.st.ClearScores(ctx, f.name); err != nil {
		return nil, err
	}
	s := score.New(f.st, f.name, f.stale, score.Moments(from, to))
	s.Kinds = kinds
	s.Seen = func(ctx context.Context, at time.Time) (map[string]time.Time, error) {
		return f.st.Seen(ctx, f.name, at, at.Add(-score.Matchable))
	}
	return s, nil
}
