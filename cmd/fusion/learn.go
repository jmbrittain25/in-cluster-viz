package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion/lab"
)

// learn fits the learned numbers on recordings, given as arguments.
func learn(fs *flag.FlagSet, args []string) error {
	out := fs.String("o", "internal/fusion/learned.json", "file to write")
	hours := fs.Float64("hours", 0, "use only the first hours")
	fs.Parse(args)
	var runs [][]fusion.Labelled
	var ends []float64
	for _, path := range fs.Args() {
		r, err := lab.Load(path)
		if err != nil {
			return err
		}
		if *hours > 0 {
			r.Cut(time.Duration(*hours * float64(time.Hour)))
		}
		cfg := fusion.DefaultConfig()
		cfg.Uses = fusion.Uses{}
		cfg.Draws = 0
		cfg.OnlyPieces = true
		e := fusion.NewEngine(cfg, fusion.Untrained(), fusion.Physics())
		r.Fuse(e, r.Kinematic(nil), nil)
		runs = append(runs, r.Label(e))
		ends = append(ends, float64(r.End.Unix()))
	}
	l := fusion.Learn(fusion.Untrained(), runs, ends, func(f string, a ...any) { fmt.Printf(f+"\n", a...) })
	b, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(*out, append(b, '\n'), 0o644)
}
