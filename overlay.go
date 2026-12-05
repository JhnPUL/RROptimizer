//go:build windows

package main

// In-game overlay: a small click-through, always-on-top box that shows ping, jitter,
// packet loss, CPU / GPU / RAM use and the time. It only draws on the screen - it never
// touches the game. Shows over borderless/windowed games (not exclusive fullscreen).

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	gdi32               = windows.NewLazySystemDLL("gdi32.dll")
	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	pdh                 = windows.NewLazySystemDLL("pdh.dll")
	pRegisterClassExW   = user32.NewProc("RegisterClassExW")
	pCreateWindowExW    = user32.NewProc("CreateWindowExW")
	pDefWindowProcW     = user32.NewProc("DefWindowProcW")
	pGetMessageW        = user32.NewProc("GetMessageW")
	pTranslateMessage   = user32.NewProc("TranslateMessage")
	pDispatchMessageW   = user32.NewProc("DispatchMessageW")
	pBeginPaint         = user32.NewProc("BeginPaint")
	pEndPaint           = user32.NewProc("EndPaint")
	pInvalidateRect     = user32.NewProc("InvalidateRect")
	pSetTimer           = user32.NewProc("SetTimer")
	pSetLayeredAttrs    = user32.NewProc("SetLayeredWindowAttributes")
	pMonitorFromWindow  = user32.NewProc("MonitorFromWindow")
	pGetMonitorInfoW    = user32.NewProc("GetMonitorInfoW")
	pFillRect           = user32.NewProc("FillRect")
	pCreateSolidBrush   = gdi32.NewProc("CreateSolidBrush")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pCreateFontW        = gdi32.NewProc("CreateFontW")
	pSetTextColor       = gdi32.NewProc("SetTextColor")
	pSetBkMode          = gdi32.NewProc("SetBkMode")
	pRoundRect          = gdi32.NewProc("RoundRect")
	pCreatePen          = gdi32.NewProc("CreatePen")
	pGetTextExtent      = gdi32.NewProc("GetTextExtentPoint32W")
	pTextOutW           = gdi32.NewProc("TextOutW")
	pGetSystemTimes     = kernel32.NewProc("GetSystemTimes")
	pGlobalMemStatus    = kernel32.NewProc("GlobalMemoryStatusEx")
	pPdhOpenQuery       = pdh.NewProc("PdhOpenQueryW")
	pPdhAddEnglish      = pdh.NewProc("PdhAddEnglishCounterW")
	pPdhCollect         = pdh.NewProc("PdhCollectQueryData")
	pPdhGetFormattedArr = pdh.NewProc("PdhGetFormattedCounterArrayW")
)

type ovRect struct{ L, T, R, B int32 }

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type paintStruct struct {
	Hdc       windows.Handle
	Erase     int32
	Paint     ovRect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type winMsg struct {
	Hwnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
}

type monitorInfo struct {
	Size    uint32
	Monitor ovRect
	Work    ovRect
	Flags   uint32
}

const (
	wsExLayered     = 0x00080000
	wsExTransparent = 0x00000020
	wsExTopmost     = 0x00000008
	wsExToolWindow  = 0x00000080
	wsExNoActivate  = 0x08000000
	wmPaint         = 0x000F
	wmTimer         = 0x0113
	wmApp           = 0x8000
	swShowNA        = 8
	swpNoActivate   = 0x0010
	keyColor        = 0x00FF00FF // magenta = transparent
)

func rgb(r, g, b byte) uintptr { return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16 }

var (
	ovHwnd    uintptr
	ovMu      sync.Mutex
	ovVisible bool
	ovSegs    []ovSeg
	ovWidth   int32
)

type ovSeg struct {
	text  string
	color uintptr
}

// ---------------- stats ----------------

type pingRing struct {
	mu      sync.Mutex
	samples []float64 // -1 = lost
}

var ovPing pingRing

func (p *pingRing) add(v float64) {
	p.mu.Lock()
	p.samples = append(p.samples, v)
	if len(p.samples) > 30 {
		p.samples = p.samples[len(p.samples)-30:]
	}
	p.mu.Unlock()
}

func (p *pingRing) stats() (now, jitter, loss float64, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.samples)
	if n == 0 {
		return 0, 0, 0, false
	}
	lost, d, dn := 0, 0.0, 0
	for i, v := range p.samples {
		if v < 0 {
			lost++
			continue
		}
		if i > 0 && p.samples[i-1] >= 0 {
			d += math.Abs(v - p.samples[i-1])
			dn++
		}
	}
	now = p.samples[n-1]
	if dn > 0 {
		jitter = d / float64(dn)
	}
	return now, jitter, float64(lost) * 100 / float64(n), true
}

