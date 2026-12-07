//go:build windows

// ROS Optimizer (lite) - native Windows host: WebView2 window + tray + auto mode + self-installer.
package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/systray"
	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const AppVersion = "2.7.3"

// UpdateURL: a JSON file {"version":"x.y.z","url":"https://...","notes":"..."}; empty = no update check.
var UpdateURL = "https://raw.githubusercontent.com/JhnPUL/RROptimizer/main/latest.json"

//go:embed ui assets engine
var files embed.FS

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	pShowWindow      = user32.NewProc("ShowWindow")
	pSetWindowLongW  = user32.NewProc("SetWindowLongPtrW")
	pGetWindowLongW  = user32.NewProc("GetWindowLongPtrW")
	pSetWindowPos    = user32.NewProc("SetWindowPos")
	pReleaseCapture  = user32.NewProc("ReleaseCapture")
	pSendMessageW    = user32.NewProc("SendMessageW")
	pPostMessageW    = user32.NewProc("PostMessageW")
	pRegisterHotKey  = user32.NewProc("RegisterHotKey")
	pSetForeground   = user32.NewProc("SetForegroundWindow")
	pIsWindowVisible = user32.NewProc("IsWindowVisible")
	pIsIconic        = user32.NewProc("IsIconic")
	pGetDpiForWindow = user32.NewProc("GetDpiForWindow")
	pGetSystemMetric = user32.NewProc("GetSystemMetrics")
	pLoadImageW      = user32.NewProc("LoadImageW")
	pFindWindowW     = user32.NewProc("FindWindowW")
	pMessageBoxW     = user32.NewProc("MessageBoxW")
	pGetForeground   = user32.NewProc("GetForegroundWindow")
	dwmapi           = windows.NewLazySystemDLL("dwmapi.dll")
	pDwmExtendFrame  = dwmapi.NewProc("DwmExtendFrameIntoClientArea")
)

const (
	gwlStyle      = ^uintptr(15) // -16
	wsPopup       = 0x80000000
	wsVisible     = 0x10000000
	wsSysMenu     = 0x00080000
	wsMinimizeBox = 0x00020000
	wsThickFrame  = 0x00040000
	swHide        = 0
	swShow        = 5
	swMinimize    = 6
	swRestore     = 9
	wmClose       = 0x0010
	wmHotkey      = 0x0312
	wmSetIcon     = 0x0080
	wmNcLButton   = 0x00A1
	wmNcCalcSize  = 0x0083
	wmUser        = 0x0400
	htCaption     = 2
	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpFrame      = 0x0020
	swpNoZ        = 0x0004
	mbYesNo       = 0x04
	mbIconQ       = 0x20
	mbIconInfo    = 0x40
	mbIconWarn    = 0x30
	idYes         = 6
	windowTitle   = "ROS Optimizer"
	baseW, baseH  = 1180, 720
)

var (
	w        webview.WebView
	hwnd     uintptr
	dataDir  string
	cfgMu    sync.Mutex
	quitting bool
	enginePS string
)

// ---------------- small helpers ----------------
func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func msgBox(text, title string, flags uintptr) int {
	r, _, _ := pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16(text))), uintptr(unsafe.Pointer(utf16(title))), flags)
	return int(r)
}

func hiddenCmd(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return c
}

func shellOpen(file, args, dir string) error {
	return windows.ShellExecute(0, utf16("open"), utf16(file), utf16(args), utf16(dir), swShow)
}

func eval(js string) {
	if w == nil {
		return
	}
	w.Dispatch(func() { w.Eval(js) })
}

func jsLog(msg string, cls string) {
	b, _ := json.Marshal(msg)
	c, _ := json.Marshal(cls)
	eval(fmt.Sprintf("window.hostLog && window.hostLog(%s,%s)", b, c))
}

// ---------------- config ----------------
func cfgPath() string { return filepath.Join(dataDir, "config.json") }

