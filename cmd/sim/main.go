// Command sim stands in for every system around the viz tool.
//
//	sim scenario   simulate offline and write the recording to S3
//	sim world      simulate live: truth, satellites and measurements to Kafka
//	sim tasker     serve the tasking API
//	sim tracker    read measurements from Kafka, write tracks back
//	sim hifi       the high-fidelity simulation: one file per measurement to S3
//	sim feed-tracker  a basic tracker for those files, one file per track point
//	sim load       send plain measurements at a fixed rate, to test limits
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/run"
	"github.com/jmbrittain25/in-cluster-viz/internal/memory"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/sim"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sim scenario|world|tasker|tracker|hifi|feed-tracker|load [flags]")
		os.Exit(2)
	}
	memory.Respect()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	config := fs.String("config", os.Getenv("SIM_CONFIG"), "YAML settings; anything missing keeps its default")
	brokers := fs.String("brokers", env("KAFKA_BROKERS", "localhost:19092"), "Kafka brokers, comma separated")
	tasking := fs.String("tasking", env("TASKING_URL", "http://localhost:8090"), "tasking API")
	var err error
	switch cmd {
	case "scenario":
		prefix := fs.String("prefix", "scenarios/demo", "where in the bucket to write")
		duration := fs.Duration("duration", 0, "length of the scenario (default from the settings, 6h)")
		start := fs.String("start", "", "start time, RFC 3339 (default: so that it ends now)")
		fs.Parse(os.Args[2:])
		cfg := load(*config)
		if *duration > 0 {
			cfg.Duration = *duration
		}
		if *start != "" {
			if cfg.Start, err = time.Parse(time.RFC3339, *start); err != nil {
				fail(err)
			}
		}
		var store *objstore.Store
		if store, err = openStore(ctx); err == nil {
			err = sim.Offline(ctx, cfg, store, strings.Trim(*prefix, "/"))
		}
	case "world":
		truth := fs.String("truth-prefix", "", "also record the truth under this S3 prefix")
		fs.Parse(os.Args[2:])
		var store *objstore.Store
		if *truth != "" {
			if store, err = openStore(ctx); err != nil {
				fail(err)
			}
		}
		err = sim.LiveWorld(ctx, load(*config), split(*brokers), *tasking, store, strings.Trim(*truth, "/"))
	case "tasker":
		addr := fs.String("addr", ":8090", "listen address")
		fs.Parse(os.Args[2:])
		err = sim.ServeTasker(ctx, load(*config), *addr)
	case "tracker":
		fs.Parse(os.Args[2:])
		err = sim.LiveTracker(ctx, load(*config), split(*brokers))
	case "hifi":
		name := fs.String("run", env("RUN_PREFIX", "runs/demo"), "where in the bucket to write the run")
		duration := fs.Duration("duration", 0, "length in simulated time (default from the settings, 72h)")
		speed := fs.Float64("speed", -1, "simulated seconds per second; 0 is as fast as possible (default from the settings, 60)")
		seed := fs.Uint64("seed", 0, "number that the scenario follows from (default from the settings, 1)")
		fresh := fs.Bool("fresh", false, "remove what the run holds and start it over")
		fs.Parse(os.Args[2:])
		var cfg run.Config
		if cfg, err = run.Load(*config); err != nil {
			fail(err)
		}
		if *duration > 0 {
			cfg.Duration = *duration
		}
		if *seed > 0 {
			cfg.Seed = *seed
		}
		if *speed >= 0 {
			cfg.Speed = *speed
		}
		var store *objstore.Store
		if store, err = openStore(ctx); err == nil {
			err = run.Run(ctx, cfg, store, strings.Trim(*name, "/"), *fresh)
		}
	case "feed-tracker":
		in := fs.String("in", env("FEED_IN_PREFIX", "runs/demo/in"), "prefix to read measurement files from")
		out := fs.String("out", env("FEED_OUT_PREFIX", "runs/demo/out"), "prefix to write track files to")
		feeds := fs.String("feeds", env("TRACKER_FEEDS", strings.Join(feedtracker.Feeds, ",")), "feeds to use, comma separated; mti alone with -features none gives a purely kinematic tracker")
		features := fs.String("features", env("TRACKER_FEATURES", feedtracker.OwnFeatures), "what to compare besides place and speed: own (size and strength), none, or state (class and size estimated for each track, see docs/fusion)")
		fs.Parse(os.Args[2:])
		var store *objstore.Store
		if store, err = openStore(ctx); err == nil {
			var f feedtracker.Features
			if *features == feedtracker.StateFeatures {
				f = fusion.NewTrackFeatures(fusion.Trained(), fusion.Physics())
			}
			err = feedtracker.Run(ctx, store, strings.Trim(*in, "/"), strings.Trim(*out, "/"), split(*feeds), *features, f)
		}
	case "load":
		rate := fs.Int("rate", 100_000, "measurements a second")
		duration := fs.Duration("duration", time.Minute, "how long to send")
		objects := fs.Int("objects", 100_000, "objects the measurements are spread over")
		fs.Parse(os.Args[2:])
		err = sim.LoadTest(ctx, split(*brokers), *rate, *duration, *objects)
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil && ctx.Err() == nil {
		fail(err)
	}
}

func openStore(ctx context.Context) (*objstore.Store, error) {
	s, err := objstore.Open(objstore.FromEnv())
	if err != nil {
		return nil, err
	}
	return s, s.EnsureBucket(ctx)
}

func load(path string) sim.Config {
	c, err := sim.Load(path)
	if err != nil {
		fail(err)
	}
	return c
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func split(s string) []string { return strings.Split(s, ",") }

func fail(err error) {
	slog.Error("stopped", "err", err)
	os.Exit(1)
}
