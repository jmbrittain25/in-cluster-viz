// Package imagery plans and takes optical and SAR images of ports, airfields and ground sites.
package imagery

// A STAND-IN with the final interface. The real one replaces this file.

import (
	"context"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

type Config struct{}

func Defaults() Config { return Config{} }

type System struct{}

// New makes the system. shot, if not nil, is called for every image taken, on
// the goroutine that calls Step and with the same emit.
func New(env hifi.Env, cfg Config, shot func(hifi.Shot, hifi.Emit)) (*System, error) {
	return &System{}, nil
}

func (s *System) Name() string                                   { return "imagery" }
func (s *System) Satellites() []*space.Satellite                 { return nil }
func (s *System) Step(ctx context.Context, emit hifi.Emit) error { return nil }
