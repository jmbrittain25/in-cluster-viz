// Package run puts the simulator together: it moves the world, lets the sensors
// look at it, holds every file back until it is due, and keeps the clock.
package run

import (
	"bytes"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/classify"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/imagery"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/mti"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/selfreport"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/sigint"
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/world"
)

type Config struct {
	Seed  uint64    `yaml:"seed"`
	Start time.Time `yaml:"start"` // simulated; a fixed one makes each run the same
	// Duration of the scenario in simulated time.
	Duration time.Duration `yaml:"duration"`
	// Speed is simulated seconds per second; 0 is as fast as the machine can.
	Speed float64 `yaml:"speed"`
	// Truth is the time between two true states of an entity.
	TruthEvery time.Duration `yaml:"truth_every"`

	World          world.Config      `yaml:"world"`
	MTI            mti.Config        `yaml:"mti"`
	Signals        sigint.Config     `yaml:"signals"`
	Imagery        imagery.Config    `yaml:"imagery"`
	Classification classify.Config   `yaml:"classification"`
	SelfReports    selfreport.Config `yaml:"self_reports"`
}

func Defaults() Config {
	return Config{
		Seed: 1, Start: time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC), Duration: 72 * time.Hour, Speed: 60, TruthEvery: time.Minute,
		World: world.Defaults(), MTI: mti.Defaults(), Signals: sigint.Defaults(), Imagery: imagery.Defaults(),
		Classification: classify.Defaults(), SelfReports: selfreport.Defaults(),
	}
}

// Load reads settings over the defaults. An empty path gives the defaults.
func Load(path string) (Config, error) {
	c := Defaults()
	if path == "" {
		return c, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	return c, d.Decode(&c)
}