func readConfig() map[string]interface{} {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	m := map[string]interface{}{}
	if b, err := os.ReadFile(cfgPath()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func writeConfig(m map[string]interface{}) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	b, _ := json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(cfgPath(), b, 0644)
}

func cfgBool(m map[string]interface{}, k string) bool  { v, _ := m[k].(bool); return v }
func cfgStr(m map[string]interface{}, k string) string { v, _ := m[k].(string); return v }

var jsonMarker = []byte("@@JSON@@")

// ---------------- processes ----------------
func runningNames() map[string]bool {
	res := map[string]bool{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return res
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		res[strings.ToLower(windows.UTF16ToString(pe.ExeFile[:]))] = true
	}
	return res
}

// ---------------- ping ----------------
var (
	pingMode = "tcp"
	tcpFails = 0
	icmpRe   = regexp.MustCompile(`[=<]\s*(\d+)\s*ms`)
)

func ping(host string, port float64) interface{} {
	if host == "" {
		return nil
	}
	if pingMode == "tcp" {
		p := int(port)
		if p == 0 {
			p = 80
		}
		t0 := time.Now()
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(p)), 1500*time.Millisecond)
		if err == nil {
			ms := float64(time.Since(t0).Microseconds()) / 1000
			c.Close()
			tcpFails = 0
			return map[string]interface{}{"ms": ms, "via": "tcp"}
		}
		tcpFails++
		if tcpFails >= 3 {
			pingMode = "icmp"
		}
	}
	out, _ := hiddenCmd("ping", "-n", "1", "-w", "1500", host).Output()
	if m := icmpRe.FindSubmatch(out); m != nil {
		var ms float64
		fmt.Sscan(string(m[1]), &ms)
		return map[string]interface{}{"ms": ms, "via": "icmp"}
	}
	return map[string]interface{}{"ms": nil, "via": "icmp"}
}

// ---------------- window ----------------
func dpiScale() float64 {
	if pGetDpiForWindow.Find() == nil && hwnd != 0 {
		if d, _, _ := pGetDpiForWindow.Call(hwnd); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

var (
	pGetWindowRect = user32.NewProc("GetWindowRect")
	winMax         bool
	winNormal      [4]int32 // x, y, w, h before maximize
)

// workArea: the usable part of the screen the window is on (without the taskbar), in pixels.
func workArea() (x, y, w, h int) {
	type rect struct{ L, T, R, B int32 }
	var mi struct {
		Size          uint32
		Monitor, Work rect
		Flags         uint32
	}
	mi.Size = uint32(unsafe.Sizeof(mi))
	mon, _, _ := pMonitorFromWindow.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
	if r, _, _ := pGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); r != 0 {
		return int(mi.Work.L), int(mi.Work.T), int(mi.Work.R - mi.Work.L), int(mi.Work.B - mi.Work.T)
	}
	sw, _, _ := pGetSystemMetric.Call(0)
	sh, _, _ := pGetSystemMetric.Call(1)
	return 0, 0, int(sw), int(sh) - 48
}

// fitWindow sizes the window to the screen and zooms the page so the layout always
// sees its normal 1180x720 size - on 1366x768, 125-150% scaling, 4K, anything.
func fitWindow(maximize bool) {
	s := dpiScale()
	wx, wy, ww, wh := workArea()
	baseWpx, baseHpx := float64(baseW)*s, float64(baseH)*s
	var x, y, cw, ch int
	var zoom float64
	if maximize {
		x, y, cw, ch = wx, wy, ww, wh
		zoom = math.Min(float64(ww)/baseWpx, float64(wh)/baseHpx)
	} else {
		f := math.Min(1, math.Min(float64(ww)*0.96/baseWpx, float64(wh)*0.96/baseHpx))
		cw, ch = int(baseWpx*f), int(baseHpx*f)
		x, y = wx+(ww-cw)/2, wy+(wh-ch)/2
		zoom = f
	}
	zoom = math.Max(0.5, math.Min(zoom, 2))
	pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(cw), uintptr(ch), swpNoZ|swpFrame)
	if w != nil {
		webview.SetZoom(w, zoom)
	}
	winMax = maximize
	logf("INFO", "window %dx%d at %.0f%% scaling, zoom %.2f (screen %dx%d)", cw, ch, s*100, zoom, ww, wh)
}

// fitWindowKeepPos: re-size for the current screen but keep the window where the user dragged it.
func fitWindowKeepPos() {
	if winMax {
		fitWindow(true)
		return
	}
	var r struct{ L, T, R, B int32 }
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	fitWindow(false)
	var n struct{ L, T, R, B int32 }
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&n)))
	wx, wy, ww, wh := workArea()
	x := int(math.Max(float64(wx), math.Min(float64(r.L), float64(wx+ww-int(n.R-n.L)))))
	y := int(math.Max(float64(wy), math.Min(float64(r.T), float64(wy+wh-int(n.B-n.T)))))
	pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, swpNoZ|0x0001) // SWP_NOSIZE
}

