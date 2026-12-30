package feed

// LabelledLook is one radar look at a member of a known class. `sim looks`
// writes them as a stream of gob values, and a tracker that compares features
// learns from them what each class looks like. It is no measurement: the stream
// stands for a catalogue of signatures that a real tracker would be given.
type LabelledLook struct {
	Class string
	// Side and Elevation are the bands that the look stands for: every 5 degrees
	// from the nose (0) to the tail (36), and every 15 degrees up from the horizon.
	Side, Elevation int
	Az, El          float64   // degrees: of the radar from the nose, and above the horizon
	Frequency       float64   // Hz
	Bandwidth       float64   // Hz
	Sigma           []float64 // m² in each bin of range, nearest first
	Bin             float64   // metres between bins
	Spread          float64   // sum of the bins for a lone scatterer of 1 m²
}

// Sides and Elevations are how many bands there are.
const (
	Sides      = 37
	Elevations = 6
)
