// Command viz is the visualization service.
//
//	viz serve     the web page, map tiles, overlays and lookups
//	viz ingest    live data from Kafka and the tasking service into the store
//	viz watch     runs of the high-fidelity simulator, from S3 as they are written
//	viz archive   the same live data into S3, for replay
//	viz load      load a recording from S3 as a dataset
//	viz score     compare a dataset's tracks with its truth
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/ingest"
	"github.com/jmbrittain25/in-cluster-viz/internal/memory"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
	"github.com/jmbrittain25/in-cluster-viz/internal/runs"
	"github.com/jmbrittain25/in-cluster-viz/internal/score"
	"github.com/jmbrittain25/in-cluster-viz/internal/server"
	"github.com/jmbrittain25/in-cluster-viz/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: viz serve|ingest|watch|receive|archive|load|score [flags]")
		os.Exit(2)
	}
	memory.Respect()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil && ctx.Err() == nil {
		slog.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	if p := os.Getenv("VIZ_PPROF_ADDR"); p != "" {
		go func() { slog.Error("pprof", "err", http.ListenAndServe(p, nil)) }()
	}
	live := ingest.Config{Brokers: strings.Split(env("KAFKA_BROKERS", "localhost:19092"), ","),
		TaskingURL: os.Getenv("TASKING_URL"), HalfFOVDeg: number("VIZ_HALF_FOV_DEG", 60)}
	switch cmd {
	case "serve":
		addr := fs.String("addr", env("VIZ_ADDR", ":8080"), "listen address")
		watch := fs.Bool("watch", os.Getenv("VIZ_WATCH") == "1", "also do the work of viz watch")
		fs.Parse(args)
		st, obj, err := open(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		if err := obj.EnsureBucket(ctx); err != nil {
			slog.Warn("the S3 bucket cannot be reached; live data still works", "err", err)
		}
		watched := make(chan struct{})
		if *watch {
			go func() {
				defer close(watched)
				if err := runs.Watch(ctx, st, obj, runsRoot(), env("VIZ_TRACKS", feed.Out), runStale()); err != nil && ctx.Err() == nil {
					slog.Error("no longer watching for runs", "err", err)
				}
			}()
		} else {
			close(watched)
		}
		s := server.New(ctx, st, obj, stale())
		s.RunStale = runStale()
		s.After = func(ctx context.Context, name string) error { return scoreSet(ctx, st, name) }
		srv := &http.Server{Addr: *addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			<-ctx.Done()
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			srv.Shutdown(c)
		}()
		slog.Info("serving", "addr", *addr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		<-watched // it leaves its work to the next copy when it ends
		return nil
	case "ingest":
		fs.Parse(args)
		st, err := store.Open(ctx, store.FromEnv())
		if err != nil {
			return err
		}
		defer st.Close()
		return ingest.Run(ctx, live, st)
	case "watch":
		root := fs.String("root", runsRoot(), "prefix in the bucket that holds the runs")
		tracks := fs.String("tracks", env("VIZ_TRACKS", feed.Out), "folder of a run whose tracks to show; changing it reads the runs again")
		fs.Parse(args)
		st, obj, err := open(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		if err := obj.EnsureBucket(ctx); err != nil {
			slog.Warn("the S3 bucket cannot be reached yet", "err", err)
		}
		return runs.Watch(ctx, st, obj, *root, *tracks, runStale())
	case "receive":
		addr := fs.String("addr", env("VIZ_RECEIVE_ADDR", ":8070"), "listen address")
		fs.Parse(args)
		return ingest.Receive(ctx, live.Brokers, *addr)
	case "archive":
		prefix := fs.String("prefix", "archive/live", "where in the bucket to write")
		every := fs.Duration("every", 5*time.Minute, "how often to finish files")
		fs.Parse(args)
		obj, err := objstore.Open(objstore.FromEnv())
		if err != nil {
			return err
		}
		if err := obj.EnsureBucket(ctx); err != nil {
			return err
		}
		return ingest.Archive(ctx, live, obj, strings.Trim(*prefix, "/"), *every)
	case "load":
		name := fs.String("name", "", "dataset name (default: from the prefix)")
		scored := fs.Bool("score", true, "score the tracker if the recording holds truth")
		fresh := fs.Bool("fresh", false, "drop what was loaded before instead of adding new files")
		fs.Parse(args)
		if fs.NArg() != 1 {
			return errors.New("usage: viz load [-name NAME] [-fresh] PREFIX")
		}
		prefix := strings.Trim(fs.Arg(0), "/")
		if *name == "" {
			*name = store.NameFor(prefix)
		}
		st, obj, err := open(ctx)
		if err != nil {
			return err
		}
		defer st.Close()
		if err := st.Load(ctx, obj, *name, prefix, *fresh, nil); err != nil || !*scored {
			return err
		}
		return scoreSet(ctx, st, *name)
	case "score":
		fs.Parse(args)
		if fs.NArg() != 1 {
			return errors.New("usage: viz score DATASET")
		}
		st, err := store.Open(ctx, store.FromEnv())
		if err != nil {
			return err
		}
		defer st.Close()
		return scoreSet(ctx, st, fs.Arg(0))
	}
	return fmt.Errorf("unknown command %q", cmd)
}

func open(ctx context.Context) (*store.Store, *objstore.Store, error) {
	st, err := store.Open(ctx, store.FromEnv())
	if err != nil {
		return nil, nil, err
	}
	obj, err := objstore.Open(objstore.FromEnv())
	return st, obj, err
}

func scoreSet(ctx context.Context, st *store.Store, name string) error {
	all, err := st.Datasets(ctx)
	if err != nil {
		return err
	}
	for _, d := range all {
		if d.Name == name {
			return score.Run(ctx, st, d, stale())
		}
	}
	return fmt.Errorf("no dataset called %q", name)
}

// stale is how long a track counts after its last report.
func stale() time.Duration {
	return time.Duration(number("VIZ_TRACK_STALE_SECONDS", 300)) * time.Second
}

// runStale is the same for the tracks of runs. Satellites come by only now and
// then, so those have to last longer.
func runStale() time.Duration {
	return time.Duration(number("VIZ_RUN_TRACK_STALE_SECONDS", 3600)) * time.Second
}

func runsRoot() string { return env("RUNS_PREFIX", "runs") }

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func number(k string, d float64) float64 {
	if f, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil && f > 0 {
		return f
	}
	return d
}
