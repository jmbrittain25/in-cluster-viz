package fusion

import "math"

// Alike is the likeness of two profiles, 0 to 1: the largest correlation of
// their amplitudes over small shifts.
func Alike(a, b *Look) float64 {
	if len(a.Sigma) == 0 || len(b.Sigma) == 0 {
		return 0
	}
	bin := max(a.Bin, b.Bin)
	x, y := resample(a, bin), resample(b, bin)
	best := 0.0
	for s := -3; s <= 3; s++ {
		sum := 0.0
		for i := range x {
			if j := i + s; j >= 0 && j < len(y) {
				sum += x[i] * y[j]
			}
		}
		best = max(best, sum)
	}
	return best
}

// resample gives amplitudes above the noise in steps of bin around the middle,
// with a sum of squares of one.
func resample(l *Look, bin float64) []float64 {
	clean := make([]float64, len(l.Sigma))
	for i, v := range l.Sigma {
		if v > 4*l.Noise {
			clean[i] = v - l.Noise
		}
	}
	mid := centroid(clean)
	const half = 32
	o := make([]float64, 2*half+1)
	n := 0.0
	for i, v := range clean {
		k := int(math.Round((float64(i)-mid)*l.Bin/bin)) + half
		if k >= 0 && k < len(o) {
			o[k] += v
		}
	}
	for i := range o {
		n += o[i]
	}
	for i := range o {
		o[i] = math.Sqrt(o[i] / max(n, 1e-12))
	}
	return o
}
