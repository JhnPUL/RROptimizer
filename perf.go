//go:build windows

// Performance helpers that only work while ROS is running:
// timer boost, RAM standby cleaner trigger, live FPS for the overlay, boost history for the benchmark.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ntdll                 = windows.NewLazySystemDLL("ntdll.dll")
	pNtSetTimerResolution = ntdll.NewProc("NtSetTimerResolution")
	pNtQueryTimerRes      = ntdll.NewProc("NtQueryTimerResolution")
	pPdhGetFormattedValue = pdh.NewProc("PdhGetFormattedCounterValue")
)

const memTask = "ROS Optimizer RAM Cleaner"

type memStatusEx struct {
	Length, MemoryLoad                     uint32
	TotalPhys, AvailPhys, TotalPageFile    uint64
	AvailPageFile, TotalVirtual, AvailVirt uint64
	AvailExtendedVirtual                   uint64
}

// ---------------- timer boost ----------------
var timerHeld bool

// timerBoost asks Windows for a 0.5 ms timer while the game runs and gives it back after.
// It only lasts while this app holds it, so nothing stays changed.
func timerBoost(on bool) {
	if on == timerHeld || pNtSetTimerResolution.Find() != nil {
		return
	}
	var cur uint32
	set := uintptr(0)
	if on {
		set = 1
	}
	r, _, _ := pNtSetTimerResolution.Call(5000, set, uintptr(unsafe.Pointer(&cur))) // 5000 x 100ns = 0.5 ms
	if r == 0 {
		timerHeld = on
		if on {
			logf("INFO", "timer boost on (%.2f ms)", float64(cur)/10000)
			jsLog("Timer boost on: Windows timer at 0.5 ms while ROS runs.", "ok")
		} else {
			logf("INFO", "timer boost off")
		}
	}
}

func timerNow() float64 {
	if pNtQueryTimerRes.Find() != nil {
		return 0
	}
	var mn, mx, cur uint32
	pNtQueryTimerRes.Call(uintptr(unsafe.Pointer(&mn)), uintptr(unsafe.Pointer(&mx)), uintptr(unsafe.Pointer(&cur)))
	return math.Round(float64(cur)/100) / 100
}

// ---------------- RAM standby cleaner ----------------
var (
	memQuery, memCounter uintptr
	memInit              bool
	lastPurge            time.Time
	memTaskMissing       bool
)

// freeMB: truly free memory (not counting the standby cache), from Windows' own counter.
func freeMB() float64 {
	if !memInit {
		memInit = true
		if pdh.Load() != nil {
			return -1
		}
		if r, _, _ := pPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&memQuery))); r != 0 {
			return -1
		}
		path, _ := windows.UTF16PtrFromString(`\Memory\Free & Zero Page List Bytes`)
		if r, _, _ := pPdhAddEnglish.Call(memQuery, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&memCounter))); r != 0 {
			memCounter = 0
		}
	}
	if memCounter == 0 {
		return -1
	}
	if r, _, _ := pPdhCollect.Call(memQuery); r != 0 {
		return -1
	}
	var v struct {
		Status uint32
		_      uint32
		Value  float64 // PDH_FMT_DOUBLE
	}
	if r, _, _ := pPdhGetFormattedValue.Call(memCounter, 0x200, 0, uintptr(unsafe.Pointer(&v))); r != 0 {
		return -1
	}
	return v.Value / 1048576
}

// memWatch: during a match, when free RAM drops under 1 GB (or 5% of RAM on small PCs),
// empty the standby cache. At most once every 5 minutes. It only drops cached files, never your data.
func memWatch() {
	if memTaskMissing || time.Since(lastPurge) < 5*time.Minute {
		return
	}
	free := freeMB()
	if free < 0 {
		return
	}
	limit := 1024.0
	var ms memStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := pGlobalMemStatus.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		limit = math.Min(1024, float64(ms.TotalPhys)/1048576*0.05)
	}
	if free > limit {
		return
	}
	lastPurge = time.Now()
	if err := hiddenCmd("schtasks.exe", "/run", "/tn", memTask).Run(); err != nil {
		memTaskMissing = true
		jsLog("RAM cleaner is not set up yet: press BOOST once in the app and allow the admin prompt.", "warn")
		return
	}
	logf("INFO", "RAM cleaner ran (free was %.0f MB)", free)
	jsLog("RAM cleaner: emptied the standby cache (free RAM was low).", "ok")
}

