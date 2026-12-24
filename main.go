package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed ui.html
var page []byte

type Drive struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	Total int64  `json:"total"`
	Used  int64  `json:"used"`
}

type app struct {
	mu       sync.RWMutex
	scan     *Scan // finished scan being browsed
	running  *Scan
	took     float64
	windows  atomic.Int64
	lastSeen atomic.Int64
	autoScan string
}

type M map[string]any

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(400)
	json.NewEncoder(w).Encode(M{"error": msg})
}

type item struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Count  int64  `json:"count"`
	Mtime  int64  `json:"mtime"`
	Dir    bool   `json:"dir"`
	Denied bool   `json:"denied"`
	Keep   string `json:"keep"`
}

func (a *app) status(w http.ResponseWriter, r *http.Request) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	m := M{"scanning": false, "admin": isAdmin(), "auto": a.autoScan}
	if s := a.running; s != nil {
		m["scanning"], m["root"], m["used"] = true, s.rootPath, s.used
		m["files"], m["bytes"], m["current"] = s.files.Load(), s.bytes.Load(), s.current.Load()
	} else if s := a.scan; s != nil {
		m["root"], m["used"], m["total"], m["found"] = s.rootPath, s.used, s.total, s.root.size
		m["files"], m["denied"], m["took"] = s.root.count, s.denied.Load(), a.took
	}
	reply(w, m)
}

func (a *app) startScan(w http.ResponseWriter, r *http.Request) {
	var in struct{ Path string }
	json.NewDecoder(r.Body).Decode(&in)
	ok := false
	for _, d := range drives() {
		ok = ok || d.Path == in.Path
	}
	if !ok {
		fail(w, "That drive isn't available any more.")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.autoScan = ""
	if a.running != nil {
		fail(w, "A scan is already running.")
		return
	}
	total, free := diskSpace(in.Path)
	s := newScan(in.Path, total-free, total, stableIDs(in.Path))
	a.running, a.scan = s, nil
	go func() {
		s.run()
		a.mu.Lock()
		defer a.mu.Unlock()
		a.running = nil
		if !s.cancel.Load() {
			for i := range s.seen {
				s.seen[i].m = nil
			}
			a.scan, a.took = s, time.Since(s.started).Seconds()
		}
	}()
	reply(w, M{"ok": true})
}

// browse runs f with a finished scan, holding the read lock.
func (a *app) browse(f func(http.ResponseWriter, *http.Request, *Scan)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		defer a.mu.RUnlock()
		if a.scan == nil {
			fail(w, "Scan a drive first.")
			return
		}
		f(w, r, a.scan)
	}
}

func (s *Scan) keep(path string) string {
	segs, _ := s.segments(path)
	return protected(segs)
}

func dirView(w http.ResponseWriter, r *http.Request, s *Scan) {
	path := r.URL.Query().Get("path")
	d, file, ok := s.find(path)
	if !ok || file >= 0 {
		fail(w, "That folder isn't in the scan any more.")
		return
	}
	base := d.path(s.rootPath)
	items := make([]item, 0, len(d.dirs)+len(d.files))
	for _, c := range d.dirs {
		items = append(items, item{Name: c.name, Size: c.size, Count: c.count, Mtime: c.mtime, Dir: true, Denied: c.denied})
	}
	for _, f := range d.files {
		items = append(items, item{Name: f.name, Size: f.size, Mtime: f.mtime})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Size > items[j].Size })
	var restN, restSize int64
	if len(items) > topMax {
		for _, x := range items[topMax:] {
			restN++
			restSize += x.Size
		}
		items = items[:topMax]
	}
	for i := range items {
		items[i].Path = join(base, items[i].Name)
		items[i].Keep = s.keep(items[i].Path)
	}
	segs, _ := s.segments(base)
	reply(w, M{"path": base, "root": s.rootPath, "segs": segs, "size": d.size, "count": d.count, "denied": d.denied,
		"items": items, "restCount": restN, "restSize": restSize})
}

func topView(w http.ResponseWriter, r *http.Request, s *Scan) {
	q := r.URL.Query()
	var before int64
	if m, _ := strconv.Atoi(q.Get("months")); m > 0 {
		before = time.Now().AddDate(0, -m, 0).Unix()
	}
	hits, kinds, sum, n := s.topFiles(q.Get("kind"), q.Get("q"), before)
	items := make([]item, len(hits))
	for i, h := range hits {
		p := join(h.dir.path(s.rootPath), h.f.name)
		items[i] = item{Name: h.f.name, Path: p, Size: h.f.size, Mtime: h.f.mtime, Keep: s.keep(p)}
	}
	reply(w, M{"items": items, "kinds": kinds, "size": sum, "count": n})
}