func toggleMaximize() {
	if winMax {
		fitWindow(false)
		if winNormal[2] > 0 { // put it back where the user had it
			pSetWindowPos.Call(hwnd, 0, uintptr(winNormal[0]), uintptr(winNormal[1]), uintptr(winNormal[2]), uintptr(winNormal[3]), swpNoZ|swpFrame)
		}
		eval("document.body.classList.remove('maxed')")
		return
	}
	var r struct{ L, T, R, B int32 }
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	winNormal = [4]int32{r.L, r.T, r.R - r.L, r.B - r.T}
	fitWindow(true)
	eval("document.body.classList.add('maxed')")
}

func makeFrameless() {
	style := uintptr(wsPopup | wsVisible | wsSysMenu | wsMinimizeBox)
	pSetWindowLongW.Call(hwnd, gwlStyle, style)
	fitWindow(false)
	// soft shadow around the borderless window
	if pDwmExtendFrame.Find() == nil {
		margins := [4]int32{1, 1, 1, 1}
		pDwmExtendFrame.Call(hwnd, uintptr(unsafe.Pointer(&margins)))
	}
}

func setWindowIcon() {
	ico := filepath.Join(dataDir, "icon.ico")
	h, _, _ := pLoadImageW.Call(0, uintptr(unsafe.Pointer(utf16(ico))), 1, 0, 0, 0x10|0x40) // IMAGE_ICON, LR_LOADFROMFILE|LR_DEFAULTSIZE
	if h != 0 {
		pSendMessageW.Call(hwnd, wmSetIcon, 0, h)
		pSendMessageW.Call(hwnd, wmSetIcon, 1, h)
	}
}

func showWindow() {
	if hwnd == 0 {
		return
	}
	if v, _, _ := pIsIconic.Call(hwnd); v != 0 {
		pShowWindow.Call(hwnd, swRestore)
	} else {
		pShowWindow.Call(hwnd, swShow)
	}
	pSetForeground.Call(hwnd)
	eval("window.hostShown && window.hostShown()")
}

func hideWindow() { pShowWindow.Call(hwnd, swHide) }

func toggleWindow() {
	vis, _, _ := pIsWindowVisible.Call(hwnd)
	ic, _, _ := pIsIconic.Call(hwnd)
	fg, _, _ := pGetForeground.Call()
	if vis != 0 && ic == 0 && fg == hwnd {
		if cfgBool(readConfig(), "trayOnClose") {
			hideWindow()
		} else {
			pShowWindow.Call(hwnd, swMinimize)
		}
		return
	}
	showWindow()
}

func quitApp() {
	quitting = true
	systray.Quit()
	if w != nil {
		w.Dispatch(func() { w.Terminate() })
	}
}

// ---------------- auto mode ----------------
var (
	autoMu      sync.Mutex
	gameWasOn   bool
	launcherWas bool
)

func boostNow(reason string) {
	c := readConfig()
	t, _ := c["toggles"].(map[string]interface{})
	b := func(k string) bool { v, _ := t[k].(bool); return v }
	closeList, _ := c["close"].([]interface{})
	r := runEngine("optimize", map[string]interface{}{
		"gameExe": cfgStr(c, "gameExe"), "gpu": b("gpu"), "power": b("power"), "gamebar": b("gamebar"),
		"gamemode": b("gamemode"), "fso": b("fso"), "temp": false, "pcores": b("pcores"),
		"wifi": b("wifi"), "downloaders": b("downloaders"), "close": closeList,
		"timer": b("timer"), "memclean": b("memclean"), "pausebg": b("pausebg"), "cpumax": b("cpumax"), "allowAdmin": false,
	})
	if m, ok := r.(map[string]interface{}); ok && m["ok"] == true {
		recordBoost(true)
		jsLog(reason+": boost applied.", "ok")
		if lines, ok := m["log"].([]interface{}); ok {
			for _, l := range lines {
				jsLog(fmt.Sprint(l), "ok")
			}
		}
		systray.SetTooltip("ROS Optimizer - boosted")
	} else {
		jsLog(reason+": boost failed.", "err")
	}
	eval("window.hostRefresh && window.hostRefresh()")
}

