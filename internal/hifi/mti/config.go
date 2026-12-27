package mti

import (
	"errors"
	"fmt"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/space"
)

// Config describes the constellation, the radar that every satellite carries
// and how it divides its time. The numbers are those of an imagined radar of
// the size that public studies of space-based radar discuss, not of a real one.
type Config struct {
	Constellation space.Shell `yaml:"constellation"`
	// Region is the polygon to search as lon, lat. Empty means the whole world of
	// the simulation.
	Region [][2]float64 `yaml:"region"`
	// CellDeg is the size of a search cell in degrees of latitude. One dwell
	// covers one cell, or several when seen from far away.
	CellDeg float64 `yaml:"cell_deg"`

	MinGrazing float64 `yaml:"min_grazing_deg"`
	MaxGrazing float64 `yaml:"max_grazing_deg"` // above it lies the nadir hole
	MaxSquint  float64 `yaml:"max_squint_deg"`  // from broadside, fore and aft, along the ground at the target

	Radar    Radar  `yaml:"radar"`
	Ground   Mode   `yaml:"ground"`
	Maritime Mode   `yaml:"maritime"`
	Air      Mode   `yaml:"air"`
	Errors   Errors `yaml:"errors"`

	// SiteBoost and Areas ask for shorter revisits: a cell with a boost of 2 is
	// due after half the goal of its mode.
	SiteBoost float64 `yaml:"site_boost"`
	Areas     []Area  `yaml:"areas"`

	Latency Latency `yaml:"latency"`
}

// Radar is a planar array that faces the Earth, long side along the velocity. Its
// gain falls with the cosine of the scan angle to the power 1.25, each way.
type Radar struct {
	Frequency   float64 `yaml:"frequency_hz"`
	Length      float64 `yaml:"length_m"` // along track
	Height      float64 `yaml:"height_m"`
	Power       float64 `yaml:"average_power_w"`
	Efficiency  float64 `yaml:"efficiency"` // of the aperture
	NoiseFigure float64 `yaml:"noise_figure_db"`
	Loss        float64 `yaml:"loss_db"` // everything that is not modelled on its own
	// Mismatch between receive channels limits how deep clutter is cancelled.
	Mismatch float64 `yaml:"channel_mismatch_db"`
	Overhead float64 `yaml:"overhead_s"` // between dwells
}

// Mode is a kind of dwell.
type Mode struct {
	// PRFs holds one pulse rate for each coherent interval of the dwell. Blind
	// speeds differ between them.
	PRFs      []float64 `yaml:"prfs_hz"`
	CPI       float64   `yaml:"cpi_s"` // length of one coherent interval
	Bandwidth float64   `yaml:"bandwidth_hz"`
	// Cell is the range over which the detector adds up the resolution cells.
	Cell     float64 `yaml:"detection_cell_m"`
	PFA      float64 `yaml:"pfa"`       // for one detection cell
	MinSpeed float64 `yaml:"min_speed"` // m/s of measured range rate
	MaxSpeed float64 `yaml:"max_speed"`
	Pol      string  `yaml:"polarization"`
	Goal     float64 `yaml:"revisit_goal_s"`
	// Rest is the share of the goal during which a cell is left alone.
	Rest float64 `yaml:"rest"`
	// Target is the RCS in m² for which a dwell should reach Enough, the energy
	// over noise in dB. A look from so far away that it does not counts in part:
	// the cell is due again sooner, and nearer cells come first.
	Target float64 `yaml:"design_target_m2"`
	Enough float64 `yaml:"design_snr_db"`
}

// Dwell is how long one look takes, in seconds.
func (m *Mode) Dwell() float64 { return float64(len(m.PRFs)) * m.CPI }

// Area is a circle that is looked at more often.
type Area struct {
	Lon    float64 `yaml:"lon"`
	Lat    float64 `yaml:"lat"`
	Radius float64 `yaml:"radius_km"`
	Boost  float64 `yaml:"boost"`
}

