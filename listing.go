package main

import (
	"encoding/binary"
	"unicode/utf16"
)

const (
	attrDirectory = 0x10
	attrReparse   = 0x400
	// Reparse tags with this bit point somewhere else (junctions, symlinks).
	// OneDrive folders are reparse points without it, and must be followed.
	tagNameSurrogate = 0x20000000
)

// parseIDBothDir decodes a buffer of FILE_ID_BOTH_DIR_INFO records.
func parseIDBothDir(b []byte, out []entry) []entry {
	le := binary.LittleEndian
	for len(b) >= 104 {
		next := le.Uint32(b)
		attr := le.Uint32(b[56:])
		nameLen := int(le.Uint32(b[60:]))
		if 104+nameLen > len(b) {
			break
		}
		u := make([]uint16, nameLen/2)
		for i := range u {
			u[i] = le.Uint16(b[104+2*i:])
		}
		name := string(utf16.Decode(u))
		if name != "." && name != ".." {
			e := entry{
				name:  name,
				size:  int64(le.Uint64(b[48:])),
				mtime: int64(le.Uint64(b[24:]))/10000000 - 11644473600,
				id:    le.Uint64(b[96:]),
				dir:   attr&attrDirectory != 0,
			}
			if attr&attrReparse != 0 && le.Uint32(b[64:])&tagNameSurrogate != 0 {
				e.link = true
			}
			out = append(out, e)
		}
		if next == 0 || int(next) > len(b) {
			break
		}
		b = b[next:]
	}
	return out
}
