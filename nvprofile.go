//go:build windows

// NVIDIA driver profile for ROS (ros64.exe): "Prefer maximum performance" + "Threaded optimization".
// Runs in a separate helper process (this exe with --nvtool) so a stuck or crashing NVIDIA
// driver can only take down the helper, never the optimizer. The parent waits with a time limit.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	u16 "unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ids and layouts from NVIDIA's nvapi.h / nvapi_interface.h / NvApiDriverSettings.h
const (
	nvInitialize          = 0x0150e828
	nvUnload              = 0xd22bdd7e
	nvDrsCreateSession    = 0x0694d52e
	nvDrsDestroySession   = 0xdad9cff8
	nvDrsLoadSettings     = 0x375dbd6b
	nvDrsSaveSettings     = 0xfcbc7e14
	nvDrsCreateProfile    = 0xcc176068
	nvDrsDeleteProfile    = 0x17093206
	nvDrsFindProfile      = 0x7e4a9a0b
	nvDrsCreateApp        = 0x4347a9de
	nvDrsFindApp          = 0xeee566b2
	nvDrsSetSetting       = 0x577dd202
	nvDrsGetSetting       = 0x73bf8338
	nvDrsDeleteSetting    = 0xe4a26362
	nvErrIncompatible     = -9
	nvErrPrivilege        = -137
	nvErrSettingNotFound  = -160
	nvErrProfileNotFound  = -163
	nvErrExeNotFound      = -166
	nvStr                 = 2048 * 2 // NvAPI_UnicodeString bytes
	nvSettingPState       = 0x1057EB71
	nvPStatePreferMax     = 1
	nvSettingThreadCtl    = 0x20C1221E
	nvThreadOn            = 1
	nvProfileName         = "ROS Optimizer - Rules of Survival"
	nvToolTimeout         = 25 * time.Second
)

var nvWanted = []struct {
	ID, Val uint32
	Name    string
}{{nvSettingPState, nvPStatePreferMax, "Prefer maximum performance"}, {nvSettingThreadCtl, nvThreadOn, "Threaded optimization"}}

type nvSaved struct {
	Created bool          `json:"created"`
	Profile string        `json:"profile"`
	Items   []nvSavedItem `json:"items"`
}
type nvSavedItem struct {
	ID      uint32 `json:"id"`
	HadUser bool   `json:"hadUser"`
	Old     uint32 `json:"old"`
}

type nvapi struct {
	q       uintptr
	session uintptr
	setSize int // 12328 (newer layout) or 12320 (older drivers)
}

func nvPtr(id uint32, q uintptr) uintptr {
	r, _, _ := syscall.SyscallN(q, uintptr(id))
	return r
}

func (n *nvapi) call(id uint32, args ...uintptr) int32 {
	f := nvPtr(id, n.q)
	if f == 0 {
		return -3 // NVAPI_NO_IMPLEMENTATION
	}
	r, _, _ := syscall.SyscallN(f, args...)
	return int32(r)
}

func nvOpen() (*nvapi, error) {
	dll := windows.NewLazySystemDLL("nvapi64.dll")
	if dll.Load() != nil {
		return nil, errors.New("no NVIDIA driver on this PC")
	}
	qp := dll.NewProc("nvapi_QueryInterface")
	if qp.Find() != nil {
		return nil, errors.New("NVIDIA driver is missing its interface")
	}
	n := &nvapi{q: qp.Addr(), setSize: 12328}
	if r := n.call(nvInitialize); r != 0 {
		return nil, fmt.Errorf("NVIDIA driver did not start (code %d)", r)
	}
	if r := n.call(nvDrsCreateSession, uintptr(unsafe.Pointer(&n.session))); r != 0 {
		return nil, fmt.Errorf("NVIDIA settings could not open (code %d)", r)
	}
	if r := n.call(nvDrsLoadSettings, n.session); r != 0 {
		n.close()
		return nil, fmt.Errorf("NVIDIA settings could not load (code %d)", r)
	}
	return n, nil
}