// Errors are one sigma, and the same for all detections of a dwell except where
// noted.
type Errors struct {
	Ephemeris  float64 `yaml:"ephemeris_m"` // on each axis
	Velocity   float64 `yaml:"velocity_mps"`
	Range      float64 `yaml:"range_bias_m"` // timing and atmosphere
	Along      float64 `yaml:"pointing_along_rad"`
	Elevation  float64 `yaml:"pointing_elevation_rad"`
	Terrain    float64 `yaml:"terrain_m"` // of the radar's terrain model, for each detection
	Sea        float64 `yaml:"sea_m"`     // tide, geoid and waves, for each detection
	Gain       float64 `yaml:"gain_db"`
	GainTarget float64 `yaml:"gain_target_db"` // for each detection
	// MaxCross is the largest cross-range error with which a detection is still
	// reported. Very slow targets cannot be told from clutter at a slightly other
	// angle, so that their place is poorly known.
	MaxCross float64 `yaml:"max_cross_range_m"`
}

// Latency is from the end of a dwell to delivery: a lognormal, with a share of
// files that a busy link holds up.
type Latency struct {
	Median float64 `yaml:"median_s"`
	Spread float64 `yaml:"spread"` // sigma of the logarithm
	Late   float64 `yaml:"late_share"`
	Max    float64 `yaml:"max_s"`
}

func Defaults() Config {
	return Config{
		Constellation: space.Shell{Prefix: "MTI", Total: 32, Planes: 8, Phasing: 3, Inclination: 50, AltitudeKm: 1000, HalfFOV: 59.3},
		CellDeg:       0.25, MinGrazing: 6, MaxGrazing: 70, MaxSquint: 67,
		Radar:     Radar{Frequency: 9.8e9, Length: 16, Height: 4, Power: 15000, Efficiency: 0.65, NoiseFigure: 2.5, Loss: 4, Mismatch: -35, Overhead: 0.004},
		Ground:    Mode{PRFs: []float64{4700, 5300, 6100}, CPI: 0.05, Bandwidth: 600e6, Cell: 6, PFA: 2e-10, MinSpeed: 0.8, MaxSpeed: 45, Pol: "HH", Goal: 240, Rest: 0.7, Target: 10, Enough: 22},
		Maritime:  Mode{PRFs: []float64{4700, 5300, 6100}, CPI: 0.06, Bandwidth: 150e6, Cell: 30, PFA: 2e-10, MinSpeed: 0.5, MaxSpeed: 45, Pol: "HH", Goal: 400, Rest: 0.7, Target: 30, Enough: 22},
		Air:       Mode{PRFs: []float64{4700, 5300, 6100}, CPI: 0.03, Bandwidth: 300e6, Cell: 10, PFA: 2e-10, MinSpeed: 15, MaxSpeed: 450, Pol: "HH", Goal: 120, Rest: 0.7, Target: 10, Enough: 20},
		SiteBoost: 1.5,
		Errors: Errors{Ephemeris: 3, Velocity: 0.02, Range: 2, Along: 8e-6, Elevation: 60e-6, Terrain: 8, Sea: 1.5,
			Gain: 0.7, GainTarget: 0.5, MaxCross: 1500},
		Latency: Latency{Median: 3.8, Spread: 0.35, Late: 0.02, Max: 30},
	}
}

func (c *Config) check() error {
	if len(c.Region) > 0 && len(c.Region) < 3 {
		return errors.New("the region needs at least three corners")
	}
	if c.CellDeg <= 0 || c.Radar.Length <= 0 || c.Radar.Height <= 0 || c.Radar.Power <= 0 || c.Radar.Frequency <= 0 {
		return errors.New("cell size, frequency, antenna size and power must be above zero")
	}
	if c.MinGrazing <= 0 || c.MaxGrazing <= c.MinGrazing {
		return errors.New("grazing limits must be above zero and in order")
	}
	for i, m := range []*Mode{&c.Ground, &c.Maritime, &c.Air} {
		if len(m.PRFs) == 0 || m.CPI <= 0 || m.Bandwidth <= 0 || m.Cell <= 0 || m.PFA <= 0 || m.PFA >= 0.1 || m.Goal <= 0 || m.Target <= 0 {
			return fmt.Errorf("%s mode: prfs, cpi, bandwidth, cell, pfa, goal and design target must be above zero", modeNames[i])
		}
		if m.Dwell() > 0.5 {
			return fmt.Errorf("%s mode: a dwell longer than half a second is not supported", modeNames[i])
		}
	}
	return nil
}
