// Package classify stands for an automatic classifier of images: what it would
// find, miss and mix up.
package classify

// A STAND-IN with the final interface. The real one replaces this file.

import "github.com/jmbrittain25/in-cluster-viz/internal/hifi"

type Config struct{}

func Defaults() Config { return Config{} }

type Classifier struct{}

func New(env hifi.Env, cfg Config) (*Classifier, error) { return &Classifier{}, nil }

// Image makes the classification files for one image.
func (c *Classifier) Image(s hifi.Shot, emit hifi.Emit) {}
