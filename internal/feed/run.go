package feed

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/objstore"
)

// A run is one simulation. Everything of it lies under one prefix:
//
//	runs/<name>/in/<feed>/<day>/<minute>/...   what the tracker may read
//	runs/<name>/in/orbits/, in/sensors/        satellites, for the map
//	runs/<name>/out/tracks/<day>/<minute>/...  what the tracker writes
//	runs/<name>/truth/                         what really happened
//	runs/<name>/clock.json                     simulated time now
//	runs/<name>/control.json                   speed and pause, for the simulator
const (
	In     = "in"
	Out    = "out"
	Tracks = "tracks"
	Truth  = "truth"
)

// Clock says how far a run is. The simulator writes it about once a second.
type Clock struct {
	Run   string    `json:"run"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Now is simulated time. Every file available before Published is there.
	Now       time.Time `json:"now"`
	Published time.Time `json:"published"`
	Speed     float64   `json:"speed"`    // asked for; 0 is as fast as possible
	Achieved  float64   `json:"achieved"` // over the last seconds
	State     string    `json:"state"`    // running, paused or done
	Wall      time.Time `json:"wall"`     // when this was written
}

// Control is what a person asks of a running simulation.
type Control struct {
	Speed  float64 `json:"speed"`
	Paused bool    `json:"paused"`
}

func readJSON(ctx context.Context, s *objstore.Store, key string, v any) error {
	b, err := s.Get(ctx, key)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(ctx context.Context, s *objstore.Store, key string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return s.Put(ctx, key, b)
}

func at(run, name string) string { return strings.Trim(run, "/") + "/" + name }

func ReadClock(ctx context.Context, s *objstore.Store, run string) (c Clock, err error) {
	return c, readJSON(ctx, s, at(run, "clock.json"), &c)
}

func WriteClock(ctx context.Context, s *objstore.Store, run string, c Clock) error {
	return writeJSON(ctx, s, at(run, "clock.json"), c)
}

func ReadControl(ctx context.Context, s *objstore.Store, run string) (c Control, err error) {
	return c, readJSON(ctx, s, at(run, "control.json"), &c)
}

func WriteControl(ctx context.Context, s *objstore.Store, run string, c Control) error {
	return writeJSON(ctx, s, at(run, "control.json"), c)
}
