//go:build windows

// Backup game finder that needs no PowerShell: used when the engine can't run
// (antivirus or a Windows policy blocking it) or finds nothing.
package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
)

var (
	nameRx     = regexp.MustCompile(`(?i)(\bros\b|ros ?reborn|rules ?of ?survival|obsidian)`)
	launcherRx = regexp.MustCompile(`(?i)^(ros.?reborn|ros.?origin|ros.?apex|.*launcher)\.exe$`)
	gameExes   = []string{`x64\ros64.exe`, `ros64.exe`, `ros.exe`, `x64\ros.exe`}
)

func editionOf(p string) string {
	l := strings.ToLower(p)
	switch {
	case strings.Contains(l, "reborn"):
		return "ROS REBORN"
	case strings.Contains(l, "apex"):
		return "ROS APEX"
	case strings.Contains(l, "origin") || strings.Contains(l, "obsidian"):
		return "ROS ORIGIN"
	case strings.Contains(l, "steamapps"):
		return "ROS STEAM"
	}
	return "RULES OF SURVIVAL"
}

func fixedDrives() []string {
	var out []string
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return []string{`C:\`}
	}
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		if windows.GetDriveType(utf16(root)) == windows.DRIVE_FIXED {
			out = append(out, root)
		}
	}
	return out
}

func exists(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

// nativeDetect returns editions in the same shape as the engine's detect.
func nativeDetect() map[string]interface{} {
	games, launchers := map[string]string{}, map[string]string{} // path -> edition
	seen := map[string]bool{}
	check := func(root string) {
		k := strings.ToLower(root)
		if seen[k] {
			return
		}
		seen[k] = true
		for _, g := range gameExes {
			if p := filepath.Join(root, g); exists(p) {
				games[p] = editionOf(p)
				break
			}
		}
		if ents, err := os.ReadDir(root); err == nil {
			for _, e := range ents {
				n := e.Name()
				if !e.IsDir() && launcherRx.MatchString(n) && !regexp.MustCompile(`(?i)uninst|update|crash`).MatchString(n) {
					p := filepath.Join(root, n)
					launchers[p] = editionOf(p)
				}
			}
		}
	}
	scan := func(base string) {
		ents, err := os.ReadDir(base)
		if err != nil {
			return
		}
		for _, e := range ents {
			if e.IsDir() && nameRx.MatchString(e.Name()) {
				check(filepath.Join(base, e.Name()))
			}
		}
	}
	for _, d := range fixedDrives() {
		for _, b := range []string{d, filepath.Join(d, "Program Files"), filepath.Join(d, "Program Files (x86)"), filepath.Join(d, "Games"),
			filepath.Join(d, `Program Files\NetEase`), filepath.Join(d, `Program Files (x86)\NetEase`)} {
			scan(b)
		}
		if obs := filepath.Join(d, "ObsidianGames"); dirExists(obs) {
			check(obs)
			if ents, err := os.ReadDir(obs); err == nil {
				for _, e := range ents {
					if e.IsDir() {
						check(filepath.Join(obs, e.Name()))
					}
				}
			}
		}
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		scan(filepath.Join(la, "Programs"))
	}

	// one entry per version: its game + its launcher (64-bit client first)
	names := map[string]bool{}
	for _, e := range games {
		names[e] = true
	}
	for _, e := range launchers {
		names[e] = true
	}
	pick := func(m map[string]string, ed string) string {
		var c []string
		for p, e := range m {
			if e == ed {
				c = append(c, p)
			}
		}
		sort.Slice(c, func(i, j int) bool {
			a, b := strings.Contains(strings.ToLower(c[i]), "ros64"), strings.Contains(strings.ToLower(c[j]), "ros64")
			if a != b {
				return a
			}
			return c[i] < c[j]
		})
		if len(c) > 0 {
			return c[0]
		}
		return ""
	}
	var eds []map[string]interface{}
	for ed := range names {
		eds = append(eds, map[string]interface{}{"Name": ed, "Exe": pick(games, ed), "Launcher": pick(launchers, ed), "Source": "Folder scan (backup)"})
	}
	sort.Slice(eds, func(i, j int) bool {
		gi, gj := eds[i]["Exe"] != "", eds[j]["Exe"] != ""
		if gi != gj {
			return gi
		}
		return eds[i]["Name"].(string) < eds[j]["Name"].(string)
	})
	return map[string]interface{}{"ok": true, "native": true, "editions": eds}
}

func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// lastBoost: unix time of the last boost (from the boost history), 0 if none
func lastBoost() map[string]interface{} {
	h := readHist()
	var t int64
	for _, e := range h {
		if e.On {
			t = e.T
		}
	}
	return map[string]interface{}{"t": t}
}
