package main

import (
	"context"
	"flag"
	"os"
	"strings"

	"github.com/jmbrittain25/in-cluster-viz/internal/feedtracker"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion"
	"github.com/jmbrittain25/in-cluster-viz/internal/fusion/live"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// liveRun works beside a tracker, on the files in S3.
func liveRun(ctx context.Context, fs *flag.FlagSet, args []string) error {
	in := fs.String("in", env("FEED_IN_PREFIX", "runs/demo/in"), "prefix to read measurement files from")
	tracks := fs.String("tracks", env("FUSION_TRACKS_PREFIX", "runs/demo/out"), "prefix that the tracker writes to")
	out := fs.String("out", env("FUSION_OUT_PREFIX", "runs/demo/fusion"), "prefix to write to")
	with := fs.String("uses", env("FUSION_USES", "features,reports,images,signals"), "kinds of evidence, separated by commas")
	model := fs.String("learned", env("FUSION_LEARNED", ""), "learned numbers to use, instead of those that come with the program")
	fs.Parse(args)
	o := live.Options{In: strings.Trim(*in, "/"), Tracks: strings.Trim(*tracks, "/"), Out: strings.Trim(*out, "/"),
		Feeds: feedtracker.Feeds, Config: fusion.DefaultConfig(), Model: fusion.Trained(), Libs: fusion.Physics()}
	o.Config.Draws = 6
	var err error
	if o.Config.Uses, err = uses(*with); err != nil {
		return err
	}
	if *model != "" {
		if o.Model, err = fusion.ReadLearned(*model); err != nil {
			return err
		}
	}
	s, err := objstore.Open(objstore.FromEnv())
	if err != nil {
		return err
	}
	if err := s.EnsureBucket(ctx); err != nil {
		return err
	}
	return live.Run(ctx, s, o)
}
