// Package feedtracker is a basic tracker for the feeds: it watches an input
// prefix, fuses what arrives, and writes one file per track point.
package feedtracker

// A STAND-IN with the final interface. The real one replaces this file.

import (
	"context"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// Run reads new files under in and writes track files under out until ctx ends.
func Run(ctx context.Context, s *objstore.Store, in, out string) error {
	<-ctx.Done()
	return ctx.Err()
}
