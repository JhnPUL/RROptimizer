//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Error log: %LOCALAPPDATA%\ROS-Optimizer\logs\rosopt.log (rotates at 1 MB).
var logMu sync.Mutex

func logPath() string { return filepath.Join(dataDir, "logs", "rosopt.log") }

func logf(level, format string, a ...interface{}) {
	if dataDir == "" {
		return
	}
	logMu.Lock()
	defer logMu.Unlock()
	p := logPath()
	_ = os.MkdirAll(filepath.Dir(p), 0755)
	if st, err := os.Stat(p); err == nil && st.Size() > 1<<20 {
		_ = os.Rename(p, p+".old")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	msg := strings.ReplaceAll(fmt.Sprintf(format, a...), "\n", " | ")
	fmt.Fprintf(f, "%s [%s] %s\r\n", time.Now().Format("2006-01-02 15:04:05"), level, msg)
}

func logTail(n int) string {
	b, err := os.ReadFile(logPath())
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
