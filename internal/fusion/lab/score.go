package lab

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/class"
)

// Identity says how well detections were given lasting identities. Each true
// entity is matched with at most one identity and the other way round.
type Identity struct {
	Detections int     // of true entities
	Given      int     // those that got any identity
	F1         float64 // of the matching, as in multi-object tracking (IDF1)
	Precision  float64
	Recall     float64
	Purity     float64 // share of the given that belong to the main entity of their identity
	Whole      float64 // share of all that are in the main identity of their entity
	Entities   int
	Identities int     // with at least three detections
	PerEntity  float64 // identities with at least three of its detections, for an entity with at least six
	Mixed      float64 // share of identities where a second entity has more than a tenth
}

func (s Identity) String() string {
	return fmt.Sprintf("F1 %.3f  prec %.3f  rec %.3f  purity %.3f  whole %.3f  ids/entity %.2f  mixed %.3f  ids %d  ents %d  given %.3f",
		s.F1, s.Precision, s.Recall, s.Purity, s.Whole, s.PerEntity, s.Mixed, s.Identities, s.Entities, float64(s.Given)/float64(s.Detections))
}

// ScoreIdentity compares identities with the truth. Pairs hold entity and
// identity of each detection; an empty identity means that it got none.
func ScoreIdentity(pairs [][2]string) Identity {
	var s Identity
	n := map[[2]string]int{}
	byE, byI := map[string]int{}, map[string]int{}
	for _, p := range pairs {
		if p[0] != "" {
			s.Detections++
			byE[p[0]]++
		}
		if p[1] != "" {
			byI[p[1]]++
			if p[0] != "" {
				s.Given++
				n[p]++
			}
		}
	}
	type cell struct {
		k [2]string
		n int
	}
	var cells []cell
	for k, v := range n {
		cells = append(cells, cell{k, v})
	}
	slices.SortFunc(cells, func(a, b cell) int {
		return cmp.Or(cmp.Compare(b.n, a.n), cmp.Compare(a.k[0], b.k[0]), cmp.Compare(a.k[1], b.k[1]))
	})
	usedE, usedI := map[string]bool{}, map[string]bool{}
	mainE, mainI := map[string]bool{}, map[string]bool{}
	parts, second := map[string]int{}, map[string]int{}
	matched, pure, whole := 0, 0, 0
	for _, c := range cells {
		e, i := c.k[0], c.k[1]
		if !usedE[e] && !usedI[i] {
			usedE[e], usedI[i] = true, true
			matched += c.n
		}
		if !mainE[e] {
			mainE[e] = true
			whole += c.n
		}
		if !mainI[i] {
			mainI[i] = true
			pure += c.n
		} else {
			second[i] = max(second[i], c.n)
		}
		if c.n >= 3 {
			parts[e]++
		}
	}
	all := 0
	for i, v := range byI {
		all += v
		if v >= 3 {
			s.Identities++
			if float64(second[i]) > 0.1*float64(v) {
				s.Mixed++
			}
		}
	}
	s.Mixed /= float64(max(1, s.Identities))
	ents := 0
	for e, v := range byE {
		if v >= 6 {
			ents++
			s.PerEntity += float64(parts[e])
		}
	}
	s.Entities = len(byE)
	s.PerEntity /= float64(max(1, ents))
	s.Precision = float64(matched) / float64(max(1, all))
	s.Recall = float64(matched) / float64(max(1, s.Detections))
	s.F1 = 2 * float64(matched) / float64(max(1, all+s.Detections))
	s.Purity = float64(pure) / float64(max(1, s.Given))
	s.Whole = float64(whole) / float64(max(1, s.Detections))
	return s
}

// Groups splits the entities by domain, and by whether they ever reported
// themselves within the recording.
func (r *Recording) Groups() map[string]string {
	told := map[string]bool{}
	for i := range r.Items {
		if it := &r.Items[i]; it.Report != nil {
			for _, e := range it.Entities {
				told[e] = true
			}
		}
	}
	o := map[string]string{}
	for id, b := range r.Beings {
		c := class.Get(b.Class)
		g := c.Kind.String()
		if c.Also != 0 {
			g = "cross-domain"
		}
		if told[id] {
			g += ", reports"
		} else {
			g += ", silent"
		}
		o[id] = g
	}
	return o
}

// ByGroup scores the detections of each group on their own.
func ByGroup(pairs [][2]string, groups map[string]string) map[string]Identity {
	split := map[string][][2]string{}
	for _, p := range pairs {
		if g := groups[p[0]]; g != "" {
			split[g] = append(split[g], p)
		}
	}
	o := map[string]Identity{}
	for g, p := range split {
		o[g] = ScoreIdentity(p)
	}
	return o
}
