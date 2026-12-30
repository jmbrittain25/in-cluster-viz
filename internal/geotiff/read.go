// Package geotiff makes pictures of the 16-bit greyscale GeoTIFFs of the imagery
// feed: tiled and compressed, as multi-int-sim writes them. feed.Description
// reads what they say about themselves.
package geotiff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"math"
	"runtime"
	"slices"
	"sync"

	"github.com/klauspost/compress/zlib"
)

// Kinds of TIFF values.
const (
	ascii  = 2
	short  = 3
	long   = 4
	double = 12
)

// file is an opened GeoTIFF whose tiles are still compressed.
type file struct {
	w, h, bits, tw, th int
	affine             [6]float64
	plain              bool // pixels are stored as they are, not as differences
	desc               []byte
	tiles              [][]byte
}

var errBad = errors.New("geotiff: not a tiled 16-bit file as the simulator writes them")

// open reads the directory. Every offset is checked, for files come from a store
// that others can write to.
func open(b []byte) (*file, error) {
	if len(b) < 10 || string(b[:4]) != "II*\x00" {
		return nil, errBad
	}
	le := binary.LittleEndian
	at := int(le.Uint32(b[4:]))
	if at < 8 || at+2 > len(b) {
		return nil, errBad
	}
	n := int(le.Uint16(b[at:]))
	if at+2+12*n > len(b) {
		return nil, errBad
	}
	f := &file{bits: 16}
	var offsets, counts []uint32
	depth, compression, predictor := 0, 0, 1
	for i := range n {
		e := b[at+2+12*i:][:12]
		id, kind, count := le.Uint16(e), le.Uint16(e[2:]), int(le.Uint32(e[4:]))
		size := map[uint16]int{ascii: 1, short: 2, long: 4, double: 8}[kind] * count
		if size == 0 {
			continue
		}
		v := e[8:]
		if size > 4 {
			off := int(le.Uint32(v))
			if size < 0 || off < 0 || off+size > len(b) {
				return nil, errBad
			}
			v = b[off : off+size]
		}
		ints := func() []uint32 {
			o := make([]uint32, count)
			for i := range o {
				switch kind {
				case short:
					o[i] = uint32(le.Uint16(v[2*i:]))
				case long:
					o[i] = le.Uint32(v[4*i:])
				}
			}
			return o
		}
		reals := func(want int) []float64 {
			o := make([]float64, max(count, want))
			for i := range count {
				if kind == double {
					o[i] = math.Float64frombits(le.Uint64(v[8*i:]))
				}
			}
			return o
		}
		switch id {
		case 256:
			f.w = int(ints()[0])
		case 257:
			f.h = int(ints()[0])
		case 258:
			depth = int(ints()[0])
		case 259:
			compression = int(ints()[0])
		case 270:
			f.desc = bytes.TrimRight(v[:size], "\x00")
		case 281:
			for f.bits = 1; f.bits < 16 && 1<<f.bits-1 < int(ints()[0]); f.bits++ {
			}
		case 317:
			predictor = int(ints()[0])
		case 322:
			f.tw = int(ints()[0])
		case 323:
			f.th = int(ints()[0])
		case 324:
			offsets = ints()
		case 325:
			counts = ints()
		case 33550:
			s := reals(3)
			f.affine[1], f.affine[5] = s[0], -s[1]
		case 33922:
			p := reals(6)
			f.affine[0], f.affine[3] = p[3], p[4]
		case 34264:
			m := reals(16)
			f.affine = [6]float64{m[3], m[0], m[1], m[7], m[4], m[5]}
		}
	}
	const most = 1 << 15 // pixels a side: enough here, and keeps a broken file from taking all memory
	if depth != 16 || compression != 8 || predictor < 1 || predictor > 2 || f.w < 1 || f.h < 1 || f.w > most || f.h > most ||
		f.tw < 16 || f.th < 16 || f.tw > 4096 || f.th > 4096 {
		return nil, errBad
	}
	nt := ((f.w + f.tw - 1) / f.tw) * ((f.h + f.th - 1) / f.th)
	if len(offsets) != nt || len(counts) != nt {
		return nil, errBad
	}
	f.plain = predictor == 1
	f.tiles = make([][]byte, nt)
	for i := range f.tiles {
		if uint64(offsets[i])+uint64(counts[i]) > uint64(len(b)) {
			return nil, errBad
		}
		f.tiles[i] = b[offsets[i]:][:counts[i]]
	}
	return f, nil
}

// tile unpacks one tile into row after row of pixels.
func (f *file) tile(i int) ([]uint16, error) {
	z, err := zlib.NewReader(bytes.NewReader(f.tiles[i]))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	raw := make([]byte, f.tw*f.th*2)
	if _, err := io.ReadFull(z, raw); err != nil {
		return nil, err
	}
	out := make([]uint16, f.tw*f.th)
	for y := range f.th {
		var v uint16
		for x := range f.tw {
			j := y*f.tw + x
			d := uint16(raw[2*j]) | uint16(raw[2*j+1])<<8
			if v += d; f.plain {
				v = d
			}
			out[j] = v
		}
	}
	return out, nil
}

