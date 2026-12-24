//go:build !windows

package main

import (
	"fmt"
	"os"
	"strconv"
)

// Development stand-ins so the app can be exercised away from Windows.
func listDir(path string) ([]entry, error) {
	list, err := os.ReadDir(path)
	var out []entry
	for _, d := range list {
		fi, e := d.Info()
		if e != nil {
			continue
		}
		out = append(out, entry{name: d.Name(), size: fi.Size(), mtime: fi.ModTime().Unix(), dir: d.IsDir(), link: fi.Mode()&os.ModeSymlink != 0})
	}
	return out, err
}
func diskSpace(string) (int64, int64) {
	u, _ := strconv.ParseInt(os.Getenv("DSE_USED"), 10, 64)
	return 1000 << 30, 1000<<30 - u
}
func drives() []Drive {
	r := os.Getenv("DSE_ROOT")
	t, f := diskSpace(r)
	return []Drive{{r, "Local disk", t, t - f}}
}
func stableIDs(string) bool       { return false }
func isAdmin() bool               { return false }
func enableBackup()               {}
func elevate(string) error        { return fmt.Errorf("not available") }
func reveal(string) error         { return nil }
func openBin() error              { return nil }
func recycle(p string) error      { return os.RemoveAll(p) }
func openWindow(url string) error { fmt.Println(url); return nil }
func fatal(m string)              { fmt.Println(m); os.Exit(1) }
