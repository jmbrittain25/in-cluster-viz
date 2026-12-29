// Command fusion runs the feature-aided fusion layer and its laboratory.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/pprof"
	"syscall"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion/lab"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if path := os.Getenv("FUSION_PROFILE"); path != "" { // for go tool pprof
		if f, err := os.Create(path); err == nil && pprof.StartCPUProfile(f) == nil {
			fmt.Fprintln(os.Stderr, "profiling into", path)
		}
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	var err error
	switch os.Args[1] {
	case "record":
		config := fs.String("config", "", "settings of the simulator")
		duration := fs.Duration("duration", 6*time.Hour, "simulated time")
		seed := fs.Uint64("seed", 1, "another seed is another world")
		out := fs.String("o", "recording.gob.zst", "file to write")
		fs.Parse(os.Args[2:])
		var cfg run.Config
		if cfg, err = run.Load(*config); err == nil {
			cfg.Duration, cfg.Seed = *duration, *seed
			var rec *lab.Recording
			began := time.Now()
			rec, err = lab.Record(ctx, cfg, func(now time.Time, n int) {
				fmt.Fprintf(os.Stderr, "%s  %d files  %.0f s\n", now.Format("15:04"), n, time.Since(began).Seconds())
			})
			if err == nil {
				err = rec.Save(*out)
			}
		}
	case "library":
		looks := fs.Int("looks", 48, "looks behind each page")
		out := fs.String("o", "internal/fusion/physics.gob.zst", "file to write")
		wrong := fs.Float64("wrong", 0, "spoil the library that comes with the program by so many decibels instead, to test with")
		fs.Parse(os.Args[2:])
		var b []byte
		var l fusion.Libraries
		if *wrong > 0 {
			l = fusion.Physics().Wrong(*wrong, 1)
		} else {
			l = fusion.PhysicsLibraries(*looks, 7)
		}
		if b, err = l.Encode(); err == nil {
			err = os.WriteFile(*out, b, 0o644)
		}
	case "run":
		err = liveRun(ctx, fs, os.Args[2:])
	case "learn":
		err = learn(ctx, fs, os.Args[2:])
	case "gate":
		err = gate(fs, os.Args[2:])
	case "eval":
		err = eval(ctx, fs, os.Args[2:])
	default:
		usage()
	}
	pprof.StopCPUProfile()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fusion:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: fusion run|record|library|learn|eval|gate [flags]")
	os.Exit(2)
}
