package raster

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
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
// nearly always best, so this writes the rows as they are: about three times
// faster, which matters more than anything else for keeping up with a drag.
func (c *Canvas) PNG() []byte {
	kind, bpp := byte(2), 3 // RGB
	for i := 3; i < len(c.Pix); i += 4 {
		if c.Pix[i] != 255 {
			kind, bpp = 6, 4 // RGBA
			break
		}
	}
	var out bytes.Buffer
	out.Grow(c.W * c.H / 3)
	out.WriteString("\x89PNG\r\n\x1a\n")
	head := make([]byte, 13)
	binary.BigEndian.PutUint32(head, uint32(c.W))
	binary.BigEndian.PutUint32(head[4:], uint32(c.H))
	head[8], head[9] = 8, kind
	chunk(&out, "IHDR", func() { out.Write(head) })
	chunk(&out, "IDAT", func() {
		z := deflaters.Get().(*zlib.Writer)
		defer deflaters.Put(z)
		z.Reset(&out)
		row := make([]byte, 1+c.W*bpp)
		for y := 0; y < c.H; y++ {
			src, dst := c.Pix[y*c.W*4:(y+1)*c.W*4], row[1:]
			if bpp == 3 {
				for i, k := 0, 0; i < len(src); i, k = i+4, k+3 {
					dst[k], dst[k+1], dst[k+2] = src[i], src[i+1], src[i+2]
				}
			} else {
				straight(dst, src)
			}
			z.Write(row) // a bytes.Buffer cannot fail
		}
		z.Close()
	})
	chunk(&out, "IEND", func() {})
	return out.Bytes()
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
