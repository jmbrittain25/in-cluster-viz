// Package sim simulates everything around the viz tool: hidden ground truth,
// satellites that measure it, and a tasking service. The tracker lives in its
// own package and sees only the measurements.
package sim

import (
	"bytes"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jmbrittain25/in-cluster-viz/internal/tracker"
)

type Config struct {
	Seed  uint64    `yaml:"seed"`
	Start time.Time `yaml:"start"` // zero means now, on a whole minute
	// Duration of an offline scenario. Live runs go on until stopped.
	Duration time.Duration `yaml:"duration"`

	Ground   int `yaml:"ground"`
	Maritime int `yaml:"maritime"`
	Air      int `yaml:"air"`

	Satellites   int           `yaml:"satellites"`
	AltitudeKm   float64       `yaml:"altitude_km"`
	HalfFOVDeg   float64       `yaml:"half_fov_deg"`
	OrbitUpdate  time.Duration `yaml:"orbit_update"`           // how often new orbit elements arrive
	RevisitSec   float64       `yaml:"revisit_seconds"`        // time between looks at a visible object
	TaskedSec    float64       `yaml:"tasked_revisit_seconds"` // the same inside an active task
	FalseAlarms  float64       `yaml:"false_alarm_rate"`       // as a share of real measurements
	AngleSigma   float64       `yaml:"angle_sigma_rad"`        // across the line of sight
	RangeSigma   float64       `yaml:"range_sigma_m"`          // along the line of sight
	TaskedFactor float64       `yaml:"tasked_sigma_factor"`

	TasksPerDay  int           `yaml:"tasks_per_day"`
	TaskHorizon  time.Duration `yaml:"task_horizon"`
	TruthSeconds int           `yaml:"truth_seconds"`

	Tracker tracker.Config `yaml:"tracker"`
}

func Defaults() Config {
	return Config{
		Seed: 1, Duration: 6 * time.Hour,
		Ground: 4000, Maritime: 3000, Air: 3000,
		Satellites: 200, AltitudeKm: 500, HalfFOVDeg: 60, OrbitUpdate: 6 * time.Hour,
		RevisitSec: 1.6, TaskedSec: 0.8, FalseAlarms: 0.002,
		AngleSigma: 6e-5, RangeSigma: 150, TaskedFactor: 0.5,
		TasksPerDay: 400, TaskHorizon: 24 * time.Hour, TruthSeconds: 60,
		Tracker: tracker.Defaults(),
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