// perfTick runs every few seconds from autoWatch.
func perfTick(c map[string]interface{}, gameOn bool) {
	t, _ := c["toggles"].(map[string]interface{})
	tog := func(k string) bool { v, _ := t[k].(bool); return v }
	timerBoost(gameOn && tog("timer"))
	if gameOn && tog("memclean") {
		memWatch()
	}
	if !gameOn {
		memTaskMissing = false // try again next match (setup may have been done)
	}
	if gameOn && tog("nothrottle") {
		noThrottle(cfgStr(c, "gameExe"))
	}
	if !gameOn && len(throttledOff) > 0 {
		throttledOff = map[uint32]bool{}
	}
	bgTick(gameOn, tog("pausebg"))
	// CPU full power: only while ROS runs. On start-up also undo anything left from a crash.
	wantCPU := gameOn && tog("cpumax")
	if !cpuChecked || wantCPU != cpuOn {
		cpuChecked = true
		if wantCPU {
			if r, ok := runEngine("cpumax", nil).(map[string]interface{}); ok && r["ok"] == true {
				cpuOn = true
				jsLog("CPU full power on while ROS runs (no core parking, aggressive turbo).", "ok")
			}
		} else {
			runEngine("cpurelax", nil)
			if cpuOn {
				jsLog("CPU back to normal power.", "ok")
			}
			cpuOn = false
		}
	}
}

var cpuOn, cpuChecked bool

// ---------------- live FPS from the game's own log ----------------
var (
	liveMu          sync.Mutex
	liveFPS, liveLo float64
	liveAt          time.Time
)

func livePerf() (fps, low float64, ok bool) {
	liveMu.Lock()
	defer liveMu.Unlock()
	if time.Since(liveAt) > 150*time.Second {
		return 0, 0, false
	}
	return liveFPS, liveLo, true
}

// livePerfLoop reads the newest "local-perf" entry the game writes during a match.
func livePerfLoop() {
	for !quitting {
		time.Sleep(5 * time.Second)
		if !gameWasOn {
			continue
		}
		exe := cfgStr(readConfig(), "gameExe")
		if exe == "" {
			continue
		}
		p := filepath.Join(gameRoot(exe), "local_update", "logs", "new_ros_logon.jsonl")
		st, err := os.Stat(p)
		if err != nil || time.Since(st.ModTime()) > 150*time.Second {
			continue
		}
		data := readTail(p, 256<<10)
		var last []byte
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 1<<20), 4<<20)
		for sc.Scan() {
			if eventName(sc.Bytes()) == "local-perf" {
				last = append(last[:0], sc.Bytes()...)
			}
		}
		if last == nil {
			continue
		}
		var d map[string]interface{}
		if json.Unmarshal(last, &d) != nil {
			continue
		}
		ts := num(d["timestamp"])
		if ts > 1e12 {
			ts /= 1000
		}
		if ts > 0 && time.Since(time.Unix(int64(ts), 0)) > 150*time.Second {
			continue
		}
		fps := num(d["fps"])
		low := 0.0
		if fm, _ := d["frame_ms"].(map[string]interface{}); fm != nil {
			if p := math.Max(num(fm["p99"]), num(fm["p95"])); p > 0 {
				low = 1000 / p
			}
		}
		if fps > 0 {
			liveMu.Lock()
			liveFPS, liveLo, liveAt = fps, low, time.Now()
			liveMu.Unlock()
		}
	}
}

// ---------------- boost history (for the benchmark) ----------------
type boostEv struct {
	T  int64 `json:"t"`
	On bool  `json:"on"`
}

var histMu sync.Mutex

func histPath() string { return filepath.Join(dataDir, "boosthist.json") }

func readHist() []boostEv {
	var h []boostEv
	if b, err := os.ReadFile(histPath()); err == nil {
		_ = json.Unmarshal(b, &h)
	}
	return h
}

