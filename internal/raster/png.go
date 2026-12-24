package raster

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"slices"
	"sync"

	"github.com/klauspost/compress/zlib"
)

// deflaters are kept because each one holds large tables.
var deflaters = sync.Pool{New: func() any {
	w, _ := zlib.NewWriterLevel(io.Discard, zlib.BestSpeed)
	return w
}}

// PNG encodes the canvas. The canvas must not be drawn on afterwards.
//
// The standard encoder tries five filters on every row to find the smallest.
// Pictures here are marks on an even background, for which no filter at all is
// nearly always best, so this writes the rows as they are, which is several
// times faster. That matters more than anything else for keeping up with a drag.
//
// If small is set, the picture is cut to 256 colours. Marks drawn in a few
// colours at a few opacities lose nothing the eye can see, and the file is a
// quarter of the size. A picture that has no more than that is always stored
// with a palette, exactly.
func (c *Canvas) PNG(small bool) []byte {
	if index, palette := c.palette(small); index != nil {
		var rgb, alpha []byte
		for _, p := range palette {
			var q [4]byte
			straight(q[:], p[:])
			rgb, alpha = append(rgb, q[:3]...), append(alpha, q[3])
		}
		return encode(c.PW, c.PH, 3, 1, func(dst []byte, y int) { copy(dst, index[y*c.PW:(y+1)*c.PW]) }, rgb, alpha)
	}
	for i := 3; i < len(c.Pix); i += 4 {
		if c.Pix[i] != 255 {
			return encode(c.PW, c.PH, 6, 4, func(dst []byte, y int) { straight(dst, c.Pix[y*c.PW*4:(y+1)*c.PW*4]) }, nil, nil)
		}
	}
	return encode(c.PW, c.PH, 2, 3, func(dst []byte, y int) {
		src := c.Pix[y*c.PW*4 : (y+1)*c.PW*4]
		for i, k := 0, 0; i < len(src); i, k = i+4, k+3 {
			dst[k], dst[k+1], dst[k+2] = src[i], src[i+1], src[i+2]
		}
	}, nil, nil)
}

func encode(w, h int, kind byte, bpp int, row func(dst []byte, y int), rgb, alpha []byte) []byte {
	var out bytes.Buffer
	out.Grow(w * h * bpp / 8)
	out.WriteString("\x89PNG\r\n\x1a\n")
	head := make([]byte, 13)
	binary.BigEndian.PutUint32(head, uint32(w))
	binary.BigEndian.PutUint32(head[4:], uint32(h))
	head[8], head[9] = 8, kind
	chunk(&out, "IHDR", func() { out.Write(head) })
	if rgb != nil {
		chunk(&out, "PLTE", func() { out.Write(rgb) })
		chunk(&out, "tRNS", func() { out.Write(alpha) })
	}
	chunk(&out, "IDAT", func() {
		z := deflaters.Get().(*zlib.Writer)
		defer deflaters.Put(z)
		z.Reset(&out)
		line := make([]byte, 1+w*bpp)
		for y := 0; y < h; y++ {
			row(line[1:], y)
			z.Write(line) // a bytes.Buffer cannot fail
		}
		z.Close()
	})
	chunk(&out, "IEND", func() {})
	return bytes.Clone(out.Bytes()) // pictures are kept, and the buffer has room to spare
}

// bins groups colours by the top five bits of each channel.
type bins struct {
	of   []uint16 // bin of each group, plus one
	used []uint32
}

var binPool = sync.Pool{New: func() any { return &bins{of: make([]uint16, 1<<20)} }}

