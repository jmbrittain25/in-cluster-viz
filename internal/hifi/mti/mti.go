// Package mti simulates radar satellites that detect what moves.
package mti

// A STAND-IN with the final interface. The real one replaces this file.

import (
	"context"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

type Config struct{}

func Defaults() Config { return Config{} }

type System struct{}

func New(env hifi.Env, cfg Config) (*System, error) { return &System{}, nil }

func (s *System) Name() string                                   { return "mti" }
func (s *System) Satellites() []*space.Satellite                 { return nil }
func (s *System) Step(ctx context.Context, emit hifi.Emit) error { return nil }
