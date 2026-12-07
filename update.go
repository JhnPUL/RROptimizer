//go:build windows

// In-app updater: downloads the new version from GitHub, checks its fingerprint,
// swaps the program file in place and restarts. The user only waits.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows/registry"
)

type updInfo struct {
	Version     string `json:"version"`
	URL         string `json:"url"`
	Sha256      string `json:"sha256"`
	SetupSha256 string `json:"setupSha256"`
	Notes       string `json:"notes"`
}

var (
	updMu       sync.Mutex
	updRunning  bool
	justUpdated bool
)

// updStatus sends progress to the UI: stage = check|download|verify|install|restart|error|done
func updStatus(stage string, pct int, msg string) {
	s, _ := json.Marshal(stage)
	m, _ := json.Marshal(msg)
	eval(fmt.Sprintf("window.hostUpdate && window.hostUpdate(%s,%d,%s)", s, pct, m))
}

func fetchUpdInfo() (*updInfo, error) {
	cl := http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Get(UpdateURL + "?t=" + fmt.Sprint(time.Now().Unix()))
	if err != nil {
		return nil, errors.New("could not reach the update server")
	}
	defer resp.Body.Close()
	var u updInfo
	if json.NewDecoder(resp.Body).Decode(&u) != nil || u.Version == "" || u.URL == "" {
		return nil, errors.New("update info is unreadable")
	}
	return &u, nil
}

// applyUpdate runs the whole update. Returns false right away if one is already running.
func applyUpdate() bool {
	updMu.Lock()
	if updRunning {
		updMu.Unlock()
		return false
	}
	updRunning = true
	updMu.Unlock()
	go func() {
		err := doUpdate()
		updMu.Lock()
		updRunning = false
		updMu.Unlock()
		if err != nil {
			logf("WARN", "update failed: %v", err)
			updStatus("error", 0, err.Error())
		}
	}()
	return true
}

func doUpdate() error {
	updStatus("check", 0, "Checking for the new version")
	u, err := fetchUpdInfo()
	if err != nil {
		return err
	}
	if !newerVersion(u.Version, AppVersion) {
		updStatus("done", 100, "You already have the latest version")
		return nil
	}
	logf("INFO", "updating %s -> %s", AppVersion, u.Version)

	// download with progress
	cl := http.Client{Timeout: 5 * time.Minute}
	resp, err := cl.Get(u.URL)
	if err != nil {
		return errors.New("download failed - check your internet")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed (server said %d)", resp.StatusCode)
	}
	total := resp.ContentLength
	var buf bytes.Buffer
	chunk := make([]byte, 64*1024)
	var got int64
	lastPct := -1
	for {
		n, rerr := resp.Body.Read(chunk)
		if n > 0 {
			buf.Write(chunk[:n])
			got += int64(n)
			pct := 50
			if total > 0 {
				pct = int(got * 100 / total)
			}
			if pct != lastPct {
				lastPct = pct
				updStatus("download", pct, fmt.Sprintf("Downloading %s  %.1f MB", u.Version, float64(got)/1048576))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return errors.New("download was cut off - try again")
		}
		if got > 100*1048576 {
			return errors.New("download is too big - stopped")
		}
	}

	// check the fingerprints so a broken or changed file is never installed
	updStatus("verify", 100, "Checking the file is genuine")
	data := buf.Bytes()
	if u.Sha256 != "" && !strings.EqualFold(sha(data), u.Sha256) {
		return errors.New("downloaded file does not match its fingerprint - not installed")
	}
	exeBytes := data
	if bytes.HasPrefix(data, []byte("PK")) { // zip: take the .exe out
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return errors.New("update package is damaged")
		}
		exeBytes = nil
		for _, f := range zr.File {
			if strings.HasSuffix(strings.ToLower(f.Name), ".exe") {
				rc, err := f.Open()
				if err != nil {
					return errors.New("update package is damaged")
				}
				exeBytes, err = io.ReadAll(io.LimitReader(rc, 100*1048576))
				rc.Close()
				if err != nil {
					return errors.New("update package is damaged")
				}
				break
			}
		}
		if exeBytes == nil {
			return errors.New("no program found in the update package")
		}
	}
	if u.SetupSha256 != "" && !strings.EqualFold(sha(exeBytes), u.SetupSha256) {
		return errors.New("program does not match its fingerprint - not installed")
	}
	if len(exeBytes) < 2 || exeBytes[0] != 'M' || exeBytes[1] != 'Z' {
		return errors.New("update is not a Windows program - not installed")
	}

	// swap: Windows lets a running program be renamed, so the old file steps aside
	updStatus("install", 100, "Installing "+u.Version)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	newPath, oldPath := exe+".new", exe+".old"
	_ = os.Remove(oldPath)
	if err := os.WriteFile(newPath, exeBytes, 0755); err != nil {
		return errors.New("could not write the update (folder is protected?)")
	}
	if err := os.Rename(exe, oldPath); err != nil {
		os.Remove(newPath)
		return errors.New("could not replace the program file")
	}
	if err := os.Rename(newPath, exe); err != nil {
		_ = os.Rename(oldPath, exe) // put the old one back
		return errors.New("could not replace the program file")
	}
	if isInstalledCopy(exe) {
		if k, err := registry.OpenKey(registry.CURRENT_USER, uninstKey, registry.SET_VALUE); err == nil {
			_ = k.SetStringValue("DisplayVersion", u.Version)
			_ = k.SetDWordValue("EstimatedSize", uint32(len(exeBytes)/1024))
			k.Close()
		}
	}
	logf("INFO", "update %s installed, restarting", u.Version)
	updStatus("restart", 100, "Restarting into "+u.Version)
	time.Sleep(900 * time.Millisecond)

	// start the new version; it waits for this one to close
	args := "--updated"
	if v, _, _ := pIsWindowVisible.Call(hwnd); hwnd != 0 && v == 0 {
		args += " --tray"
	}
	if err := shellOpen(exe, args, filepath.Dir(exe)); err != nil {
		return errors.New("installed, but could not restart - open ROS Optimizer again")
	}
	quitApp()
	return nil
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// cleanupOldExe removes the file left over from the last update.
func cleanupOldExe() {
	if exe, err := os.Executable(); err == nil {
		for i := 0; i < 10; i++ {
			if err := os.Remove(exe + ".old"); err == nil || os.IsNotExist(err) {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}

// autoUpdate: on start (and every 6 hours) quietly update when no match is running.
func autoUpdateLoop() {
	time.Sleep(20 * time.Second)
	for {
		wait := 6 * time.Hour
		c := readConfig()
		if v, ok := c["autoUpdate"].(bool); !ok || v {
			if u, err := fetchUpdInfo(); err == nil && newerVersion(u.Version, AppVersion) {
				if gameWasOn {
					// never restart under a running game; try again after the match
					eval(fmt.Sprintf("window.hostUpdateReady && window.hostUpdateReady(%q)", u.Version))
					wait = 2 * time.Minute
				} else {
					applyUpdate()
				}
			}
		}
		time.Sleep(wait)
	}
}