func autoWatch() {
	for !quitting {
		time.Sleep(3 * time.Second)
		c := readConfig()
		exe := cfgStr(c, "gameExe")
		if exe == "" {
			overlayApply(false)
			continue
		}
		names := runningNames()
		on := names[strings.ToLower(filepath.Base(exe))]
		overlayApply(on)
		perfTick(c, on)
		autoMu.Lock()
		was := gameWasOn
		gameWasOn = on
		autoMu.Unlock()
		if !on && was {
			go func() { // crash guard: did the game crash instead of closing normally?
				time.Sleep(4 * time.Second)
				if cr := recentCrash(); cr != nil {
					logf("WARN", "game crashed: %v %v", cr["code"], cr["hint"])
					b, _ := json.Marshal(cr)
					systray.SetTooltip("ROS Optimizer - the game crashed")
					eval(fmt.Sprintf("window.hostCrash && window.hostCrash(%s)", b))
					showWindow()
				}
			}()
		}
		if !cfgBool(c, "autoMode") {
			continue
		}
		if on && !was {
			jsLog("Auto mode: ROS started.", "ok")
			logf("INFO", "auto mode: game started, boosting")
			boostNow("Auto mode")
			if cfgBool(c, "priority") {
				t, _ := c["toggles"].(map[string]interface{})
				pc, _ := t["pcores"].(bool)
				runEngine("priority", map[string]interface{}{"gameExe": exe, "pcores": pc})
				jsLog("Auto mode: game priority set.", "ok")
			}
		}
		if !on && was {
			runEngine("relax", nil)
			recordBoost(false)
			jsLog("Auto mode: ROS closed - power plan and Wi-Fi back to normal.", "ok")
			systray.SetTooltip("ROS Optimizer - waiting for ROS")
			eval("window.hostRefresh && window.hostRefresh()")
		}
	}
}

// ---------------- start with Windows ----------------
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func setAutoStart(on bool) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	if on {
		exe, _ := os.Executable()
		return k.SetStringValue("ROS Optimizer", fmt.Sprintf("\"%s\" --tray", exe)) == nil
	}
	_ = k.DeleteValue("ROS Optimizer")
	return true
}

func getAutoStart() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("ROS Optimizer")
	return err == nil
}

// ---------------- update check ----------------
func checkUpdate() interface{} {
	if UpdateURL == "" {
		return map[string]interface{}{"enabled": false, "current": AppVersion}
	}
	cl := http.Client{Timeout: 8 * time.Second}
	resp, err := cl.Get(UpdateURL)
	if err != nil {
		return map[string]interface{}{"enabled": true, "current": AppVersion, "error": "Could not reach the update server."}
	}
	defer resp.Body.Close()
	var info struct {
		Version string `json:"version"`
		URL     string `json:"url"`
		Notes   string `json:"notes"`
	}
	if json.NewDecoder(resp.Body).Decode(&info) != nil || info.Version == "" {
		return map[string]interface{}{"enabled": true, "current": AppVersion, "error": "Update info is unreadable."}
	}
	return map[string]interface{}{"enabled": true, "current": AppVersion, "latest": info.Version, "url": info.URL, "notes": info.Notes, "newer": newerVersion(info.Version, AppVersion)}
}