// crop unpacks the pixels of box, left, top, right, bottom, averaged over
// squares of step pixels.
func (f *file) crop(box [4]int, step int) ([]float32, int, int, error) {
	w, h := (box[2]-box[0])/step, (box[3]-box[1])/step
	nx := (f.w + f.tw - 1) / f.tw
	var need []int
	for ty := box[1] / f.th; ty*f.th < box[1]+h*step; ty++ {
		for tx := box[0] / f.tw; tx*f.tw < box[0]+w*step; tx++ {
			need = append(need, ty*nx+tx)
		}
	}
	sums := make([][]float32, len(need))
	// Each tile adds up its own part, so that tiles can be read side by side.
	type part struct{ x0, y0, w, h int }
	parts := make([]part, len(need))
	err := each(len(need), func(k int) error {
		t, err := f.tile(need[k])
		if err != nil {
			return err
		}
		left, top := need[k]%nx*f.tw, need[k]/nx*f.th
		x0, y0 := max(left, box[0]), max(top, box[1])
		x1, y1 := min(left+f.tw, box[0]+w*step), min(top+f.th, box[1]+h*step)
		p := part{(x0 - box[0]) / step, (y0 - box[1]) / step, 0, 0}
		p.w, p.h = (x1-1-box[0])/step-p.x0+1, (y1-1-box[1])/step-p.y0+1
		s := make([]float32, p.w*p.h)
		for y := y0; y < y1; y++ {
			row := t[(y-top)*f.tw+x0-left:][:x1-x0]
			o := s[((y-box[1])/step-p.y0)*p.w:][:p.w]
			c, left := 0, step-(x0-box[0])%step
			for _, v := range row {
				o[c] += float32(v)
				if left--; left == 0 {
					c, left = c+1, step
				}
			}
		}
		parts[k], sums[k] = p, s
		return nil
	})
	if err != nil {
		return nil, 0, 0, err
	}
	out := make([]float32, w*h)
	for k, p := range parts {
		for y := range p.h {
			for x := range p.w {
				out[(p.y0+y)*w+p.x0+x] += sums[k][y*p.w+x]
			}
		}
	}
	n := 1 / float32(step*step)
	for i := range out {
		out[i] *= n
	}
	return out, w, h, nil
}

// Preview makes a picture for people of an image, or of the part of it within
// box (left, top, right, bottom in pixels), at most maxPx a side. A crop smaller
// than that keeps its own pixels. Brightness runs from the darkest to the
// brightest percent or so of what is shown.
func Preview(data []byte, maxPx int, box *[4]int) (image.Image, error) {
	f, err := open(data)
	if err != nil {
		return nil, err
	}
	b := [4]int{0, 0, f.w, f.h}
	if box != nil {
		b = [4]int{max(0, box[0]), max(0, box[1]), min(f.w, box[2]), min(f.h, box[3])}
	}
	if b[2] <= b[0] || b[3] <= b[1] || maxPx < 1 {
		return nil, errors.New("geotiff: nothing of the image is in that box")
	}
	step := min((max(b[2]-b[0], b[3]-b[1])+maxPx-1)/maxPx, b[2]-b[0], b[3]-b[1])
	v, w, h, err := f.crop(b, step)
	if err != nil {
		return nil, err
	}
	// Radar images have a few very bright points: they need a curve that lifts
	// what is dark, and a lower top.
	low, high, gamma := 0.002, 0.998, 0.85
	if f.bits == 16 {
		low, high, gamma = 0.005, 0.992, 0.65
	}
	s := make([]float32, 0, 20000)
	for i := 0; i < len(v); i += len(v)/20000 + 1 {
		s = append(s, v[i])
	}
	slices.Sort(s)
	lo, hi := s[int(low*float64(len(s)-1))], s[int(high*float64(len(s)-1))]
	var curve [1024]uint8
	for i := range curve {
		curve[i] = uint8(255*math.Pow(float64(i)/1023, gamma) + 0.5)
	}
	g := image.NewGray(image.Rect(0, 0, w, h))
	k := 1023 / max(hi-lo, 8) // an even surface must not become all noise
	for i, x := range v {
		g.Pix[i] = curve[int(max(0, min(1023, (x-lo)*k)))]
	}
	return g, nil
}

// each runs f for 0..n-1 on a few goroutines and returns the first error.
func each(n int, f func(i int) error) error {
	var wg sync.WaitGroup
	next := make(chan int)
	errs := make(chan error, n)
	for range min(n, runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for i := range next {
				if err := f(i); err != nil {
					errs <- err
				}
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
	select {
	case err := <-errs:
		return err
	default:
		return nil
	}
}
