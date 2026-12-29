// Package hifi holds what the parts of the high-fidelity simulator share.
package hifi

import (
	"context"
	"hash/fnv"
	"math/rand/v2"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/feed"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

// Env is what every sensor system gets when it is made.
type Env struct {
	Seed       uint64
	Start, End time.Time
	World      *world.World
}

// Rand returns a random source of its own for a named use, the same each run.
// Never share one between goroutines, nor let its use depend on wall-clock time.
func (e Env) Rand(name string) *rand.Rand {
	h := fnv.New64a()
	h.Write([]byte(name))
	return rand.New(rand.NewPCG(e.Seed, h.Sum64()))
}

// Item is one file to deliver at Header.Available.
type Item struct {
	Header feed.Header
	Ext    string // json or tif
	// Data makes the content. It runs when the file is due, on any goroutine, so
	// it must hold copies of what it needs from the world.
	Data func() ([]byte, error)
	// Entities are the IDs of the true entities behind it: none for a false
	// alarm, several for an image. They go only to the truth.
	Entities []string
	Note     string // for the truth, such as false_alarm or decoy
}

// Emit takes files in any order. Available must not lie before the step.
type Emit func(Item)

// System is one kind of sensor with its satellites and its ground processing.
type System interface {
	Name() string
	Satellites() []*space.Satellite
	// Step covers the second that starts at the world's Now. The world has not
	// moved on yet: use State.After for moments within the second.
	Step(ctx context.Context, emit Emit) error
}
