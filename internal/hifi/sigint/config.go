package sigint

import (
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

// What a satellite can say about where an emitter is: the levels of feed.Signal.
const (
	detection   = "detection"
	bearing     = "bearing"
	geolocation = "geolocation"
)

type Config struct {
	Fleets   []Fleet   `yaml:"fleets"`
	Stations []Station `yaml:"stations"`
	// StationElevation is the lowest at which a station receives, in degrees.
	StationElevation float64 `yaml:"station_elevation_deg"`
	// ContactChance is the share of station passes that a satellite is given.
	ContactChance float64 `yaml:"contact_chance"`
	// Processing on the ground: the median time by level.
	Processing map[string]time.Duration `yaml:"processing"`
	// Ghosts is how many false interceptions there are for each true one, and
	// WrongPRI the share of pulse trains taken apart wrongly.
	Ghosts   float64 `yaml:"ghosts"`
	WrongPRI float64 `yaml:"wrong_pri"`
}

// Fleet is a group of like satellites.
type Fleet struct {
	Level       string `yaml:"level"` // detection, bearing or geolocation
	space.Shell `yaml:",inline"`
	// Members fly together and locate emitters by differences in time and
	// frequency; the shell then counts clusters. Spacing are degrees along the
	// orbit and between orbit planes.
	Members      int     `yaml:"members"`
	AlongDeg     float64 `yaml:"along_deg"`
	CrossDeg     float64 `yaml:"cross_deg"`
	Gain         float64 `yaml:"gain_dbi"`
	MinElevation float64 `yaml:"min_elevation_deg"`
	// Spot is the half-angle of a beam that is pointed at one area after
	// another; 0 is an antenna that takes in the whole field of view.
	Spot float64 `yaml:"spot_deg"`
	// Capacity is how many emitters one dwell can take apart; any others are lost.
	Capacity int     `yaml:"capacity"`
	TimingNS float64 `yaml:"timing_ns"`          // of each receiver's clock and position
	Clock    float64 `yaml:"clock_stability"`    // share of the frequency, one sigma
	Boresite float64 `yaml:"boresight_deg"`      // constant during a pass
	Array    float64 `yaml:"interferometer_deg"` // of a single measurement, at best
	Plan     []Dwell `yaml:"plan"`
}

// Dwell is a time spent listening to a range of frequencies.
type Dwell struct {
	Lo      float64 `yaml:"lo_mhz"`
	Hi      float64 `yaml:"hi_mhz"`
	Seconds int     `yaml:"seconds"`
}

func Defaults() Config {
	shell := func(prefix string, total, planes int, incl, alt, fov, raan, anomaly float64) space.Shell {
		return space.Shell{Prefix: prefix, Total: total, Planes: planes, Phasing: 1, Inclination: incl, AltitudeKm: alt, HalfFOV: fov, RAAN: raan, Anomaly: anomaly}
	}
	x, s, l := Dwell{9250, 9550, 9}, Dwell{2700, 3400, 9}, Dwell{1080, 1100, 3}
	xLow, xHigh, c := Dwell{8500, 9250, 5}, Dwell{9550, 10500, 5}, Dwell{4200, 5900, 5}
	sat, vhf, low := Dwell{1610, 1665, 4}, Dwell{118, 174, 6}, Dwell{30, 88, 5}
	uhf := Dwell{430, 480, 4}
	return Config{
		Fleets: []Fleet{
			{Level: detection, Shell: shell("SIGDET", 10, 5, 53, 550, 60, 10, 0), Members: 1, Gain: 15, MinElevation: 8, Spot: 18, Capacity: 24,
				Plan: []Dwell{x, s, vhf, x, l, xLow, s, sat, x, uhf, xHigh, s, c, low}},
			{Level: bearing, Shell: shell("SIGDF", 6, 3, 63, 700, 60, 40, 20), Members: 1, Gain: 6, MinElevation: 8, Capacity: 15, Boresite: 0.5, Array: 1.0,
				Plan: []Dwell{x, s, l, xLow, c, sat, xHigh}},
			{Level: geolocation, Shell: shell("SIGLOC", 3, 3, 50, 580, 60, 0, 60), Members: 3, AlongDeg: 1.4, CrossDeg: 1.6, Gain: 7, MinElevation: 8, Capacity: 24, TimingNS: 70, Clock: 2e-11,
				Plan: []Dwell{x, s, vhf, l, xLow, sat, c, uhf, xHigh, low}},
			{Level: geolocation, Shell: shell("SIGQUAD", 2, 2, 60, 620, 60, 70, 150), Members: 4, AlongDeg: 1.6, CrossDeg: 1.2, Gain: 7, MinElevation: 8, Capacity: 24, TimingNS: 50, Clock: 1e-11,
				Plan: []Dwell{x, s, vhf, l, xLow, sat, c, uhf, xHigh, low}},
		},
		// Places where commercial ground station networks are.
		Stations: []Station{{"Svalbard", 15.4, 78.2}, {"Fairbanks", -147.5, 64.9}, {"Punta Arenas", -70.9, -52.9},
			{"Hartebeesthoek", 27.7, -25.9}, {"Awarua", 168.4, -46.5}, {"Dongara", 115.3, -29.0}, {"Hawaii", -155.7, 19.0}},
		StationElevation: 8, ContactChance: 0.7,
		Processing: map[string]time.Duration{detection: 5 * time.Minute, bearing: 8 * time.Minute, geolocation: 15 * time.Minute},
		Ghosts:     0.008, WrongPRI: 0.02,
	}
}
