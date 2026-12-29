package feed

import (
	"encoding/binary"
	"errors"
)

// Description returns the text of a TIFF's ImageDescription tag (270).
func Description(b []byte) ([]byte, error) {
	bad := errors.New("not a TIFF with a description")
	if len(b) < 8 {
		return nil, bad
	}
	var o binary.ByteOrder = binary.LittleEndian
	if string(b[:2]) == "MM" {
		o = binary.BigEndian
	}
	at := int(o.Uint32(b[4:]))
	if o.Uint16(b[2:]) != 42 || at+2 > len(b) || at < 8 {
		return nil, bad
	}
	n := int(o.Uint16(b[at:]))
	for i := range n {
		e := at + 2 + 12*i
		if e+12 > len(b) {
			return nil, bad
		}
		if o.Uint16(b[e:]) == 270 {
			size, off := int(o.Uint32(b[e+4:])), int(o.Uint32(b[e+8:]))
			if size <= 4 || off < 0 || off+size > len(b) {
				return nil, bad
			}
			return b[off : off+size-1], nil // without the closing zero
		}
	}
	return nil, bad
}
