package main

import (
	"sort"
	"strings"
)

// protected says why an item must not be deleted from this app ("" = allowed).
// segs is the path below the drive root.
func protected(segs []string) string {
	if len(segs) == 0 {
		return "This is the whole drive."
	}
	l := make([]string, len(segs))
	for i, s := range segs {
		l[i] = strings.ToLower(strings.TrimRight(s, ". "))
	}
	switch l[0] {
	case "windows":
		return "This belongs to Windows. Deleting it by hand can stop your PC from starting."
	case "windows.old", "$windows.~bt", "$windows.~ws":
		return "Left over from a Windows update. Remove it in Settings > System > Storage > Temporary files."
	case "program files", "program files (x86)":
		return "This is an installed program. Uninstall it in Settings > Apps, or from its own launcher."
	case "system volume information":
		return "This holds restore points. Manage them in Control Panel > System Protection."
	case "$recycle.bin":
		return "This is the Recycle Bin. Empty it from the desktop."
	case "hiberfil.sys", "pagefile.sys", "swapfile.sys", "dumpstack.log", "dumpstack.log.tmp",
		"boot", "bootmgr", "bootnxt", "efi", "recovery", "perflogs", "config.msi", "documents and settings", "$sysreset", "$winreagent":
		return "Windows uses this. Leave it in place."
	case "programdata":
		if len(l) <= 2 || l[1] == "microsoft" || l[1] == "package cache" || l[1] == "packages" {
			return "Installed programs depend on this folder."
		}
	case "users":
		if len(l) <= 2 {
			return "This is a whole user account. Open it and choose items inside."
		}
		if len(l) == 3 {
			if strings.HasPrefix(l[2], "ntuser") {
				return "Windows uses this. Leave it in place."
			}
			switch l[2] {
			case "appdata", "desktop", "documents", "downloads", "pictures", "videos", "music", "onedrive":
				return "This is one of your main folders. Open it and choose items inside."
			}
		}
		if len(l) >= 4 && l[2] == "appdata" {
			if len(l) == 4 {
				return "Your programs keep their data here. Open it and choose items inside."
			}
			if l[4] == "microsoft" && len(l) <= 6 || l[4] == "packages" && len(l) == 5 {
				return "Windows and your apps depend on this folder."
			}
		}
	}
	return ""
}

type rule struct {
	title, why, how string
	globs           []string // below the drive root, * matches one name
	names           []string // folder with this name anywhere
	exts            []string // files with these extensions, 1 GB and up
}

var rules = []rule{
	{title: "Games", why: "Game libraries. Windows often lists only the launcher as an app, so the games themselves don't show up there.",
		how:   "Uninstall games from inside the launcher (Steam, Epic, Xbox and so on).",
		names: []string{"steamapps", "epic games", "xboxgames", "riot games", "gog games", "battle.net games"}},
	{title: "Virtual machine and Docker disks", why: "One big file holding a whole virtual system: WSL, Docker, an emulator or VirtualBox. These grow and rarely shrink on their own.",
		how: "Clean up inside the program that owns it. Deleting the file erases everything in it.", exts: []string{"vhdx", "vhd", "vdi", "vmdk", "qcow2", "avhdx"}},
	{title: "Restore points and shadow copies", why: "Snapshots Windows keeps so it can roll back changes.",
		how: "Search Start for “Create a restore point”, pick the drive, then Configure to set a limit or delete them.", globs: []string{"System Volume Information"}},
	{title: "Hibernation file", why: "Stores memory while the PC hibernates. Its size depends on how much RAM you have.",
		how: "If you never hibernate, run “powercfg /h off” in an administrator Terminal. That also turns off Fast Startup.", globs: []string{"hiberfil.sys"}},
	{title: "Virtual memory", why: "Overflow space for RAM.", how: "Best left alone. Windows sizes it itself.", globs: []string{"pagefile.sys", "swapfile.sys"}},
	{title: "Previous Windows version", why: "Kept after a big update so you can go back.",
		how: "Settings > System > Storage > Temporary files > Previous Windows installation(s).", globs: []string{"Windows.old", "$Windows.~BT", "$Windows.~WS"}},
	{title: "Recycle Bin", why: "Deleted files still take up space until the bin is emptied.", how: "Right-click the Recycle Bin on the desktop and choose Empty.", globs: []string{"$Recycle.Bin"}},
	{title: "Phone backups", why: "iPhone or iPad backups made on this PC.", how: "Delete old ones from the Apple Devices app or iTunes.",
		globs: []string{"Users/*/AppData/Roaming/Apple Computer/MobileSync/Backup", "Users/*/Apple/MobileSync/Backup"}},
	{title: "Downloads", why: "Installers and files that were only needed once tend to pile up here.", how: "Open it here and delete what you recognise and no longer need.", globs: []string{"Users/*/Downloads"}},
	{title: "Videos and recordings", why: "Screen and game recordings are large, and some programs save them automatically.", how: "Open it here and look at the biggest ones.", globs: []string{"Users/*/Videos"}},
	{title: "OneDrive files kept on this PC", why: "Files stored both in the cloud and on this drive.", how: "In File Explorer, right-click a folder and choose Free up space. The files stay in the cloud.", globs: []string{"Users/*/OneDrive*"}},
	{title: "Temporary files", why: "Scratch files programs left behind.", how: "Settings > System > Storage > Temporary files.", globs: []string{"Users/*/AppData/Local/Temp", "Windows/Temp"}},
	{title: "Windows Update downloads", why: "Update files that have usually been installed already.", how: "Settings > System > Storage > Temporary files > Windows Update Clean-up.", globs: []string{"Windows/SoftwareDistribution/Download"}},
	{title: "Crash reports", why: "Memory snapshots saved when something crashed.", how: "Settings > System > Storage > Temporary files.", globs: []string{"Windows/MEMORY.DMP", "Windows/LiveKernelReports", "Windows/Minidump", "Users/*/AppData/Local/CrashDumps"}},
	{title: "Browser data", why: "Cache, profiles and offline site data.", how: "Clear cached files in the browser's own privacy settings.", globs: []string{"Users/*/AppData/Local/Google/Chrome/User Data", "Users/*/AppData/Local/Microsoft/Edge/User Data", "Users/*/AppData/Local/Mozilla/Firefox"}},
	{title: "Graphics cache", why: "Shader files your graphics card rebuilds when needed.", how: "Safe to clear with Settings > System > Storage > Temporary files > DirectX Shader Cache.", globs: []string{"Users/*/AppData/Local/NVIDIA/DXCache", "Users/*/AppData/Local/D3DSCache", "Users/*/AppData/Local/AMD/DxCache"}},
}

