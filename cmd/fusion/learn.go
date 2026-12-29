package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion/lab"
)

// learn fits the learned numbers on recordings, given as arguments.
func learn(ctx context.Context, fs *flag.FlagSet, args []string) error {
	out := fs.String("o", "internal/fusion/learned.json", "file to write")
	hours := fs.Float64("hours", 0, "use only the first hours")
	gateOf := fs.String("gate-only", "", "fit only the gate, and keep the rest of this file")
	tracker := fs.String("tracker", feedtracker.NoFeatures, "what the tracker compares besides place and speed: "+strings.Join(feedtracker.Modes, ", "))
	close := fs.Float64("close", 0, "let the tracker say where another choice was this near, and cut there")
	fs.Parse(args)
	var runs [][]fusion.Labelled
	var ends []float64
	var gate *fusion.GateModel
	var emitters map[string][]float64
	for _, path := range fs.Args() {
		r, err := lab.Load(path, time.Duration(*hours*float64(time.Hour)))
		if err != nil {
			return err
		}
		if *gateOf != "" {
			l, err := fusion.ReadLearned(*gateOf)
			if err != nil {
				return err
			}
			l.Gate = r.LearnGate()
			return save(l, *out)
		}
		cfg := fusion.DefaultConfig()
		cfg.Uses = fusion.Uses{}
		cfg.Draws = 0
		cfg.OnlyPieces = true
		cfg.Cut.Close = *close
		e := fusion.NewEngine(cfg, fusion.Untrained(), fusion.Physics())
		pts := r.Track(lab.Tracking{Mode: *tracker, Features: fusion.NewTrackFeatures(fusion.Trained(), fusion.Physics()), Close: *close})
		r.Fuse(ctx, e, pts, nil)
		if ctx.Err() != nil {
			return ctx.Err() // half a run teaches nothing
		}
		if emitters == nil {
			emitters = r.Emitters()
			gate = r.LearnGate()
		}
		runs = append(runs, r.Label(e))
		ends = append(ends, float64(r.End.Unix()))
	}
	l := fusion.Learn(fusion.Untrained(), runs, ends, func(f string, a ...any) { fmt.Printf(f+"\n", a...) })
	l.Emitters, l.Gate = emitters, gate
	return save(l, *out)
}

func save(l *fusion.Learned, path string) error {
	b, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
