//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A small pool of PowerShell engines that stay running, so each action answers
// in milliseconds instead of paying PowerShell's 1-2 s start-up every time.

type engineProc struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
	alive bool
}

var errTimeout = fmt.Errorf("engine took too long")

var (
	enginePool = make(chan *engineProc, 2)
	poolOnce   sync.Once
	reqID      atomic.Int64
)

// actions that wait a long time or need their own process
var spawnOnly = map[string]bool{"priority": true}

func startEngine() (*engineProc, error) {
	c := hiddenCmd("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", enginePS, "-Action", "serve")
	in, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	return &engineProc{cmd: c, in: in, out: bufio.NewReaderSize(out, 1<<20), alive: true}, nil
}

func initPool() {
	poolOnce.Do(func() {
		for i := 0; i < cap(enginePool); i++ {
			enginePool <- nil // started lazily
		}
	})
}

// ask one engine; returns the raw JSON reply
func (e *engineProc) ask(action string, b64 string, timeout time.Duration) ([]byte, error) {
	id := fmt.Sprint(reqID.Add(1))
	line := id + " " + action
	if b64 != "" {
		line += " " + b64
	}
	if _, err := io.WriteString(e.in, line+"\n"); err != nil {
		return nil, err
	}
	prefix := "@@R@@" + id + "@@"
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		for {
			l, err := e.out.ReadString('\n')
			if err != nil {
				ch <- res{nil, err}
				return
			}
			if strings.HasPrefix(l, prefix) {
				ch <- res{[]byte(strings.TrimSpace(l[len(prefix):])), nil}
				return
			}
		}
	}()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-time.After(timeout):
		return nil, errTimeout
	}
}

func (e *engineProc) kill() {
	if e != nil && e.cmd != nil && e.cmd.Process != nil {
		_ = e.cmd.Process.Kill()
	}
}

func runEngine(action string, data interface{}) interface{} {
	b64 := ""
	if data != nil {
		b, _ := json.Marshal(data)
		b64 = base64.StdEncoding.EncodeToString(b)
	}
	if spawnOnly[action] {
		return runEngineOnce(action, b64)
	}
	initPool()
	e := <-enginePool
	var reply []byte
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if e == nil {
			if e, err = startEngine(); err != nil {
				e = nil
				break
			}
		}
		reply, err = e.ask(action, b64, 90*time.Second)
		if err == nil {
			break
		}
		logf("WARN", "engine %s: %v (restarting engine)", action, err)
		e.kill()
		e = nil
		if err == errTimeout { // the action may still have done its work: never run it twice
			enginePool <- nil
			return map[string]interface{}{"ok": false, "msg": "That took too long. Try again."}
		}
	}
	enginePool <- e
	if err != nil {
		logf("WARN", "engine pool failed for %s, using a one-off engine: %v", action, err)
		return runEngineOnce(action, b64)
	}
	var v interface{}
	if json.Unmarshal(reply, &v) != nil {
		logf("ERROR", "engine %s: bad reply %.200s", action, reply)
		return map[string]interface{}{"ok": false, "msg": "Bad engine output"}
	}
	if m, ok := v.(map[string]interface{}); ok && m["ok"] == false {
		logf("WARN", "engine %s: %v", action, m["msg"])
	}
	return v
}

func runEngineOnce(action, b64 string) interface{} {
	args := []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", enginePS, "-Action", action}
	if b64 != "" {
		args = append(args, "-Data", b64)
	}
	out, err := hiddenCmd("powershell.exe", args...).Output()
	i := bytes.LastIndex(out, jsonMarker)
	if i < 0 {
		msg := strings.TrimSpace(string(out))
		if err != nil && msg == "" {
			msg = err.Error()
		}
		if len(msg) > 400 {
			msg = msg[:400]
		}
		logf("ERROR", "engine %s failed: %s", action, msg)
		return map[string]interface{}{"ok": false, "msg": "Engine: " + msg}
	}
	var v interface{}
	if e := json.Unmarshal(bytes.TrimSpace(out[i+len(jsonMarker):]), &v); e != nil {
		return map[string]interface{}{"ok": false, "msg": "Bad engine output"}
	}
	return v
}

func stopEngines() {
	for {
		select {
		case e := <-enginePool:
			e.kill()
		default:
			return
		}
	}
}
