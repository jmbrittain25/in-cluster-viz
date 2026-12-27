package imagery

import (
	"github.com/jmbrittain25/in-cluster-viz/internal/hifi"
)

const sarFrequency = 9.65e9

func (s *scene) drawSAR() []uint16                                          { return make([]uint16, s.n*s.n) }
func (s *scene) displaced(a *actor) (e, n float64)                          { return 0, 0 }
func (s *scene) judgeSAR(o *hifi.Object, a *actor, l *layout, e, n float64) {}
