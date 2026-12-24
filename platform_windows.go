package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")

	pGetFileInfoEx   = kernel32.NewProc("GetFileInformationByHandleEx")
	pLogicalDrives   = kernel32.NewProc("GetLogicalDrives")
	pDriveType       = kernel32.NewProc("GetDriveTypeW")
	pDiskFree        = kernel32.NewProc("GetDiskFreeSpaceExW")
	pVolumeInfo      = kernel32.NewProc("GetVolumeInformationW")
	pShellExecute    = shell32.NewProc("ShellExecuteW")
	pFileOperation   = shell32.NewProc("SHFileOperationW")
	pIsAdmin         = shell32.NewProc("IsUserAnAdmin")
	pLookupPrivilege = advapi32.NewProc("LookupPrivilegeValueW")
	pAdjustToken     = advapi32.NewProc("AdjustTokenPrivileges")
	pCoInit          = ole32.NewProc("CoInitializeEx")
	pCoUninit        = ole32.NewProc("CoUninitialize")
	pMessageBox      = user32.NewProc("MessageBoxW")
)

func wstr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

// ptr keeps every string it converts reachable, so the garbage collector can't
// free one while Windows is still reading it. Only a handful are ever used.
func ptr(s string) uintptr {
	v, ok := kept.Load(s)
	if !ok {
		v, _ = kept.LoadOrStore(s, wstr(s))
	}
	return uintptr(unsafe.Pointer(v.(*uint16)))
}

var kept sync.Map

func listDir(path string) ([]entry, error) {
	const fileListDirectory = 1
	h, err := syscall.CreateFile(wstr(`\\?\`+path), fileListDirectory,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(h)
	raw := make([]uint64, 64*1024/8) // uint64 keeps the buffer 8-byte aligned
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&raw[0])), len(raw)*8)
	var out []entry
	for first := true; ; first = false {
		const fileIdBothDirectoryInfo = 10
		r, _, e := pGetFileInfoEx.Call(uintptr(h), fileIdBothDirectoryInfo, uintptr(unsafe.Pointer(&raw[0])), uintptr(len(buf)))
		if r == 0 {
			if e == syscall.ERROR_NO_MORE_FILES || e == syscall.ERROR_FILE_NOT_FOUND {
				return out, nil
			}
			if first {
				return listDirPlain(path) // file systems without file IDs
			}
			return out, e
		}
		out = parseIDBothDir(buf, out)
	}
}

func listDirPlain(path string) ([]entry, error) {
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

func diskSpace(root string) (total, free int64) {
	var avail, t, f uint64
	pDiskFree.Call(ptr(root), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&t)), uintptr(unsafe.Pointer(&f)))
	return int64(t), int64(f)
}

func drives() []Drive {
	out := []Drive{}
	mask, _, _ := pLogicalDrives.Call()
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		t, _, _ := pDriveType.Call(ptr(root))
		if t != 2 && t != 3 { // removable, fixed
			continue
		}
		total, free := diskSpace(root)
		if total == 0 {
			continue
		}
		label, _ := volume(root)
		if label == "" {
			label = "Local disk"
			if t == 2 {
				label = "Removable drive"
			}
		}
		out = append(out, Drive{Path: root, Label: label, Total: total, Used: total - free})
	}
	return out
}

func volume(root string) (label, fs string) {
	var l, f [261]uint16
	pVolumeInfo.Call(ptr(root), uintptr(unsafe.Pointer(&l[0])), 261, 0, 0, 0, uintptr(unsafe.Pointer(&f[0])), 261)
	return syscall.UTF16ToString(l[:]), syscall.UTF16ToString(f[:])
}

func stableIDs(root string) bool { _, fs := volume(root); return fs == "NTFS" }

func isAdmin() bool { r, _, _ := pIsAdmin.Call(); return r != 0 }

// enableBackup lets an administrator's scan read folders whose permissions
// exclude administrators, such as other accounts and restore points.
func enableBackup() {
	proc, err := syscall.GetCurrentProcess()
	if err != nil {
		return
	}
	var tok syscall.Token
	if syscall.OpenProcessToken(proc, syscall.TOKEN_ADJUST_PRIVILEGES|syscall.TOKEN_QUERY, &tok) != nil {
		return
	}
	defer tok.Close()
	tp := struct {
		count, luidLow, luidHigh, attr uint32
	}{count: 1, attr: 2}
	if r, _, _ := pLookupPrivilege.Call(0, ptr("SeBackupPrivilege"), uintptr(unsafe.Pointer(&tp.luidLow))); r != 0 {
		pAdjustToken.Call(uintptr(tok), 0, uintptr(unsafe.Pointer(&tp)), 0, 0, 0)
	}
}

func elevate(args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	r, _, _ := pShellExecute.Call(0, ptr("runas"), ptr(exe), ptr(args), 0, 1)
	if r <= 32 {
		return errors.New("Windows didn't restart the app as administrator. You may have chosen No.")
	}
	return nil
}

func reveal(path string) error {
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	return cmd.Start()
}

func openBin() error { return exec.Command("explorer.exe", "shell:RecycleBinFolder").Start() }

func recycle(path string) error {
	if len(syscall.StringToUTF16(path)) > 259 {
		return errors.New("The path is too long for the Recycle Bin. Use Show in Explorer and delete it there.")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, _ := pCoInit.Call(0, 2); int32(r) >= 0 {
		defer pCoUninit.Call()
	}
	from := append(syscall.StringToUTF16(path), 0) // list ends with a second NUL
	op := struct {
		hwnd    uintptr
		fn      uint32
		from    *uint16
		to      *uint16
		flags   uint16
		aborted int32
		names   uintptr
		title   *uint16
	}{fn: 3, from: &from[0],
		// allow undo, skip the routine prompt, but still warn before anything
		// that doesn't fit in the Recycle Bin is deleted for good
		flags: 0x40 | 0x10 | 0x4000}
	r, _, _ := pFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(from)
	if op.aborted != 0 {
		return errors.New("Cancelled. Nothing more was deleted.")
	}
	if r != 0 {
		return fmt.Errorf("Windows couldn't delete it (code %d). It may be in use or need administrator rights.", r)
	}
	if _, err := os.Lstat(path); err == nil {
		return errors.New("Part of it is still there, probably because it's in use. Scan again for the current size.")
	}
	return nil
}

func openWindow(url string) error {
	var c []string
	for _, v := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
		if d := os.Getenv(v); d != "" {
			c = append(c, filepath.Join(d, `Microsoft\Edge\Application\msedge.exe`))
		}
	}
	for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
		if d := os.Getenv(v); d != "" {
			c = append(c, filepath.Join(d, `Google\Chrome\Application\chrome.exe`))
		}
	}
	for _, p := range c {
		if _, err := os.Stat(p); err == nil {
			if exec.Command(p, "--app="+url, "--window-size=1180,820").Start() == nil {
				return nil
			}
		}
	}
	r, _, _ := pShellExecute.Call(0, ptr("open"), ptr(url), 0, 0, 1)
	if r <= 32 {
		return errors.New("no browser could be opened")
	}
	return nil
}

func fatal(msg string) {
	pMessageBox.Call(0, ptr(strings.TrimSpace(msg)), ptr("Disk Space Explorer"), 0x10)
	os.Exit(1)
}
