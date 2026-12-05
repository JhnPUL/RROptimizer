//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const uninstKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\ROSOptimizer`

func installDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "ROS Optimizer")
}

func installedExe() string { return filepath.Join(installDir(), "ROS Optimizer.exe") }

func isInstalledCopy(exe string) bool {
	return strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(installDir()))
}

func installedVersion() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("DisplayVersion")
	if _, e := os.Stat(installedExe()); e != nil {
		return ""
	}
	return v
}

// maybeInstall: when started from outside the install folder (e.g. Downloads), offer to install or update.
// Returns true when this process should exit (the installed copy was started).
func maybeInstall() bool {
	exe, err := os.Executable()
	if err != nil || isInstalledCopy(exe) || strings.Contains(strings.Join(os.Args, " "), "--portable") {
		return false
	}
	cur := installedVersion()
	var q string
	switch {
	case cur == "":
		q = fmt.Sprintf("Install ROS Optimizer %s on this PC?\n\n- Start menu and desktop shortcuts\n- Uninstall from Windows Settings > Apps\n- No admin needed\n\nChoose No to just run it this once.", AppVersion)
	case newerVersion(AppVersion, cur):
		q = fmt.Sprintf("Update ROS Optimizer from %s to %s?\n\nYour settings are kept.", cur, AppVersion)
	case cur == AppVersion:
		q = fmt.Sprintf("ROS Optimizer %s is already installed.\n\nReinstall it? (No = just open it)", AppVersion)
	default:
		q = fmt.Sprintf("A newer ROS Optimizer (%s) is installed.\n\nReplace it with %s? (No = open the installed one)", cur, AppVersion)
	}
	if msgBox(q, "ROS Optimizer Setup", mbYesNo|mbIconQ) != idYes {
		if cur != "" {
			_ = shellOpen(installedExe(), "", installDir())
			return true
		}
		return false
	}
	if err := install(exe); err != nil {
		msgBox("Install failed: "+err.Error()+"\n\nThe optimizer will run from here instead.", "ROS Optimizer Setup", mbIconWarn)
		return false
	}
	_ = shellOpen(installedExe(), "", installDir())
	return true
}

func killOthers(name string) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snap)
	me := uint32(os.Getpid())
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ProcessID != me && strings.EqualFold(windows.UTF16ToString(pe.ExeFile[:]), name) {
			if h, e := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pe.ProcessID); e == nil {
				_ = windows.TerminateProcess(h, 0)
				windows.CloseHandle(h)
			}
		}
	}
}

func install(src string) error {
	killOthers("ROS Optimizer.exe")
	dir := installDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	dst := installedExe()
	var werr error
	for i := 0; i < 10; i++ { // the old copy may need a moment to close
		if werr = os.WriteFile(dst, b, 0755); werr == nil {
			break
		}
		windows.SleepEx(300, false)
	}
	if werr != nil {
		return werr
	}
	// shortcuts
	ps := `$s = New-Object -ComObject WScript.Shell
foreach ($p in @([Environment]::GetFolderPath('Programs'), [Environment]::GetFolderPath('Desktop'))) {
  $l = $s.CreateShortcut((Join-Path $p 'ROS Optimizer.lnk'))
  $l.TargetPath = $env:ROSOPT_EXE; $l.WorkingDirectory = $env:ROSOPT_DIR; $l.IconLocation = "$($env:ROSOPT_EXE),0"
  $l.Description = 'ROS Optimizer - game booster for Rules of Survival'; $l.Save()
}`
	c := hiddenCmd("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", ps)
	c.Env = append(os.Environ(), "ROSOPT_EXE="+dst, "ROSOPT_DIR="+dir)
	_ = c.Run()
	// Windows "Installed apps" entry
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstKey, registry.SET_VALUE)
	if err == nil {
		_ = k.SetStringValue("DisplayName", "ROS Optimizer")
		_ = k.SetStringValue("DisplayVersion", AppVersion)
		_ = k.SetStringValue("Publisher", "GARU")
		_ = k.SetStringValue("DisplayIcon", dst)
		_ = k.SetStringValue("InstallLocation", dir)
		_ = k.SetStringValue("UninstallString", fmt.Sprintf("\"%s\" --uninstall", dst))
		_ = k.SetDWordValue("NoModify", 1)
		_ = k.SetDWordValue("NoRepair", 1)
		_ = k.SetDWordValue("EstimatedSize", uint32(len(b)/1024))
		k.Close()
	}
	return nil
}

func uninstall() {
	if msgBox("Uninstall ROS Optimizer?\n\nYour Windows tweaks will be undone first.", "ROS Optimizer", mbYesNo|mbIconQ) != idYes {
		return
	}
	killOthers("ROS Optimizer.exe")
	// undo tweaks with the engine
	dataDir = filepath.Join(os.Getenv("LOCALAPPDATA"), "ROS-Optimizer")
	_ = os.MkdirAll(dataDir, 0755)
	if b, err := files.ReadFile("engine/engine.ps1"); err == nil {
		enginePS = filepath.Join(dataDir, "engine.ps1")
		_ = os.WriteFile(enginePS, b, 0644)
		runEngine("undo", nil)
		stopEngines()
	}
	setAutoStart(false)
	for _, p := range []string{programsDir(), desktopDir()} {
		_ = os.Remove(filepath.Join(p, "ROS Optimizer.lnk"))
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstKey)
	// remove the program folder and app data after this process exits
	msgBox("ROS Optimizer was uninstalled.", "ROS Optimizer", mbIconInfo)
	cmd := fmt.Sprintf(`ping 127.0.0.1 -n 3 >nul & rmdir /s /q "%s" & rmdir /s /q "%s"`, installDir(), dataDir)
	_ = hiddenCmd("cmd.exe", "/c", cmd).Start()
}

func knownFolder(id *windows.KNOWNFOLDERID) string {
	p, err := windows.KnownFolderPath(id, 0)
	if err != nil {
		return ""
	}
	return p
}
func programsDir() string { return knownFolder(windows.FOLDERID_Programs) }
func desktopDir() string  { return knownFolder(windows.FOLDERID_Desktop) }
