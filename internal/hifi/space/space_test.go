package space

import (
	"math"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/geo"
)

func TestSatellites(t *testing.T) {
	at := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	sats, err := Shell{Prefix: "X", Total: 4, Planes: 2, Phasing: 1, Inclination: 60, AltitudeKm: 600}.Make(at, 91000)
	if err != nil {
		t.Fatal(err)
	}
	s := sats[0]
	p, v := s.At(at)
	if h := p.Norm() - geo.A; h < 570e3 || h > 640e3 {
		t.Errorf("height %.0f", h)
	}
	// About 7560 m/s in space, less or more by the turning Earth.
	if sp := v.Norm(); sp < 7000 || sp > 7700 {
		t.Errorf("speed %.0f", sp)
	}
	// New elements must not make the satellite jump far.
	later := at.Add(OrbitEvery)
	before, _ := s.At(later)
	if err := s.Renew(later); err != nil {
		t.Fatal(err)
	}
	after, _ := s.At(later)
	if d := after.Sub(before).Norm(); d > 30e3 {
		t.Errorf("jumps %.0f m", d)
	}
}

func TestSun(t *testing.T) {
	// Greenwich at noon on the June solstice: 90 - 51.48 + 23.44.
	el, az := Sun(0, 51.48, time.Date(2026, 6, 21, 12, 2, 0, 0, time.UTC))
	if math.Abs(el-61.96) > 0.05 || math.Abs(az-180) > 1 {
		t.Errorf("sun at %.2f, %.2f", el, az)
	}
}