// palette reduces the canvas to at most 256 premultiplied colours. It returns
// nil if there are more and lossy is not allowed.
func (c *Canvas) palette(lossy bool) (index []byte, palette [][4]byte) {
	pix := c.Pix
	at := func(i int) uint32 { return binary.LittleEndian.Uint32(pix[i:]) }

	// An exact palette first. Runs of one colour make this quick.
	exact := map[uint32]byte{}
	index = make([]byte, c.PW*c.PH)
	last, code, whole := uint32(0), byte(0), true
	exact[0], palette = 0, [][4]byte{{}}
	for i := 0; i < len(pix); i += 4 {
		if p := at(i); p != last {
			k, ok := exact[p]
			if !ok {
				if len(palette) == 256 {
					whole = false
					break
				}
				k = byte(len(palette))
				exact[p] = k
				palette = append(palette, [4]byte(pix[i:i+4]))
			}
			last, code = p, k
		}
		index[i/4] = code
	}
	if whole {
		return index, palette
	}
	if !lossy {
		return nil, nil
	}

	b := binPool.Get().(*bins)
	defer func() {
		for _, g := range b.used {
			b.of[g] = 0
		}
		b.used = b.used[:0]
		binPool.Put(b)
	}()
	group := func(p uint32) uint32 { return p>>3&31 | p>>11&31<<5 | p>>19&31<<10 | p>>27<<15 }
	type bin struct {
		n   uint32
		sum [4]uint32
		to  byte
	}
	var all []bin
	for i := 0; i < len(pix); i += 4 {
		p := at(i)
		if p == 0 {
			continue
		}
		g := group(p)
		k := b.of[g]
		if k == 0 {
			if len(all) == 65535 {
				return nil, nil // a photograph, not a map
			}
			all = append(all, bin{})
			b.used = append(b.used, g)
			k = uint16(len(all))
			b.of[g] = k
		}
		q := &all[k-1]
		q.n++
		for j := range q.sum {
			q.sum[j] += uint32(pix[i+j])
		}
	}
	order := make([]int, len(all))
	mean := make([][4]byte, len(all))
	for i := range all {
		order[i] = i
		for j, v := range all[i].sum {
			mean[i][j] = byte((v + all[i].n/2) / all[i].n)
		}
	}
	slices.SortFunc(order, func(x, y int) int { return int(all[y].n) - int(all[x].n) })
	palette = [][4]byte{{}}
	// nearest returns the closest palette entry and its squared distance.
	nearest := func(c [4]byte) (to byte, best int) {
		best = 1 << 30
		for k := range palette {
			p := &palette[k]
			r, g, b, a := int(p[0])-int(c[0]), int(p[1])-int(c[1]), int(p[2])-int(c[2]), int(p[3])-int(c[3])
			if d := r*r + g*g + b*b + a*a; d < best {
				best, to = d, byte(k)
			}
		}
		return
	}
	// The commonest colours cover wide areas, where a small error would show.
	for _, i := range order[:min(96, len(order))] {
		palette = append(palette, mean[i])
	}
	// Then take colours far from all taken so far, so that rare ones get their
	// share, and fill up with closer ones.
	for _, gap := range []int{40, 28, 20, 14, 9, 0} {
		for _, i := range order {
			if len(palette) == 256 {
				break
			}
			if _, d := nearest(mean[i]); d > gap*gap {
				palette = append(palette, mean[i])
			}
		}
	}
	for i := range all {
		all[i].to, _ = nearest(mean[i])
	}
	for i := 0; i < len(pix); i += 4 {
		if p := at(i); p == 0 {
			index[i/4] = 0
		} else {
			index[i/4] = all[b.of[group(p)]-1].to
		}
	}
	return index, palette
}

// straight converts premultiplied pixels to the plain ones PNG stores.
func straight(dst, src []byte) {
	for i := 0; i+3 < len(src); i += 4 {
		switch a := uint32(src[i+3]); a {
		case 0:
			dst[i], dst[i+1], dst[i+2], dst[i+3] = 0, 0, 0, 0
		case 255:
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i], src[i+1], src[i+2], 255
		default:
			for k := i; k < i+3; k++ {
				dst[k] = uint8(min(255, (uint32(src[k])*255+a/2)/a))
			}
			dst[i+3] = src[i+3]
		}
	}
}

func chunk(out *bytes.Buffer, name string, body func()) {
	at := out.Len()
	out.Write(make([]byte, 4))
	out.WriteString(name)
	body()
	b := out.Bytes()[at:]
	binary.BigEndian.PutUint32(b, uint32(len(b)-8))
	var sum [4]byte
	binary.BigEndian.PutUint32(sum[:], crc32.ChecksumIEEE(b[4:]))
	out.Write(sum[:])
}