type SpotItem struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Dir  bool   `json:"dir"`
}
type Spot struct {
	Title string     `json:"title"`
	Why   string     `json:"why"`
	How   string     `json:"how"`
	Size  int64      `json:"size"`
	Items []SpotItem `json:"items"`
}

func matchName(pat, name string) bool {
	pat, name = strings.ToLower(pat), strings.ToLower(name)
	if strings.HasSuffix(pat, "*") {
		return strings.HasPrefix(name, pat[:len(pat)-1])
	}
	return pat == name
}

func (s *Scan) spots() []Spot {
	res := make([]Spot, len(rules))
	add := func(i int, path string, size int64, dir bool) {
		if size > 0 {
			res[i].Size += size
			res[i].Items = append(res[i].Items, SpotItem{path, size, dir})
		}
	}
	byName, byExt := map[string]int{}, map[string]int{}
	for i, r := range rules {
		res[i] = Spot{Title: r.title, Why: r.why, How: r.how}
		for _, n := range r.names {
			byName[n] = i
		}
		for _, e := range r.exts {
			byExt[e] = i
		}
		for _, g := range r.globs {
			segs := strings.Split(g, "/")
			var rec func(d *Dir, k int)
			rec = func(d *Dir, k int) {
				last := k == len(segs)-1
				for _, c := range d.dirs {
					if matchName(segs[k], c.name) {
						if last {
							add(i, c.path(s.rootPath), c.size, true)
						} else {
							rec(c, k+1)
						}
					}
				}
				if last {
					for _, f := range d.files {
						if matchName(segs[k], f.name) {
							add(i, join(d.path(s.rootPath), f.name), f.size, false)
						}
					}
				}
			}
			rec(s.root, 0)
		}
	}
	var rec func(d *Dir)
	rec = func(d *Dir) {
		for _, f := range d.files {
			if f.size >= 1<<30 {
				if i, ok := byExt[strings.ToLower(f.name[strings.LastIndexByte(f.name, '.')+1:])]; ok {
					add(i, join(d.path(s.rootPath), f.name), f.size, false)
				}
			}
		}
		for _, c := range d.dirs {
			if i, ok := byName[strings.ToLower(c.name)]; ok {
				add(i, c.path(s.rootPath), c.size, true)
				continue
			}
			rec(c)
		}
	}
	rec(s.root)
	out := []Spot{}
	for _, r := range res {
		if r.Size < 100<<20 {
			continue
		}
		sort.Slice(r.Items, func(i, j int) bool { return r.Items[i].Size > r.Items[j].Size })
		if len(r.Items) > 12 {
			r.Items = r.Items[:12]
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}