func newerVersion(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			fmt.Sscan(pa[i], &x)
		}
		if i < len(pb) {
			fmt.Sscan(pb[i], &y)
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// ---------------- pick file ----------------
func pickExe(title string) interface{} {
	ps := `Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.OpenFileDialog; $d.Filter = 'Programs (*.exe)|*.exe'; $d.Title = $env:ROSOPT_TITLE; if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.FileName) }`
	c := hiddenCmd("powershell.exe", "-NoProfile", "-STA", "-Command", ps)
	c.Env = append(os.Environ(), "ROSOPT_TITLE="+title)
	out, _ := c.Output()
	p := strings.TrimSpace(string(out))
	if p == "" {
		return nil
	}
	return p
}

func fileDialog(save bool, name string) interface{} {
	kind := "OpenFileDialog"
	if save {
		kind = "SaveFileDialog"
	}
	ps := `Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.` + kind + `; $d.Filter = 'ROS settings profile (*.rosprofile)|*.rosprofile'; $d.FileName = $env:ROSOPT_NAME; $d.InitialDirectory = [Environment]::GetFolderPath('Desktop'); if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.FileName) }`
	c := hiddenCmd("powershell.exe", "-NoProfile", "-STA", "-Command", ps)
	c.Env = append(os.Environ(), "ROSOPT_NAME="+name)
	out, _ := c.Output()
	p := strings.TrimSpace(string(out))
	if p == "" {
		return nil
	}
	return p
}

// ---------------- main ----------------
func main() {
	runtime.LockOSThread()
	args := strings.Join(os.Args[1:], " ")

	// NVIDIA helper process: does its job and exits (no window, no single-instance check)
	if len(os.Args) == 6 && os.Args[1] == "--nvtool" {
		nvToolMain(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
		return
	}

	if strings.Contains(args, "--uninstall") {
		uninstall()
		return
	}

	if maybeInstall() {
		return
	}

	// one copy at a time: a second start just shows the first window
	mx, err := windows.CreateMutex(nil, false, utf16("ROSOptimizerLiteMutex"))
	if strings.Contains(args, "--updated") { // after an update the old copy may still be closing
		for i := 0; i < 40 && errors.Is(err, windows.ERROR_ALREADY_EXISTS); i++ {
			windows.CloseHandle(mx)
			time.Sleep(250 * time.Millisecond)
			mx, err = windows.CreateMutex(nil, false, utf16("ROSOptimizerLiteMutex"))
		}
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h, _, _ := pFindWindowW.Call(uintptr(unsafe.Pointer(utf16("webview"))), uintptr(unsafe.Pointer(utf16(windowTitle)))); h != 0 {
			pShowWindow.Call(h, swRestore)
			pShowWindow.Call(h, swShow)
			pSetForeground.Call(h)
		}
		return
	}

	dataDir = filepath.Join(os.Getenv("LOCALAPPDATA"), "ROS-Optimizer")
	_ = os.MkdirAll(dataDir, 0755)
	// bring settings over from v1.x (Electron build)
	if _, err := os.Stat(cfgPath()); err != nil {
		if b, err := os.ReadFile(filepath.Join(os.Getenv("APPDATA"), "ROS Optimizer", "config.json")); err == nil {
			_ = os.WriteFile(cfgPath(), b, 0644)
		}
	}
	if b, err := files.ReadFile("engine/engine.ps1"); err == nil {
		enginePS = filepath.Join(dataDir, "engine.ps1")
		_ = os.WriteFile(enginePS, b, 0644)
	}
	if b, err := files.ReadFile("assets/icon.ico"); err == nil {
		_ = os.WriteFile(filepath.Join(dataDir, "icon.ico"), b, 0644)
	}
	exePath, _ := os.Executable()
	logf("INFO", "ROS Optimizer %s started (%s)", AppVersion, exePath)
	go runEngine("hello", nil) // warm up the engine while the window loads

	// UI served from memory on a private local port
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		msgBox("Could not start the optimizer UI.", windowTitle, mbIconWarn)
		return
	}
	for ext, t := range map[string]string{".js": "text/javascript", ".css": "text/css", ".html": "text/html; charset=utf-8", ".png": "image/png", ".ico": "image/x-icon"} {
		_ = mime.AddExtensionType(ext, t)
	}
	sub, _ := fs.Sub(files, ".")
	go http.Serve(ln, http.FileServer(http.FS(sub)))
	url := fmt.Sprintf("http://%s/ui/index.html", ln.Addr().String())

	w = webview.NewWithOptions(webview.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  filepath.Join(dataDir, "webview"),
		WindowOptions: webview.WindowOptions{
			Title: windowTitle, Width: baseW, Height: baseH, Center: true,
		},
	})
	if w == nil {
		if msgBox("ROS Optimizer needs the Microsoft Edge WebView2 Runtime, which is missing on this PC.\n\nOpen the download page now?", windowTitle, mbYesNo|mbIconWarn) == idYes {
			_ = shellOpen("https://developer.microsoft.com/microsoft-edge/webview2/", "", "")
		}
		return
	}
	defer w.Destroy()
	hwnd = uintptr(w.Window())
	makeFrameless()
	setWindowIcon()

	// window messages: hotkey + close button
	webview.MessageHook = func(h, msg, wp, lp uintptr) (uintptr, bool) {
		if h != hwnd {
			return 0, false
		}
		switch msg {
		case 0x00A3: // WM_NCLBUTTONDBLCLK on the top bar = maximize / restore
			if wp == htCaption {
				toggleMaximize()
				return 0, true
			}
		case 0x02E0: // WM_DPICHANGED: moved to a screen with other scaling - refit to it
			go func() { time.Sleep(50 * time.Millisecond); w.Dispatch(func() { fitWindowKeepPos() }) }()
			return 0, true
		case wmHotkey:
			if wp == 2 {
				go toggleOverlay()
			} else {
				toggleWindow()
			}
			return 0, true
		case wmClose:
			if !quitting && cfgBool(readConfig(), "trayOnClose") {
				hideWindow()
				return 0, true
			}
			quitting = true
			systray.Quit()
		}
		return 0, false
	}
	pRegisterHotKey.Call(hwnd, 1, 0x0002|0x0004|0x4000, 'O') // Ctrl+Shift+O, no repeat
	pRegisterHotKey.Call(hwnd, 2, 0x0002|0x0004|0x4000, 'H') // Ctrl+Shift+H: overlay

	bind()

	// tray icon
	go func() {
		runtime.LockOSThread()
		systray.Run(trayReady, func() {})
	}()
	go autoWatch()
	go overlayThread()
	go overlayPinger()
	go cleanupOldExe()
	go livePerfLoop()
	go autoUpdateLoop()
	justUpdated = strings.Contains(args, "--updated")

	if strings.Contains(args, "--tray") {
		hideWindow()
	}
	w.Navigate(url)
	w.Run()
	quitting = true
	systray.Quit()
	timerBoost(false)
	stopEngines()
	logf("INFO", "ROS Optimizer closed")
}

