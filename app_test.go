package main

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func rec(name string, attr, tag uint32, alloc, id uint64, last bool) []byte {
	u := utf16.Encode([]rune(name))
	n := (104 + 2*len(u) + 7) &^ 7
	b := make([]byte, n)
	le := binary.LittleEndian
	if !last {
		le.PutUint32(b, uint32(n))
	}
	le.PutUint64(b[24:], (1700000000+11644473600)*10000000)
	le.PutUint64(b[40:], 999)
	le.PutUint64(b[48:], alloc)
	le.PutUint32(b[56:], attr)
	le.PutUint32(b[60:], uint32(2*len(u)))
	le.PutUint32(b[64:], tag)
	le.PutUint64(b[96:], id)
	for i, c := range u {
		le.PutUint16(b[104+2*i:], c)
	}
	return b
}

func TestParse(t *testing.T) {
	var b []byte
	b = append(b, rec(".", 0x10, 0, 0, 1, false)...)
	b = append(b, rec("vidéo.mp4", 0x20, 0, 4096, 7, false)...)
	b = append(b, rec("junction", 0x410, 0xA0000003, 0, 8, false)...)
	b = append(b, rec("OneDrive", 0x410, 0x9000001A, 0, 9, true)...)
	b = append(b, make([]byte, 500)...)
	o := parseIDBothDir(b, nil)
	if len(o) != 3 || o[0].name != "vidéo.mp4" || o[0].size != 4096 || o[0].id != 7 || o[0].mtime != 1700000000 || !o[1].link || o[2].link || !o[2].dir {
		t.Fatalf("%+v", o)
	}
}

func TestProtected(t *testing.T) {
	for _, p := range [][]string{{}, {"Windows"}, {"WINDOWS", "System32", "x.dll"}, {"windows. "}, {"Program Files", "A"}, {"Users"}, {"Users", "me"},
		{"Users", "me", "AppData"}, {"Users", "me", "AppData", "Local"}, {"Users", "me", "NTUSER.DAT"}, {"pagefile.sys"}, {"ProgramData", "Microsoft", "x", "y"}, {"Users", "me", "AppData", "Local", "Microsoft", "Windows"}} {
		if protected(p) == "" {
			t.Errorf("should block %q", p)
		}
	}
	for _, p := range [][]string{{"Users", "me", "Downloads", "a.iso"}, {"Games", "x"}, {"Users", "me", "AppData", "Local", "Temp", "x"}, {"Windows10.iso"}} {
		if m := protected(p); m != "" {
			t.Errorf("should allow %q: %s", p, m)
		}
	}
}

func TestDedupeAndRemove(t *testing.T) {
	s := newScan("/", 0, 0, true)
	if !s.firstSeen(5) || s.firstSeen(5) || !s.firstSeen(6) {
		t.Fatal("dedupe")
	}
	r := &Dir{}
	a := &Dir{name: "a", parent: r, files: []File{{"x", 10, 0}, {"y", 5, 0}}}
	r.dirs = []*Dir{a}
	s.root = r
	total(r)
	d, f, ok := s.find("/a/x")
	if !ok || s.remove(d, f) != 10 || r.size != 5 || r.count != 1 {
		t.Fatal("remove file")
	}
	d, f, _ = s.find("/a")
	s.remove(d, f)
	if r.size != 0 || len(r.dirs) != 0 {
		t.Fatal("remove dir")
	}
}