func recordBoost(on bool) {
	histMu.Lock()
	defer histMu.Unlock()
	h := readHist()
	if n := len(h); n > 0 && h[n-1].On == on && time.Now().Unix()-h[n-1].T < 60 {
		return
	}
	h = append(h, boostEv{time.Now().Unix(), on})
	if len(h) > 300 {
		h = h[len(h)-300:]
	}
	b, _ := json.Marshal(h)
	_ = os.WriteFile(histPath(), b, 0644)
}

// boostedAt: "on", "off" or "" (unknown) for a moment in time.
func boostedAt(h []boostEv, t float64) string {
	st := ""
	for _, e := range h {
		if float64(e.T) > t {
			break
		}
		if e.On {
			st = "on"
		} else {
			st = "off"
		}
	}
	return st
}

// ---------------- no power throttling for ROS ----------------
// Windows 11 can mark a program "efficiency" (EcoQoS) and run it slower / on E-cores.
// This opts ros64.exe out, for that game process only - it ends when the game closes.
var (
	pSetProcessInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessInformation")
	throttledOff           = map[uint32]bool{}
)

func pidsOf(exeName string) []uint32 {
	var out []uint32
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if strings.EqualFold(windows.UTF16ToString(pe.ExeFile[:]), exeName) {
			out = append(out, pe.ProcessID)
		}
	}
	return out
}

func noThrottle(gameExe string) {
	if pSetProcessInformation.Find() != nil { // Windows too old: nothing to do
		return
	}
	for _, pid := range pidsOf(filepath.Base(gameExe)) {
		if throttledOff[pid] {
			continue
		}
		throttledOff[pid] = true
		h, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION, false, pid)
		if err != nil {
			continue
		}
		// PROCESS_POWER_THROTTLING_STATE: version 1, control = execution speed | ignore timer resolution, state 0 = never throttle
		st := struct{ Version, ControlMask, StateMask uint32 }{1, 0x1 | 0x4, 0}
		r, _, _ := pSetProcessInformation.Call(uintptr(h), 4 /* ProcessPowerThrottling */, uintptr(unsafe.Pointer(&st)), unsafe.Sizeof(st))
		if r == 0 { // older Windows 10 doesn't know the timer flag: try execution speed only
			st.ControlMask = 0x1
			r, _, _ = pSetProcessInformation.Call(uintptr(h), 4, uintptr(unsafe.Pointer(&st)), unsafe.Sizeof(st))
		}
		windows.CloseHandle(h)
		if r != 0 {
			logf("INFO", "power throttling off for %s (pid %d)", filepath.Base(gameExe), pid)
			jsLog("Power throttling off for ROS: Windows won't slow the game down or push it to slow cores.", "ok")
		}
	}
}

// ---------------- pause background jobs during matches ----------------
const (
	bgPauseTask  = "ROS Optimizer Pause Background"
	bgResumeTask = "ROS Optimizer Resume Background"
)

var bgPaused, bgChecked, bgMissing bool

func bgMarker() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "ROS-Optimizer", "paused-services.txt")
}

func bgTick(gameOn, want bool) {
	switch {
	case gameOn && want && !bgPaused && !bgMissing:
		if err := hiddenCmd("schtasks.exe", "/run", "/tn", bgPauseTask).Run(); err != nil {
			bgMissing = true
			jsLog("Background pause is not set up yet: press BOOST once and allow the admin prompt.", "warn")
			return
		}
		bgPaused = true
		jsLog("Paused Windows Search indexing and update downloads until the match ends.", "ok")
	case (!gameOn || !want) && (bgPaused || !bgChecked):
		_, err := os.Stat(bgMarker())
		if bgPaused || err == nil { // also after a crash: something is still paused
			_ = hiddenCmd("schtasks.exe", "/run", "/tn", bgResumeTask).Run()
			if bgPaused {
				jsLog("Background jobs resumed.", "ok")
			}
		}
		bgPaused = false
	}
	bgChecked = true
	if !gameOn {
		bgMissing = false
	}
}
