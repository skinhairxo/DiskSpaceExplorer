package main

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const sep = string(filepath.Separator)

// entry is one item in a directory listing, as reported by the file system.
type entry struct {
	name  string
	size  int64 // space taken on disk
	mtime int64 // unix seconds
	id    uint64
	dir   bool
	link  bool // junction or symlink: never followed, or it would count twice
}

type File struct {
	name  string
	size  int64
	mtime int64
}

type Dir struct {
	name   string
	parent *Dir
	dirs   []*Dir
	files  []File
	size   int64
	count  int64
	mtime  int64
	denied bool
}

func (d *Dir) path(root string) string {
	if d.parent == nil {
		return root
	}
	var parts []string
	for x := d; x.parent != nil; x = x.parent {
		parts = append(parts, x.name)
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return join(root, strings.Join(parts, sep))
}

func join(a, b string) string {
	if strings.HasSuffix(a, sep) {
		return a + b
	}
	return a + sep + b
}

const shards = 64

type Scan struct {
	rootPath string
	root     *Dir
	used     int64
	total    int64
	started  time.Time

	files, bytes, denied atomic.Int64
	current              atomic.Value
	cancel               atomic.Bool

	dedupe bool
	seen   [shards]struct {
		sync.Mutex
		m map[uint64]struct{}
	}
	sem chan struct{}
	wg  sync.WaitGroup
}

func newScan(root string, used, total int64, dedupe bool) *Scan {
	n := runtime.NumCPU() * 2
	if n > 16 {
		n = 16
	}
	s := &Scan{rootPath: root, used: used, total: total, started: time.Now(), dedupe: dedupe, sem: make(chan struct{}, n)}
	for i := range s.seen {
		s.seen[i].m = map[uint64]struct{}{}
	}
	s.current.Store(root)
	return s
}

func (s *Scan) run() {
	s.root = &Dir{name: s.rootPath}
	s.walk(s.root, s.rootPath)
	s.wg.Wait()
	total(s.root)
}

// firstSeen is false when the same file was already counted under another name.
// Windows' own folder relies heavily on such hard links.
func (s *Scan) firstSeen(id uint64) bool {
	if !s.dedupe || id == 0 {
		return true
	}
	sh := &s.seen[(id^(id>>17))%shards]
	sh.Lock()
	defer sh.Unlock()
	if _, ok := sh.m[id]; ok {
		return false
	}
	sh.m[id] = struct{}{}
	return true
}

func (s *Scan) walk(d *Dir, path string) {
	if s.cancel.Load() {
		return
	}
	s.current.Store(path)
	list, err := listDir(path)
	if err != nil {
		d.denied = true
		s.denied.Add(1)
	}
	var bytes int64
	for _, e := range list {
		if e.link {
			continue
		}
		if e.dir {
			d.dirs = append(d.dirs, &Dir{name: e.name, parent: d, mtime: e.mtime})
			continue
		}
		size := e.size
		if !s.firstSeen(e.id) {
			size = 0
		}
		d.files = append(d.files, File{e.name, size, e.mtime})
		bytes += size
	}
	s.files.Add(int64(len(d.files)))
	s.bytes.Add(bytes)
	for _, c := range d.dirs {
		p := join(path, c.name)
		select {
		case s.sem <- struct{}{}:
			s.wg.Add(1)
			go func(c *Dir) {
				defer func() { <-s.sem; s.wg.Done() }()
				s.walk(c, p)
			}(c)
		default:
			s.walk(c, p)
		}
	}
}

func total(d *Dir) {
	d.size, d.count = 0, int64(len(d.files))
	for _, f := range d.files {
		d.size += f.size
	}
	for _, c := range d.dirs {
		total(c)
		d.size += c.size
		d.count += c.count
	}
}

func (s *Scan) segments(path string) ([]string, bool) {
	if len(path) < len(s.rootPath) || !strings.EqualFold(path[:len(s.rootPath)], s.rootPath) {
		return nil, false
	}
	rel := path[len(s.rootPath):]
	if rel != "" && !strings.HasSuffix(s.rootPath, sep) && !strings.HasPrefix(rel, sep) {
		return nil, false
	}
	rel = strings.Trim(rel, sep)
	if rel == "" {
		return nil, true
	}
	return strings.Split(rel, sep), true
}

// find resolves a path against the scanned tree only. file is -1 for a folder.
func (s *Scan) find(path string) (d *Dir, file int, ok bool) {
	segs, ok := s.segments(path)
	if !ok {
		return nil, -1, false
	}
	d = s.root
next:
	for i, seg := range segs {
		for _, c := range d.dirs {
			if c.name == seg {
				d = c
				continue next
			}
		}
		if i == len(segs)-1 {
			for j := range d.files {
				if d.files[j].name == seg {
					return d, j, true
				}
			}
		}
		return nil, -1, false
	}
	return d, -1, true
}

func (s *Scan) remove(d *Dir, file int) int64 {
	var size, count int64
	p := d
	if file >= 0 {
		size, count = d.files[file].size, 1
		d.files = append(d.files[:file], d.files[file+1:]...)
	} else {
		size, count, p = d.size, d.count, d.parent
		for i, c := range p.dirs {
			if c == d {
				p.dirs = append(p.dirs[:i], p.dirs[i+1:]...)
				break
			}
		}
	}
	for ; p != nil; p = p.parent {
		p.size -= size
		p.count -= count
	}
	return size
}

// ---------- kinds ----------

var kindExt = map[string]string{
	"Videos":              "mp4 mkv avi mov wmv webm m4v mpg mpeg ts m2ts flv vob insv braw mxf",
	"Photos":              "jpg jpeg png heic gif bmp tif tiff raw cr2 cr3 nef arw dng psd psb webp raf",
	"Music and audio":     "mp3 wav flac m4a aac ogg wma aiff aif opus",
	"Archives":            "zip rar 7z tar gz bz2 xz zst cab tgz",
	"Installers":          "msi msix msixbundle appx appxbundle iso img wim esd",
	"Virtual disks":       "vhd vhdx vdi vmdk qcow2 avhdx vmem hdd",
	"Documents":           "pdf doc docx xls xlsx ppt pptx txt csv epub odt pst ost",
	"Game data":           "pak pck vpk ucas utoc bsa ba2 forge rpf wad bundle assets ress big cas archive bnk wem gcf bdt streamed",
	"Programs and system": "exe dll sys pdb lib msp mui winmd so node cat manifest",
	"Backups and dumps":   "bak dmp tib tibx vbk mrimg old gho log etl",
}
var extKind = func() map[string]string {
	m := map[string]string{}
	for k, v := range kindExt {
		for _, e := range strings.Fields(v) {
			m[e] = k
		}
	}
	return m
}()

func kindOf(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i >= 0 {
		if k, ok := extKind[strings.ToLower(name[i+1:])]; ok {
			return k
		}
	}
	return "Other"
}

type hit struct {
	dir *Dir
	f   File
}
type KindTotal struct {
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	N    int64  `json:"count"`
}

const topMax = 500

// topFiles returns the largest matching files, plus totals per kind for all files.
func (s *Scan) topFiles(kind, query string, before int64) ([]hit, []KindTotal, int64, int64) {
	query = strings.ToLower(query)
	totals := map[string]*KindTotal{}
	var hits []hit
	var sum, n, floor int64
	var rec func(d *Dir)
	trim := func() {
		sort.Slice(hits, func(i, j int) bool { return hits[i].f.size > hits[j].f.size })
		if len(hits) > topMax {
			hits = hits[:topMax]
			floor = hits[topMax-1].f.size
		}
	}
	rec = func(d *Dir) {
		for _, f := range d.files {
			if before > 0 && f.mtime > before {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(f.name), query) {
				continue
			}
			k := kindOf(f.name)
			t := totals[k]
			if t == nil {
				t = &KindTotal{Kind: k}
				totals[k] = t
			}
			t.Size += f.size
			t.N++
			if kind != "" && k != kind {
				continue
			}
			sum += f.size
			n++
			if f.size > floor {
				hits = append(hits, hit{d, f})
				if len(hits) >= topMax*8 {
					trim()
				}
			}
		}
		for _, c := range d.dirs {
			rec(c)
		}
	}
	rec(s.root)
	trim()
	out := []KindTotal{}
	for _, t := range totals {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return hits, out, sum, n
}
