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

// uses reads a list such as features,reports,images,signals.
func uses(s string) (u fusion.Uses, err error) {
	for _, k := range strings.Split(s, ",") {
		switch k {
		case "", "kinematics":
		case "features":
			u.Features = true
		case "reports":
			u.Reports = true
		case "images":
			u.Images = true
		case "signals":
			u.Signals = true
		default:
			return u, fmt.Errorf("unknown kind of evidence %q", k)
		}
	}
	return u, nil
}

// eval replays a recording through tracker and fusion and scores it.
func eval(ctx context.Context, fs *flag.FlagSet, args []string) error {
	in := fs.String("i", "recording.gob.zst", "recording to replay")
	hours := fs.Float64("hours", 0, "use only the first hours")
	with := fs.String("uses", "features,reports,images,signals", "kinds of evidence, separated by commas")
	cfg := fusion.DefaultConfig()
	fs.Float64Var(&cfg.Cut.Odd, "odd", cfg.Cut.Odd, "cut tracks where a hit is this far off (squared sigmas)")
	gap := fs.Float64("gap", 1, "factor on the gaps at which tracks are cut")
	name := fs.String("name", "", "label of the result")
	l := fusion.Trained()
	model := fs.String("learned", "", "learned numbers to use, instead of those that come with the program")
	fs.Float64Var(&l.Hint, "hint", l.Hint, "weight of the tracker's own links")
	fs.Float64Var(&l.Feature, "feature", l.Feature, "weight of features")
	fs.Float64Var(&l.Kinematic, "kinematic", l.Kinematic, "weight of kinematics")
	fs.Float64Var(&l.Tune.HRRTrust, "trust", l.Tune.HRRTrust, "power of one profile")
	fs.IntVar(&cfg.Draws, "draws", cfg.Draws, "sweeps of the sampler in a round")
	fs.Parse(args)
	var err error
	if cfg.Uses, err = uses(*with); err != nil {
		return err
	}
	for i := range cfg.Cut.Gap {
		cfg.Cut.Gap[i] *= *gap
	}
	if *model != "" {
		b, err := os.ReadFile(*model)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, l); err != nil {
			return err
		}
		fs.Parse(args) // flags go over the file
	}
	r, err := lab.Load(*in)
	if err != nil {
		return err
	}
	if *hours > 0 {
		r.Cut(time.Duration(*hours * float64(time.Hour)))
	}
	pts := r.Kinematic(nil)
	fmt.Printf("%-24s %v\n", "tracker alone", lab.ScoreIdentity(r.Pairs(sources(pts))))
	began := time.Now()
	e := fusion.NewEngine(cfg, l, fusion.Physics())
	r.Fuse(e, pts, nil)
	fmt.Printf("%-24s %v  (%.0f s)\n", *name, lab.ScoreIdentity(r.Pairs(lab.Entities(e))), time.Since(began).Seconds())
	pieces := map[string]string{}
	for _, n := range e.Graph.Nodes {
		if n.Piece != nil {
			for _, h := range n.Piece.Hits {
				pieces[h.ID] = n.ID
			}
		}
	}
	fmt.Printf("%-24s %v\n", "  pieces", lab.ScoreIdentity(r.Pairs(pieces)))
	return ctx.Err()
}

func sources(p []feedtracker.Point) map[string]string { return lab.Sources(p) }
