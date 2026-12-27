package imagery

import "testing"

func benchmarkDraw(b *testing.B, kind string) {
	st := gallerySite
	s := tryScene(kind, &st, 2560, 0.5, 100, 25, 32, 160, 0.3)
	gallery(s)
	for b.Loop() {
		if kind == sar {
			s.drawSAR()
		} else {
			s.drawOptical()
		}
	}
}

func BenchmarkOptical(b *testing.B) { benchmarkDraw(b, optical) }
func BenchmarkSAR(b *testing.B)     { benchmarkDraw(b, sar) }
