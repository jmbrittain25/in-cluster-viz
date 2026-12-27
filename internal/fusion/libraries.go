package fusion

import (
	"bytes"
	_ "embed"
	"encoding/gob"
	"math"
	"sync"

	"github.com/klauspost/compress/zstd"

	"github.com/jmbrittain25/in-cluster-viz/internal/hifi/signature"
)

// Libraries holds one library for each bandwidth that the radars use: a finer
// profile looks different.
type Libraries []*Library

// For picks the one made for the nearest bandwidth.
func (l Libraries) For(bandwidth float64) *Library {
	best := l[0]
	for _, x := range l {
		if math.Abs(math.Log(x.Bandwidth/bandwidth)) < math.Abs(math.Log(best.Bandwidth/bandwidth)) {
			best = x
		}
	}
	return best
}

func (l Libraries) Encode() ([]byte, error) {
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(l); err != nil {
		return nil, err
	}
	z, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBetterCompression))
	if err != nil {
		return nil, err
	}
	return z.EncodeAll(b.Bytes(), nil), nil
}

func DecodeLibraries(b []byte) (l Libraries, err error) {
	z, err := zstd.NewReader(nil)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	if b, err = z.DecodeAll(b, nil); err != nil {
		return nil, err
	}
	return l, gob.NewDecoder(bytes.NewReader(b)).Decode(&l)
}

// PhysicsLibraries builds the libraries from the signature model, with made-up
// members of each class. It takes some seconds.
func PhysicsLibraries(perPage int, seed uint64) Libraries {
	looks := func(id string, variant uint64, l signature.Look) signature.Profile {
		return signature.For(id, variant).Profile(l, "taylor35")
	}
	var o Libraries
	for _, bw := range []float64{150e6, 300e6, 600e6} {
		o = append(o, BuildLibrary(looks, 9.8e9, bw, perPage, seed))
	}
	return o
}

//go:embed physics.gob.zst
var physics []byte

// Physics is the library that comes with the program: `fusion library` made it.
var Physics = sync.OnceValue(func() Libraries {
	l, err := DecodeLibraries(physics)
	if err != nil {
		panic(err)
	}
	return l
})
