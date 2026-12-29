// Package signature says how each class of entity reflects radar: a set of
// scattering centres in three dimensions, seen from any side.
//
// Every class is built from parts (plates, cylinders, corners, edges, inlets and
// many small details) whose reflection follows high-frequency formulas from
// Knott, Shaeffer and Tuley, "Radar Cross Section", and Ruck et al., "Radar
// Cross Section Handbook". RCS and range profiles both come from one coherent
// sum over those parts, so they agree with each other and with a SAR image made
// from the same Scatterers.
package signature

import (
	"math"
	"sync"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
)

const c0 = 299792458 // m/s

// Look is how a radar sees a target. Az and El are as world.State.Aspect gives
// them: degrees from the nose to the right side, and above the deck plane.
type Look struct {
	Az, El    float64
	Frequency float64 // Hz, centre
	Bandwidth float64 // Hz
	Pol       string  // HH, VV or HV
}

// Unit is the direction from the target to the radar in body axes: to the nose,
// to the right side and up.
func (l Look) Unit() (x, y, z float64) {
	sa, ca := math.Sincos(l.Az * math.Pi / 180)
	se, ce := math.Sincos(l.El * math.Pi / 180)
	return ce * ca, ce * sa, se
}

// Scatterer is one visible scattering centre from one side. X is to the nose, Y
// to the right side and Z up, metres from the reference point: the middle of
// the entity at ground or water level (at the middle of the body for aircraft).
//
// The field at frequency f towards a unit vector u is the sum over scatterers of
// √Sigma · exp(j(Phase + 4πf/c · u·(X,Y,Z))), and the RCS is its square.
type Scatterer struct {
	X, Y, Z float64
	Sigma   float64 // m²
	Phase   float64 // radians, own phase of the reflection
}

// Model is the signature of one entity. It is safe for use by many goroutines.
type Model struct {
	shape *shape
	seed  uint64
	scale vec // of this one's length, width and height to the nominal ones
}

// layouts is how many different arrangements a class has: other stacks of
// containers, another place for the deckhouse, other fittings. They are shared
// between entities, which differ further in size and in the phase and strength
// of every part, so that a model costs a few bytes for each entity.
const layouts = 6

type shapeKey struct {
	class  string
	layout int
}

var shapes sync.Map // shapeKey to func() *shape

// For returns the model of a class. variant, such as the entity's number, makes
// small differences between members of the class.
func For(classID string, variant uint64) *Model {
	c := class.Get(classID)
	if c == nil {
		panic("signature: no class " + classID)
	}
	seed := mix(variant ^ hash(classID))
	k := shapeKey{classID, int(seed % layouts)}
	f, ok := shapes.Load(k)
	if !ok {
		f, _ = shapes.LoadOrStore(k, sync.OnceValue(func() *shape { return newShape(c, k.layout) }))
	}
	m := &Model{shape: f.(func() *shape)(), seed: seed}
	for i := range m.scale {
		m.scale[i] = 0.98 + 0.04*unit(mix(seed+uint64(i)+1))
	}
	return m
}

// Scatterers lists what is seen from a side, for making SAR images. Parts more
// than 70 dB below the strongest are left out.
func (m *Model) Scatterers(l Look) []Scatterer {
	w := work.Get().(*workspace)
	defer work.Put(w)
	m.see(l, w)
	top := 0.0
	for _, e := range w.echoes {
		top = max(top, e.amp*e.amp)
	}
	o := make([]Scatterer, 0, len(w.echoes))
	for _, e := range w.echoes {
		if s := e.amp * e.amp; s > top*1e-7 {
			o = append(o, Scatterer{e.p[0], e.p[1], e.p[2], s, e.phase})
		}
	}
	return o
}

// mix is the finaliser of splitmix64: a cheap hash of a number.
func mix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

func hash(s string) uint64 {
	h := uint64(len(s))
	for _, b := range []byte(s) {
		h = mix(h ^ uint64(b))
	}
	return h
}

// unit turns a hash into a number from 0 to 1.
func unit(h uint64) float64 { return float64(h>>11) / (1 << 53) }