func (a *app) recycle(w http.ResponseWriter, r *http.Request) {
	var in struct{ Path string }
	json.NewDecoder(r.Body).Decode(&in)
	a.mu.RLock()
	s := a.scan
	ok := false
	why := ""
	if s != nil {
		_, _, ok = s.find(in.Path)
		why = s.keep(in.Path)
	}
	a.mu.RUnlock()
	if !ok {
		fail(w, "That item isn't in the scan any more.")
		return
	}
	if why != "" {
		fail(w, why)
		return
	}
	if err := recycle(in.Path); err != nil {
		fail(w, err.Error())
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var size int64
	if d, f, ok := s.find(in.Path); ok {
		size = s.remove(d, f)
	}
	reply(w, M{"size": size})
}

func (a *app) alive(w http.ResponseWriter, r *http.Request) {
	a.windows.Add(1)
	defer func() { a.lastSeen.Store(time.Now().Unix()); a.windows.Add(-1) }()
	fl, _ := w.(http.Flusher)
	for {
		if _, err := w.Write([]byte(".")); err != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *app) routes(token, host string) http.Handler {
	api := http.NewServeMux()
	get := func(p string, h http.HandlerFunc) { api.HandleFunc(p, h) }
	post := func(p string, h http.HandlerFunc) {
		api.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" {
				w.WriteHeader(405)
				return
			}
			h(w, r)
		})
	}
	get("/api/alive", a.alive)
	get("/api/drives", func(w http.ResponseWriter, r *http.Request) { reply(w, drives()) })
	get("/api/status", a.status)
	get("/api/dir", a.browse(dirView))
	get("/api/top", a.browse(topView))
	get("/api/spots", a.browse(func(w http.ResponseWriter, r *http.Request, s *Scan) { reply(w, s.spots()) }))
	post("/api/scan", a.startScan)
	post("/api/cancel", func(w http.ResponseWriter, r *http.Request) {
		a.mu.RLock()
		if a.running != nil {
			a.running.cancel.Store(true)
		}
		a.mu.RUnlock()
		reply(w, M{"ok": true})
	})
	post("/api/reveal", a.browse(func(w http.ResponseWriter, r *http.Request, s *Scan) {
		var in struct{ Path string }
		json.NewDecoder(r.Body).Decode(&in)
		if _, _, ok := s.find(in.Path); !ok {
			fail(w, "That item isn't in the scan any more.")
			return
		}
		if err := reveal(in.Path); err != nil {
			fail(w, err.Error())
			return
		}
		reply(w, M{"ok": true})
	}))
	post("/api/recycle", a.recycle)
	post("/api/bin", func(w http.ResponseWriter, r *http.Request) { openBin(); reply(w, M{"ok": true}) })
	post("/api/elevate", func(w http.ResponseWriter, r *http.Request) {
		arg := ""
		a.mu.RLock()
		if a.scan != nil {
			arg = "--scan=" + a.scan.rootPath[:1]
		}
		a.mu.RUnlock()
		if err := elevate(arg); err != nil {
			fail(w, err.Error())
			return
		}
		reply(w, M{"ok": true})
		go func() { time.Sleep(2 * time.Second); os.Exit(0) }()
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != host { // other sites can't reach the app by pointing a name at this PC
			w.WriteHeader(403)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(token)) != 1 {
				w.WriteHeader(403)
				return
			}
			api.ServeHTTP(w, r)
			return
		}
		if r.URL.Path != "/" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; frame-ancestors 'none'")
		w.Write(page)
	})
}

func main() {
	a := &app{}
	for _, v := range os.Args[1:] {
		if strings.HasPrefix(v, "--scan=") && len(v) == 8 {
			a.autoScan = v[7:] + ":" + sep
		}
	}
	if isAdmin() {
		enableBackup()
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		fatal("Couldn't start: " + err.Error())
	}
	token := hex.EncodeToString(b)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fatal("Couldn't start: " + err.Error())
	}
	host := ln.Addr().String()
	a.lastSeen.Store(time.Now().Unix() + 60) // time for the first window to open
	go func() {
		if err := http.Serve(ln, a.routes(token, host)); err != nil {
			fatal("The app stopped: " + err.Error())
		}
	}()
	u := url.URL{Scheme: "http", Host: host, Path: "/", Fragment: token}
	if err := openWindow(u.String()); err != nil {
		fatal("Couldn't open a window: " + err.Error())
	}
	// Quit shortly after the last window is closed.
	for {
		time.Sleep(2 * time.Second)
		if a.windows.Load() == 0 && time.Now().Unix()-a.lastSeen.Load() > 15 {
			return
		}
	}
}
