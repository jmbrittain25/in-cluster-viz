package sigint

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jmbrittain25/in-cluster-viz/internal/wire"
)

// TestDump writes the true emitters and when each was on, for the checks in
// docs/hifi/checks/sigint.py. The world repeats itself, so this fits a run with
// the default settings. It works only when SIGINT_DUMP names a file;
// SIGINT_HOURS is how long to go.
func TestDump(t *testing.T) {
	name := os.Getenv("SIGINT_DUMP")
	if name == "" {
		t.Skip("SIGINT_DUMP is not set")
	}
	hours, err := strconv.Atoi(os.Getenv("SIGINT_HOURS"))
	if err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, 1)
	s, err := New(env, Defaults())
	if err != nil {
		t.Fatal(err)
	}
	type span [2]float64 // hours since the start
	type row struct {
		Entity, Class, Persona string
		Emitter                Emitter
		On, Moving             []span
	}
	es := env.World.Entities()
	rows := make([]row, len(s.units))
	was, moved := make([]bool, len(rows)), make([]bool, len(rows))
	for i := range rows {
		e := &es[s.units[i].Entity]
		rows[i] = row{Entity: e.ID, Class: e.Class.ID, Persona: string(e.Persona), Emitter: s.units[i].Emitter}
	}
	mark := func(v []span, was *bool, is bool, at float64) []span {
		if is && !*was {
			v = append(v, span{at, float64(hours)})
		} else if !is && *was {
			v[len(v)-1][1] = at
		}
		*was = is
		return v
	}
	for i := range hours * 3600 {
		states := env.World.States()
		for k := range s.units {
			u := &s.units[k]
			u.step(start.Add(time.Duration(i)*time.Second).Unix(), &states[u.Entity])
			at := float64(i) / 3600
			rows[k].On = mark(rows[k].On, &was[k], u.on, at)
			if u.kind == wire.Ground {
				rows[k].Moving = mark(rows[k].Moving, &moved[k], u.regime == moving, at)
			}
		}
		env.World.Step()
	}
	b, err := json.Marshal(rows)
	if err == nil {
		err = os.WriteFile(name, b, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}
