// Package signature says how each class of entity reflects radar: a set of
// scattering centres in three dimensions, seen from any side.
package signature

// A STAND-IN with the final interface. The real one replaces this file.

import (
	"math"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
)

// Look is how a radar sees a target. Az and El are as world.State.Aspect gives
// them: degrees from the nose to the right side, and above the deck plane.
type Look struct {
	Az, El    float64
	Frequency float64 // Hz, centre
	Bandwidth float64 // Hz
	Pol       string  // HH, VV or HV
}

// Profile is reflected power by range, without noise.
type Profile struct {
	Bin   float64   // metres between bins
	Ref   float64   // the bin of the entity's reference point
	Sigma []float64 // m² in each bin, nearest to the radar first
}

// Scatterer is one visible scattering centre from one side. X is to the nose, Y
// to the right side and Z up, metres from the reference point: the middle of
// the entity at ground or water level (at the middle of the body for aircraft).
type Scatterer struct {
	X, Y, Z float64
	Sigma   float64 // m²
	Phase   float64 // radians, own phase of the reflection
}

// Model is the signature of one entity. It is safe for use by many goroutines.
type Model struct{ c *class.Class }

// For returns the model of a class. variant, such as the entity's number, makes
// small differences between members of the class.
func For(classID string, variant uint64) *Model { return &Model{class.Get(classID)} }

// RCS is the radar cross-section in m², averaged over the band.
func (m *Model) RCS(l Look) float64 { return m.c.Length * m.c.Height }

// Profile is the high range resolution profile over the band, for a radar that
// uses the named window (rect, hann, hamming or taylor35).
func (m *Model) Profile(l Look, window string) Profile {
	bin := 299792458 / (2 * l.Bandwidth) / 1.5
	n := max(16, 2*int(m.c.Length/bin))
	p := Profile{Bin: bin, Ref: float64(n) / 2, Sigma: make([]float64, n)}
	half := math.Abs(math.Cos(l.Az*math.Pi/180)) * m.c.Length / 2
	for i := range n {
		if math.Abs(float64(i)-p.Ref)*bin <= half+bin {
			p.Sigma[i] = 1
		}
	}
	return p
}

// Scatterers lists what is seen from a side, for making SAR images.
func (m *Model) Scatterers(l Look) []Scatterer { return []Scatterer{{Sigma: m.RCS(l)}} }