func trayReady() {
	if b, err := files.ReadFile("assets/icon.ico"); err == nil {
		systray.SetIcon(b)
	}
	systray.SetTooltip("ROS Optimizer")
	systray.SetOnTapped(func() { showWindow() })
	mOpen := systray.AddMenuItem("Open ROS Optimizer", "")
	mBoost := systray.AddMenuItem("Boost now", "")
	mAuto := systray.AddMenuItemCheckbox("Auto mode", "Boost when ROS starts", cfgBool(readConfig(), "autoMode"))
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Quit", "")
	for {
		select {
		case <-mOpen.ClickedCh:
			showWindow()
		case <-mBoost.ClickedCh:
			go boostNow("Tray")
		case <-mAuto.ClickedCh:
			c := readConfig()
			on := !cfgBool(c, "autoMode")
			c["autoMode"] = on
			writeConfig(c)
			if on {
				mAuto.Check()
			} else {
				mAuto.Uncheck()
			}
			eval("window.hostConfigChanged && window.hostConfigChanged()")
		case <-mQuit.ClickedCh:
			quitApp()
			return
		}
	}
}

func bind() {
	w.Bind("go_engine", func(action string, data interface{}) interface{} {
		r := runEngine(action, data)
		if m, ok := r.(map[string]interface{}); ok && m["ok"] == true {
			switch action {
			case "optimize":
				recordBoost(true)
			case "undo", "relax":
				recordBoost(false)
			}
		}
		return r
	})
	w.Bind("go_getConfig", func() map[string]interface{} { return readConfig() })
	w.Bind("go_setConfig", func(m map[string]interface{}) bool { writeConfig(m); return true })
	w.Bind("ui_win", func(cmd string) bool {
		switch cmd {
		case "min":
			pShowWindow.Call(hwnd, swMinimize)
		case "max":
			toggleMaximize()
		case "close":
			pPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
		return true
	})
	w.Bind("ui_drag", func() bool {
		pReleaseCapture.Call()
		pPostMessageW.Call(hwnd, wmNcLButton, htCaption, 0)
		return true
	})
	w.Bind("go_pickExe", pickExe)
	w.Bind("go_showFile", func(p string) bool { _ = hiddenCmd("explorer.exe", "/select,", p).Start(); return true })
	w.Bind("go_launch", func(exe string) map[string]interface{} {
		if _, err := os.Stat(exe); err != nil {
			return map[string]interface{}{"ok": false, "msg": "Launcher not found."}
		}
		if err := shellOpen(exe, "", filepath.Dir(exe)); err != nil {
			return map[string]interface{}{"ok": false, "msg": err.Error()}
		}
		go launchWatch(time.Now())
		return map[string]interface{}{"ok": true}
	})
	w.Bind("go_minimize", func() bool { pShowWindow.Call(hwnd, swMinimize); return true })
	w.Bind("go_onTop", func(on bool) bool {
		z := ^uintptr(1) // HWND_NOTOPMOST (-2)
		if on {
			z = ^uintptr(0) // HWND_TOPMOST (-1)
		}
		pSetWindowPos.Call(hwnd, z, 0, 0, 0, 0, swpNoMove|swpNoSize)
		return on
	})
	w.Bind("go_running", func(exes []string) map[string]bool {
		names := runningNames()
		res := map[string]bool{}
		for _, p := range exes {
			if p != "" {
				res[p] = names[strings.ToLower(filepath.Base(p))]
			}
		}
		return res
	})
	w.Bind("go_ping", ping)
	w.Bind("go_setAutoStart", setAutoStart)
	w.Bind("go_getAutoStart", getAutoStart)
	w.Bind("go_checkUpdate", checkUpdate)
	w.Bind("go_applyUpdate", applyUpdate)
	w.Bind("go_detectNative", nativeDetect)
	w.Bind("go_lastBoost", lastBoost)
	w.Bind("go_nvidia", func(mode, gameExe string) map[string]interface{} {
		if mode != "status" && mode != "apply" && mode != "restore" {
			return map[string]interface{}{"ok": false}
		}
		return runNvTool(mode, gameExe)
	})
	w.Bind("go_openUrl", func(u string) bool {
		if strings.HasPrefix(u, "https://") {
			_ = shellOpen(u, "", "")
		}
		return true
	})
	w.Bind("go_appInfo", func() map[string]interface{} {
		exe, _ := os.Executable()
		return map[string]interface{}{"version": AppVersion, "exe": exe, "installed": isInstalledCopy(exe), "lite": true, "justUpdated": justUpdated}
	})
	w.Bind("go_quit", func() bool { quitApp(); return true })
	w.Bind("go_matchReport", matchReport)
	w.Bind("go_overlayApply", func() bool {
		overlayApply(gameWasOn)
		if ovHwnd != 0 {
			pPostMessageW.Call(ovHwnd, wmApp+2, 0, 1) // redraw with the new look
		}
		return true
	})
	w.Bind("go_log", func(level, msg string) bool { logf(level, "UI: %s", msg); return true })
	w.Bind("go_logTail", func(n int) string { return logTail(n) })
	w.Bind("go_saveReport", func(name, text string) interface{} {
		p := filepath.Join(desktopDir(), name)
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(text, "\n", "\r\n")), 0644); err != nil {
			return map[string]interface{}{"ok": false, "msg": err.Error()}
		}
		_ = hiddenCmd("explorer.exe", "/select,", p).Start()
		return map[string]interface{}{"ok": true, "path": p}
	})
	w.Bind("go_openLogs", func() bool { _ = shellOpen(filepath.Dir(logPath()), "", ""); return true })
	w.Bind("go_crashes", crashes)
	w.Bind("go_pickSave", func(name string) interface{} { return fileDialog(true, name) })
	w.Bind("go_pickOpen", func() interface{} { return fileDialog(false, "") })
}

// launchWatch: for 3 minutes after PLAY, catch a game that crashes while starting
// (too fast for the normal crash guard to see it running).
func launchWatch(start time.Time) {
	for i := 0; i < 36; i++ {
		time.Sleep(5 * time.Second)
		cr := recentCrash()
		if cr == nil {
			continue
		}
		if u, ok := cr["unix"].(float64); !ok || int64(u) < start.Unix()-5 {
			continue
		}
		if gameWasOn {
			return // the normal crash guard handles crashes after the game was up
		}
		logf("WARN", "game failed to start: %v %v", cr["code"], cr["hint"])
		cr["atStart"] = true
		b, _ := json.Marshal(cr)
		eval(fmt.Sprintf("window.hostCrash && window.hostCrash(%s)", b))
		showWindow()
		return
	}
}