func gameServer() (string, int) {
	b, err := os.ReadFile(filepath.Join(os.Getenv("LOCALAPPDATA"), "RosRebornHook", "remote-servers.json"))
	if err != nil {
		return "", 0
	}
	var rs struct {
		Servers []struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"servers"`
	}
	if json.Unmarshal(b, &rs) != nil || len(rs.Servers) == 0 {
		return "", 0
	}
	return rs.Servers[0].Host, rs.Servers[0].Port
}

func overlayPinger() {
	for !quitting {
		ovMu.Lock()
		vis := ovVisible
		ovMu.Unlock()
		if vis {
			if host, port := gameServer(); host != "" {
				t0 := time.Now()
				c, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), 1500*time.Millisecond)
				if err == nil {
					c.Close()
					ovPing.add(float64(time.Since(t0).Microseconds()) / 1000)
				} else {
					ovPing.add(-1)
				}
			}
		}
		time.Sleep(time.Second)
	}
}

var lastIdle, lastKernel, lastUser uint64

func ft(f windows.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }

func cpuPercent() float64 {
	var idle, kernel, user windows.Filetime
	if r, _, _ := pGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); r == 0 {
		return -1
	}
	i, k, u := ft(idle), ft(kernel), ft(user)
	di, dk, du := i-lastIdle, k-lastKernel, u-lastUser
	lastIdle, lastKernel, lastUser = i, k, u
	if dk+du == 0 {
		return -1
	}
	return math.Max(0, math.Min(100, (1-float64(di)/float64(dk+du))*100))
}

func ramPercent() float64 {
	var m [64]byte
	*(*uint32)(unsafe.Pointer(&m[0])) = 64
	if r, _, _ := pGlobalMemStatus.Call(uintptr(unsafe.Pointer(&m[0]))); r == 0 {
		return -1
	}
	return float64(*(*uint32)(unsafe.Pointer(&m[4])))
}

var (
	gpuQuery, gpuCounter uintptr
	gpuReady             bool
)

func gpuInit() {
	if pdh.Load() != nil {
		return
	}
	if r, _, _ := pPdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&gpuQuery))); r != 0 {
		return
	}
	path := utf16(`\GPU Engine(*engtype_3D)\Utilization Percentage`)
	if r, _, _ := pPdhAddEnglish.Call(gpuQuery, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&gpuCounter))); r != 0 {
		return
	}
	pPdhCollect.Call(gpuQuery)
	gpuReady = true
}

func gpuPercent() float64 {
	if !gpuReady {
		return -1
	}
	if r, _, _ := pPdhCollect.Call(gpuQuery); r != 0 {
		return -1
	}
	var size, count uint32
	r, _, _ := pPdhGetFormattedArr.Call(gpuCounter, 0x200, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if uint32(r) != 0x800007D2 || size == 0 { // PDH_MORE_DATA
		return -1
	}
	buf := make([]byte, size)
	if r, _, _ := pPdhGetFormattedArr.Call(gpuCounter, 0x200, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return -1
	}
	perGPU := map[string]float64{}
	const itemSize = 24
	for i := uint32(0); i < count && int(i+1)*itemSize <= len(buf); i++ {
		base := unsafe.Pointer(&buf[i*itemSize])
		name := windows.UTF16PtrToString(*(**uint16)(base))
		val := *(*float64)(unsafe.Add(base, 16))
		key := name
		if j := strings.Index(name, "luid_"); j >= 0 {
			key = name[j:]
			if k := strings.Index(key, "_eng_"); k > 0 {
				key = key[:k]
			}
		}
		perGPU[key] += val
	}
	best := 0.0
	for _, v := range perGPU {
		best = math.Max(best, v)
	}
	return math.Min(100, best)
}

// ---------------- drawing ----------------

func level(v, good, bad float64) uintptr {
	switch {
	case v <= good:
		return rgb(53, 240, 138)
	case v <= bad:
		return rgb(255, 160, 40)
	}
	return rgb(255, 70, 70)
}

// overlay look, from settings: size s/m/l, PC stats and clock on or off
type ovStyle struct {
	size         string
	stats, clock bool
}

func ovStyleNow() ovStyle {
	c := readConfig()
	st := ovStyle{size: cfgStr(c, "overlaySize"), stats: true, clock: false}
	if st.size == "" {
		st.size = "s"
	}
	if v, ok := c["overlayStats"].(bool); ok {
		st.stats = v
	}
	if v, ok := c["overlayClock"].(bool); ok {
		st.clock = v
	}
	return st
}

var ovCur ovStyle

func buildSegments() []ovSeg {
	st := ovStyleNow()
	ovCur = st
	label := rgb(130, 136, 152)
	white := rgb(235, 238, 245)
	small := st.size == "s"
	gap := ovSeg{"  ", label}
	bar := ovSeg{"  |  ", rgb(80, 86, 100)}
	var s []ovSeg
	if !small {
		s = append(s, ovSeg{"ROS  ", rgb(255, 210, 31)})
	}
	if now, jit, loss, ok := ovPing.stats(); ok {
		if now < 0 {
			s = append(s, ovSeg{"LOST", rgb(255, 70, 70)})
		} else if small {
			s = append(s, ovSeg{fmt.Sprintf("%dms", int(now+0.5)), level(now, 70, 110)})
		} else {
			s = append(s, ovSeg{"PING ", label}, ovSeg{fmt.Sprintf("%d", int(now+0.5)), level(now, 70, 110)})
		}
		if small {
			s = append(s, gap, ovSeg{"±", label}, ovSeg{fmt.Sprintf("%d", int(jit+0.5)), level(jit, 5, 15)})
		} else {
			s = append(s, gap, ovSeg{"JIT ", label}, ovSeg{fmt.Sprintf("%d", int(jit+0.5)), level(jit, 5, 15)})
		}
		if loss > 0 || !small {
			s = append(s, gap, ovSeg{"LOSS ", label}, ovSeg{fmt.Sprintf("%d%%", int(loss+0.5)), level(loss, 0, 3)})
		}
	} else {
		s = append(s, ovSeg{"--ms", white})
	}
	if fps, low, ok := livePerf(); ok {
		s = append(s, bar)
		if small {
			s = append(s, ovSeg{fmt.Sprintf("%d", int(fps+0.5)), level(-fps, -60, -45)}, ovSeg{"fps", label})
		} else {
			s = append(s, ovSeg{"FPS ", label}, ovSeg{fmt.Sprintf("%d", int(fps+0.5)), level(-fps, -60, -45)})
		}
		if low > 0 {
			s = append(s, gap, ovSeg{"1% ", label}, ovSeg{fmt.Sprintf("%d", int(low+0.5)), level(-low, -45, -30)})
		}
	}
	if st.stats {
		s = append(s, bar)
		first := true
		add := func(name string, v float64, good, bad float64, colorize bool) {
			if v < 0 {
				return
			}
			if !first {
				s = append(s, gap)
			}
			first = false
			col := white
			if colorize {
				col = level(v, good, bad)
			}
			s = append(s, ovSeg{name + " ", label}, ovSeg{fmt.Sprintf("%d%%", int(v+0.5)), col})
		}
		add("CPU", cpuPercent(), 70, 90, true)
		add("GPU", gpuPercent(), 0, 0, false)
		add("RAM", ramPercent(), 75, 90, true)
	}
	if st.clock {
		s = append(s, bar, ovSeg{time.Now().Format("3:04"), white})
	}
	return s
}

func ovScale() float64 {
	if pGetDpiForWindow.Find() == nil && ovHwnd != 0 {
		if d, _, _ := pGetDpiForWindow.Call(ovHwnd); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

var (
	ovFont     uintptr
	ovFontSize string
)

func ovPaint(h uintptr) {
	var ps paintStruct
	hdc, _, _ := pBeginPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
	sc := ovScale()
	var rc ovRect
	rc.R, rc.B = 4000, 400
	bg, _, _ := pCreateSolidBrush.Call(keyColor)
	pFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), bg)
	pDeleteObject.Call(bg)
	px := map[string]float64{"s": 12, "m": 14, "l": 17}[ovCur.size]
	if px == 0 {
		px = 12
	}
	if ovFont == 0 || ovFontSize != ovCur.size {
		if ovFont != 0 {
			pDeleteObject.Call(ovFont)
		}
		ovFont, _, _ = pCreateFontW.Call(uintptr(int32(-px*sc)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(utf16("Bahnschrift"))))
		ovFontSize = ovCur.size
	}
	old, _, _ := pSelectObject.Call(hdc, ovFont)
	defer pSelectObject.Call(hdc, old)
	pSetBkMode.Call(hdc, 1) // transparent
	ovMu.Lock()
	segs := ovSegs
	ovMu.Unlock()
	pad := int32(px * 0.7 * sc)
	x := pad
	widths := make([]int32, len(segs))
	var sz struct{ CX, CY int32 }
	h0 := int32(px * 1.2 * sc)
	for i, s := range segs {
		p, _ := windows.UTF16FromString(s.text)
		pGetTextExtent.Call(hdc, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1), uintptr(unsafe.Pointer(&sz)))
		widths[i] = sz.CX
		if sz.CY > h0 {
			h0 = sz.CY
		}
	}
	total := pad
	for _, w := range widths {
		total += w
	}
	total += pad
	height := h0 + int32(px*0.6*sc)
	// panel
	brush, _, _ := pCreateSolidBrush.Call(rgb(14, 15, 20))
	pen, _, _ := pCreatePen.Call(0, uintptr(int32(math.Max(1, sc))), rgb(255, 190, 30))
	ob, _, _ := pSelectObject.Call(hdc, brush)
	op, _, _ := pSelectObject.Call(hdc, pen)
	pRoundRect.Call(hdc, 0, 0, uintptr(total), uintptr(height), uintptr(int32(px*0.6*sc)), uintptr(int32(px*0.6*sc)))
	pSelectObject.Call(hdc, ob)
	pSelectObject.Call(hdc, op)
	pDeleteObject.Call(brush)
	pDeleteObject.Call(pen)
	y := (height - h0) / 2
	for i, s := range segs {
		pSetTextColor.Call(hdc, s.color)
		p, _ := windows.UTF16FromString(s.text)
		pTextOutW.Call(hdc, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)-1))
		x += widths[i]
	}
	if total != ovWidth || height != ovLastH {
		ovWidth, ovLastH = total, height
		go ovPost(wmApp+2, 0) // resize to fit the text
	}
}

var ovLastH int32

func ovPlace() {
	if ovHwnd == 0 {
		return
	}
	c := readConfig()
	corner := cfgStr(c, "overlayCorner")
	if corner == "" {
		corner = "bl"
	}
	fg, _, _ := pGetForeground.Call()
	mon, _, _ := pMonitorFromWindow.Call(fg, 1) // MONITOR_DEFAULTTOPRIMARY
	var mi monitorInfo
	mi.Size = uint32(unsafe.Sizeof(mi))
	pGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi)))
	sc := ovScale()
	w, h := ovWidth, ovLastH
	if w == 0 {
		w = int32(300 * sc)
	}
	if h == 0 {
		h = int32(22 * sc)
	}
	m := int32(12 * sc)
	x, y := mi.Monitor.L+m, mi.Monitor.T+m
	switch corner {
	case "tr":
		x = mi.Monitor.R - w - m
	case "bl":
		y = mi.Monitor.B - h - int32(34*sc)
	case "br":
		x, y = mi.Monitor.R-w-m, mi.Monitor.B-h-int32(34*sc)
	case "tc":
		x = mi.Monitor.L + (mi.Monitor.R-mi.Monitor.L-w)/2
		y = mi.Monitor.T + int32(78*sc)
	}
	pSetWindowPos.Call(ovHwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(w), uintptr(h), swpNoActivate)
}

func ovProc(h, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmPaint:
		ovPaint(h)
		return 0
	case wmTimer:
		ovMu.Lock()
		vis := ovVisible
		ovMu.Unlock()
		if vis {
			segs := buildSegments()
			ovMu.Lock()
			ovSegs = segs
			ovMu.Unlock()
			pInvalidateRect.Call(h, 0, 1)
			ovPlace() // follow the game's monitor and stay on top
		}
		return 0
	case wmApp + 1: // show / hide
		if wp == 1 {
			ovSegs = buildSegments()
			ovPlace()
			pShowWindow.Call(h, swShowNA)
		} else {
			pShowWindow.Call(h, swHide)
		}
		return 0
	case wmApp + 2:
		ovMu.Lock()
		vis := ovVisible
		ovMu.Unlock()
		if vis && lp == 1 {
			segs := buildSegments()
			ovMu.Lock()
			ovSegs = segs
			ovMu.Unlock()
			pInvalidateRect.Call(h, 0, 1)
		}
		ovPlace()
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(h, msg, wp, lp)
	return r
}

func ovPost(msg, wp uintptr) {
	if ovHwnd != 0 {
		pPostMessageW.Call(ovHwnd, msg, wp, 0)
	}
}

// overlayThread creates the overlay window and runs its own message loop.
func overlayThread() {
	runtime.LockOSThread()
	gpuInit()
	cpuPercent()
	inst := windows.Handle(0)
	_ = windows.GetModuleHandleEx(0, nil, &inst)
	cls := utf16("ROSOptimizerOverlay")
	wc := wndClassEx{WndProc: windows.NewCallback(ovProc), Instance: inst, ClassName: cls}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	ex := uintptr(wsExLayered | wsExTransparent | wsExTopmost | wsExToolWindow | wsExNoActivate)
	h, _, _ := pCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(utf16("ROS Optimizer overlay"))),
		uintptr(wsPopup), 0, 0, 520, 30, 0, 0, uintptr(inst), 0)
	if h == 0 {
		logf("ERROR", "overlay window could not be created")
		return
	}
	ovHwnd = h
	pSetLayeredAttrs.Call(h, keyColor, 235, 0x1|0x2) // LWA_COLORKEY | LWA_ALPHA
	pSetTimer.Call(h, 1, 1000, 0)
	var m winMsg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

// overlayApply shows or hides the overlay from the saved settings and whether the game runs.
var ovManual bool // shown with the hotkey outside a game

func overlayApply(gameOn bool) {
	c := readConfig()
	want := cfgBool(c, "overlayOn") && (cfgBool(c, "overlayAlways") || gameOn || ovManual)
	ovMu.Lock()
	changed := want != ovVisible
	ovVisible = want
	ovMu.Unlock()
	if changed {
		v := uintptr(0)
		if want {
			v = 1
		}
		ovPost(wmApp+1, v)
	}
}

// Ctrl+Shift+H
func toggleOverlay() {
	c := readConfig()
	ovMu.Lock()
	vis := ovVisible
	ovMu.Unlock()
	if vis {
		c["overlayOn"], ovManual = false, false
	} else {
		c["overlayOn"], ovManual = true, true
	}
	writeConfig(c)
	overlayApply(gameWasOn)
	eval("window.hostConfigChanged && window.hostConfigChanged()")
}
