package feedtracker

import (
	"context"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Fetch reads and checks measurement files, for others that read the same feeds.
// Broken ones are nil.
func Fetch(ctx context.Context, s *objstore.Store, files []feed.File) ([]any, error) {
	r := runner{store: s}
	return r.fetch(ctx, files)
}