func (n *nvapi) close() {
	if n.session != 0 {
		n.call(nvDrsDestroySession, n.session)
	}
	n.call(nvUnload)
}

func putWStr(b []byte, off int, s string) {
	u := u16.Encode([]rune(s))
	for i, c := range u {
		if i >= 2047 {
			break
		}
		b[off+i*2], b[off+i*2+1] = byte(c), byte(c>>8)
	}
}
func getWStr(b []byte, off int) string {
	var u []uint16
	for i := 0; i < 2048; i++ {
		c := uint16(b[off+i*2]) | uint16(b[off+i*2+1])<<8
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(u16.Decode(u))
}
func le32(b []byte, off int) uint32 {
	return uint32(b[off]) | uint32(b[off+1])<<8 | uint32(b[off+2])<<16 | uint32(b[off+3])<<24
}
func put32(b []byte, off int, v uint32) {
	b[off], b[off+1], b[off+2], b[off+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
}

// findApp: the profile that holds ros64.exe (full path first, then just the name)
func (n *nvapi) findApp(exe string) (uintptr, bool) {
	for _, name := range []string{exe, filepath.Base(exe)} {
		app := make([]byte, 4+4+3*nvStr) // NVDRS_APPLICATION_V1
		put32(app, 0, uint32(len(app))|1<<16)
		nameBuf := make([]byte, nvStr)
		putWStr(nameBuf, 0, name)
		var prof uintptr
		if r := n.call(nvDrsFindApp, n.session, uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(unsafe.Pointer(&prof)), uintptr(unsafe.Pointer(&app[0]))); r == 0 && prof != 0 {
			return prof, true
		}
	}
	return 0, false
}

func (n *nvapi) profileName(prof uintptr) string {
	// read the name with NvAPI_DRS_GetProfileInfo (0x61cd6fd6)
	p := make([]byte, 4+nvStr+16) // NVDRS_PROFILE_V1
	put32(p, 0, uint32(len(p))|1<<16)
	if r := n.call(0x61cd6fd6, n.session, prof, uintptr(unsafe.Pointer(&p[0]))); r == 0 {
		return getWStr(p, 4)
	}
	return ""
}

// getSetting: value, whether the player (not NVIDIA) set it on this profile, found
func (n *nvapi) getSetting(prof uintptr, id uint32) (uint32, bool, bool, error) {
	for _, size := range []int{n.setSize, 12320} {
		s := make([]byte, size)
		put32(s, 0, uint32(size)|1<<16)
		r := n.call(nvDrsGetSetting, n.session, prof, uintptr(id), uintptr(unsafe.Pointer(&s[0])))
		if r == nvErrIncompatible && size != 12320 {
			continue
		}
		n.setSize = size
		if r == nvErrSettingNotFound {
			return 0, false, false, nil
		}
		if r != 0 {
			return 0, false, false, fmt.Errorf("read setting failed (code %d)", r)
		}
		loc, predefined := le32(s, 4100+8), le32(s, 4100+12)
		cur := 4120 + (size-4120)/2 // second union
		return le32(s, cur), loc == 0 && predefined == 0, true, nil
	}
	return 0, false, false, errors.New("driver too old")
}

func (n *nvapi) setSetting(prof uintptr, id, val uint32) error {
	for _, size := range []int{n.setSize, 12320} {
		s := make([]byte, size)
		put32(s, 0, uint32(size)|1<<16)
		put32(s, 4100, id) // settingId (after version + settingName)
		put32(s, 4104, 0)  // NVDRS_DWORD_TYPE
		cur := 4120 + (size-4120)/2
		put32(s, cur, val)
		r := n.call(nvDrsSetSetting, n.session, prof, uintptr(unsafe.Pointer(&s[0])))
		if r == nvErrIncompatible && size != 12320 {
			continue
		}
		n.setSize = size
		if r == nvErrPrivilege {
			return errors.New("needs admin")
		}
		if r != 0 {
			return fmt.Errorf("write setting failed (code %d)", r)
		}
		return nil
	}
	return errors.New("driver too old")
}

func (n *nvapi) save() error {
	r := n.call(nvDrsSaveSettings, n.session)
	if r == nvErrPrivilege {
		return errors.New("needs admin")
	}
	if r != 0 {
		return fmt.Errorf("NVIDIA could not save (code %d)", r)
	}
	return nil
}

// ---------- helper process entry: ros-optimizer.exe --nvtool <mode> <exe> <statefile> <outfile> ----------
func nvToolMain(mode, exe, statePath, outPath string) {
	res := map[string]interface{}{"ok": false}
	defer func() {
		if r := recover(); r != nil {
			res = map[string]interface{}{"ok": false, "msg": fmt.Sprintf("NVIDIA helper crashed: %v", r)}
		}
		b, _ := json.Marshal(res)
		_ = os.WriteFile(outPath, b, 0644)
	}()
	n, err := nvOpen()
	if err != nil {
		res["nvidia"] = false
		res["msg"] = err.Error()
		return
	}
	defer n.close()
	res["nvidia"] = true

	switch mode {
	case "status":
		prof, found := n.findApp(exe)
		res["ok"] = true
		res["found"] = found
		_, err := os.Stat(statePath)
		res["ours"] = err == nil
		if found {
			res["profile"] = n.profileName(prof)
			all := true
			for _, w := range nvWanted {
				v, _, ok, _ := n.getSetting(prof, w.ID)
				if !ok || v != w.Val {
					all = false
				}
			}
			res["applied"] = all
		}
	case "apply":
		var saved nvSaved
		if b, err := os.ReadFile(statePath); err == nil {
			_ = json.Unmarshal(b, &saved)
		}
		prof, found := n.findApp(exe)
		if !found {
			// our own profile with just ros64.exe in it
			nameBuf := make([]byte, nvStr)
			putWStr(nameBuf, 0, nvProfileName)
			if r := n.call(nvDrsFindProfile, n.session, uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(unsafe.Pointer(&prof))); r != 0 || prof == 0 {
				p := make([]byte, 4+nvStr+16)
				put32(p, 0, uint32(len(p))|1<<16)
				putWStr(p, 4, nvProfileName)
				if r := n.call(nvDrsCreateProfile, n.session, uintptr(unsafe.Pointer(&p[0])), uintptr(unsafe.Pointer(&prof))); r != 0 {
					res["msg"] = fmt.Sprintf("could not create the NVIDIA profile (code %d)", r)
					return
				}
			}
			app := make([]byte, 4+4+3*nvStr)
			put32(app, 0, uint32(len(app))|1<<16)
			putWStr(app, 8, filepath.Base(exe))
			putWStr(app, 8+nvStr, "Rules of Survival")
			if r := n.call(nvDrsCreateApp, n.session, prof, uintptr(unsafe.Pointer(&app[0]))); r != 0 {
				res["msg"] = fmt.Sprintf("could not add ROS to the NVIDIA profile (code %d)", r)
				return
			}
			saved.Created = true
			saved.Profile = nvProfileName
		} else if saved.Profile == "" {
			saved.Profile = n.profileName(prof)
		}
		for _, w := range nvWanted {
			known := false
			for _, it := range saved.Items {
				if it.ID == w.ID {
					known = true
				}
			}
			if !known && !saved.Created {
				old, hadUser, _, err := n.getSetting(prof, w.ID)
				if err != nil {
					res["msg"] = err.Error()
					return
				}
				saved.Items = append(saved.Items, nvSavedItem{w.ID, hadUser, old})
			}
			if err := n.setSetting(prof, w.ID, w.Val); err != nil {
				res["msg"] = err.Error()
				return
			}
		}
		if err := n.save(); err != nil {
			res["msg"] = err.Error()
			return
		}
		b, _ := json.Marshal(saved)
		_ = os.WriteFile(statePath, b, 0644)
		res["ok"] = true
		res["profile"] = saved.Profile
	case "restore":
		var saved nvSaved
		b, err := os.ReadFile(statePath)
		if err != nil || json.Unmarshal(b, &saved) != nil {
			res["ok"] = true
			res["msg"] = "nothing to restore"
			return
		}
		if saved.Created {
			nameBuf := make([]byte, nvStr)
			putWStr(nameBuf, 0, saved.Profile)
			var prof uintptr
			if r := n.call(nvDrsFindProfile, n.session, uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(unsafe.Pointer(&prof))); r == 0 && prof != 0 {
				n.call(nvDrsDeleteProfile, n.session, prof)
			}
		} else if prof, found := n.findApp(exe); found {
			for _, it := range saved.Items {
				if it.HadUser {
					_ = n.setSetting(prof, it.ID, it.Old)
				} else {
					n.call(nvDrsDeleteSetting, n.session, prof, uintptr(it.ID))
				}
			}
		}
		if err := n.save(); err != nil {
			res["msg"] = err.Error()
			return
		}
		_ = os.Remove(statePath)
		res["ok"] = true
	}
}

// ---------- parent side ----------
type shExecInfo struct {
	cbSize    uint32
	fMask     uint32
	hwnd      uintptr
	verb      *uint16
	file      *uint16
	params    *uint16
	dir       *uint16
	nShow     int32
	hInstApp  uintptr
	idList    uintptr
	class     *uint16
	hkeyClass uintptr
	hotKey    uint32
	hIcon     uintptr
	hProcess  uintptr
}

var pShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

func quoteArg(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

// runNvTool starts the helper (elevated for apply/restore) and waits at most nvToolTimeout.
func runNvTool(mode, gameExe string) map[string]interface{} {
	self, err := os.Executable()
	if err != nil {
		return map[string]interface{}{"ok": false, "msg": err.Error()}
	}
	state := filepath.Join(dataDir, "nvprofile.json")
	out := filepath.Join(os.TempDir(), fmt.Sprintf("rosopt-nv-%d.json", time.Now().UnixNano()))
	defer os.Remove(out)
	args := []string{"--nvtool", mode, gameExe, state, out}
	timedOut := false

	if mode == "status" {
		c := exec.Command(self, args...)
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		if err := c.Start(); err != nil {
			return map[string]interface{}{"ok": false, "msg": err.Error()}
		}
		done := make(chan struct{})
		go func() { c.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(nvToolTimeout):
			c.Process.Kill()
			timedOut = true
		}
	} else {
		var ps []string
		for _, a := range args {
			ps = append(ps, quoteArg(a))
		}
		info := shExecInfo{fMask: 0x40 | 0x400 /* NOCLOSEPROCESS | FLAG_NO_UI */, verb: utf16("runas"), file: utf16(self), params: utf16(strings.Join(ps, " ")), nShow: 0}
		info.cbSize = uint32(unsafe.Sizeof(info))
		if r, _, _ := pShellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); r == 0 || info.hProcess == 0 {
			return map[string]interface{}{"ok": false, "msg": "admin OK was not given"}
		}
		ev, _ := windows.WaitForSingleObject(windows.Handle(info.hProcess), uint32(nvToolTimeout/time.Millisecond))
		if ev == uint32(windows.WAIT_TIMEOUT) {
			windows.TerminateProcess(windows.Handle(info.hProcess), 1)
			timedOut = true
		}
		windows.CloseHandle(windows.Handle(info.hProcess))
	}
	if timedOut {
		logf("WARN", "NVIDIA helper (%s) timed out", mode)
		return map[string]interface{}{"ok": false, "nvidia": true, "msg": "the NVIDIA driver is not responding - skipped, nothing was changed"}
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return map[string]interface{}{"ok": false, "msg": "the NVIDIA helper stopped without an answer - skipped"}
	}
	var res map[string]interface{}
	if json.Unmarshal(b, &res) != nil {
		return map[string]interface{}{"ok": false, "msg": "unreadable answer from the NVIDIA helper"}
	}
	logf("INFO", "nvidia %s: %v", mode, res)
	return res
}
