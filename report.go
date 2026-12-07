//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---------------- match report (from the game's own log) ----------------

type perfWin struct {
	seconds, fps, p99, max float64
	slow                   float64
	hasSlow                bool
}

type match struct {
	drive    []float64 // FPS from vehicle traces (ROS no longer writes local-perf)
	Start    float64   `json:"start"`
	End      float64   `json:"end"`
	Map      string    `json:"map"`
	Mode     string    `json:"mode"`
	Rank     int       `json:"rank"`
	Total    int       `json:"total"`
	Kills    int       `json:"kills"`
	Finished bool      `json:"finished"`
	PingAvg  float64   `json:"pingAvg"`
	PingMin  float64   `json:"pingMin"`
	PingMax  float64   `json:"pingMax"`
	Jitter   float64   `json:"jitter"`
	Spikes   int       `json:"spikes"`
	Samples  int       `json:"samples"`
	FPS      float64   `json:"fps"`
	Low1     float64   `json:"low1"`
	Stutters int       `json:"stutters"`
	Worst    float64   `json:"worstMs"`
	HasPerf  bool      `json:"hasPerf"`
	PerfSrc  string    `json:"perfSrc,omitempty"` // "" = game perf log, "driving" = vehicle traces
	Boost    string    `json:"boost"`
	pings    []float64
	perf     []perfWin
}

func gameRoot(exe string) string {
	d := filepath.Dir(exe)
	switch strings.ToLower(filepath.Base(d)) {
	case "x64", "x86", "bin", "win64", "win32":
		d = filepath.Dir(d)
	}
	return d
}

func readTail(path string, max int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, _ := f.Stat()
	if st.Size() > max {
		f.Seek(st.Size()-max, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	if st.Size() > max { // drop the partial first line
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b
}

func num(v interface{}) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		var f float64
		_, _ = fmt.Sscan(strings.Trim(x, "'\" s"), &f)
		return f
	}
	return 0
}

var unq = strings.NewReplacer("'", "", "\"", "")

func finish(m *match) {
	if n := len(m.pings); n > 0 {
		sum, mn, mx := 0.0, math.MaxFloat64, 0.0
		for _, p := range m.pings {
			sum += p
			mn = math.Min(mn, p)
			mx = math.Max(mx, p)
		}
		m.PingAvg, m.PingMin, m.PingMax, m.Samples = round1(sum/float64(n)), round1(mn), round1(mx), n
		if n > 1 {
			d := 0.0
			for i := 1; i < n; i++ {
				d += math.Abs(m.pings[i] - m.pings[i-1])
			}
			m.Jitter = round1(d / float64(n-1))
		}
		for _, p := range m.pings {
			if p > mn+50 {
				m.Spikes++
			}
		}
	}
	if len(m.perf) > 0 {
		frames, secs, p99w := 0.0, 0.0, 0.0
		for _, w := range m.perf {
			f := math.Max(1, math.Round(w.fps*w.seconds))
			frames += f
			secs += w.seconds
			p99w += w.p99 * f
			m.Worst = math.Max(m.Worst, w.max)
			if w.hasSlow {
				m.Stutters += int(w.slow)
			}
		}
		if secs > 0 {
			m.FPS = round1(frames / secs)
			if p := p99w / frames; p > 0 {
				m.Low1 = round1(1000 / p)
			}
			m.HasPerf = true
		}
	}
	if !m.HasPerf && len(m.drive) >= 2 {
		v := append([]float64(nil), m.drive...)
		sort.Float64s(v)
		m.FPS = round1(v[len(v)/2])   // median while driving
		m.Low1 = round1(v[len(v)/10]) // slowest 10% of the traces
		m.HasPerf, m.PerfSrc = true, "driving"
	}
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

func matchReport(exe string) interface{} {
	if exe == "" {
		return map[string]interface{}{"ok": false, "msg": "Game not found."}
	}
	logs := filepath.Join(gameRoot(exe), "local_update", "logs")
	var data []byte
	data = append(data, readTail(filepath.Join(logs, "new_ros_logon.jsonl.old"), 12<<20)...)
	data = append(data, '\n')
	data = append(data, readTail(filepath.Join(logs, "new_ros_logon.jsonl"), 12<<20)...)
	if len(data) < 10 {
		return map[string]interface{}{"ok": false, "msg": "No game log yet - play a match first."}
	}
	var matches []*match
	var cur *match
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line := sc.Bytes()
		ev := eventName(line)
		switch ev {
		case "local-battle-matching", "local-battle-match-timer", "local-battle-latency", "local-perf", "local-battle-result", "local-match-recorded", "local-battle-engine-trace":
		default:
			continue
		}
		var d map[string]interface{}
		if json.Unmarshal(line, &d) != nil {
			continue
		}
		t := num(d["timestamp"])
		switch ev {
		case "local-battle-matching":
			if cur != nil {
				matches = append(matches, cur)
			}
			cur = &match{Start: t, End: t}
			if id := int(num(d["map"])); id > 0 {
				if n, ok := mapNames[id]; ok {
					cur.Map = n
				}
			}
		case "local-battle-match-timer":
			if cur != nil {
				if s, ok := d["map"].(string); ok && s != "" {
					cur.Map = unq.Replace(s)
				}
				if s, ok := d["mode"].(string); ok && s != "" {
					cur.Mode = unq.Replace(s)
				}
			}
		case "local-battle-latency":
			if cur != nil && !cur.Finished {
				v := num(d["sample"])
				if v == 0 {
					v = num(d["ms"])
				}
				if v > 0 {
					cur.pings = append(cur.pings, v)
				}
				cur.End = t
			}
		case "local-perf":
			if cur != nil && !cur.Finished {
				fm, _ := d["frame_ms"].(map[string]interface{})
				w := perfWin{seconds: num(d["seconds"]), fps: num(d["fps"])}
				if fm != nil {
					w.p99 = math.Max(num(fm["p99"]), num(fm["p95"]))
					w.max = math.Max(w.p99, num(fm["max"]))
				}
				if sc, ok := d["slow_count"].([]interface{}); ok && len(sc) > 1 {
					w.slow, w.hasSlow = num(sc[1]), true
				}
				if w.fps > 0 && w.seconds > 0 && w.seconds <= 60 {
					cur.perf = append(cur.perf, w)
				}
				cur.End = t
			}
		case "local-battle-engine-trace":
			// newer ROS builds stopped writing local-perf; vehicle traces still carry a measured frame rate
			if cur != nil && !cur.Finished {
				if sm, _ := d["summary"].(map[string]interface{}); sm != nil && num(sm["seconds"]) >= 2 && num(sm["fps"]) > 0 {
					cur.drive = append(cur.drive, num(sm["fps"]))
				}
			}
		case "local-battle-result":
			if cur != nil && !cur.Finished {
				cur.Rank, cur.Total, cur.Kills = int(num(d["rank"])), int(num(d["total"])), int(num(d["kills"]))
				cur.Finished, cur.End = true, t
			}
		}
	}
	if cur != nil {
		matches = append(matches, cur)
	}
	out := []*match{}
	hist := readHist()
	for _, m := range matches {
		if m.End-m.Start < 30 && !m.Finished {
			continue // matching that never started
		}
		finish(m)
		m.Boost = boostedAt(hist, m.Start)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start > out[j].Start })
	if len(out) > 40 {
		out = out[:40]
	}
	return map[string]interface{}{"ok": true, "matches": out}
}

var mapNames = map[int]string{1001: "Ghillie"}

var evRe = regexp.MustCompile(`"event": ?"([^"]+)"`)

func eventName(line []byte) string {
	if m := evRe.FindSubmatch(line); m != nil {
		return string(m[1])
	}
	return ""
}

// ---------------- crash guard (from the ROS Reborn launcher log) ----------------

var (
	tsRe    = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z)\s+(.*)$`)
	exitRe  = regexp.MustCompile(`\[game\] exited with code (0x[0-9A-Fa-f]+|-?\d+)(?: \(([^)]*)\))?`)
	boostOn = regexp.MustCompile(`\[gpu-boost\] on for this game`)
	boostOf = regexp.MustCompile(`\[gpu-boost\] off for this game`)
)

func crashes() interface{} {
	p := filepath.Join(os.Getenv("LOCALAPPDATA"), "RosRebornHook", "launcher.log")
	data := readTail(p, 3<<20)
	if data == nil {
		return map[string]interface{}{"ok": true, "found": false, "crashes": []interface{}{}}
	}
	type crash struct {
		Time string `json:"time"`
		Unix int64  `json:"unix"`
		Code string `json:"code"`
		What string `json:"what"`
		DXVK bool   `json:"dxvk"`
		Hint string `json:"hint"`
	}
	var list []crash
	type toggle struct {
		Unix int64 `json:"unix"`
		On   bool  `json:"on"`
	}
	var dxvkEv []toggle
	dxvk := false
	seen := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 4<<20)
	for sc.Scan() {
		m := tsRe.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		msg := m[2]
		was := dxvk
		if boostOn.MatchString(msg) {
			dxvk = true
		} else if boostOf.MatchString(msg) {
			dxvk = false
		} else {
			goto exits
		}
		if seen && was != dxvk {
			t, _ := time.Parse(time.RFC3339Nano, m[1])
			dxvkEv = append(dxvkEv, toggle{Unix: t.Unix(), On: dxvk})
		}
		seen = true
	exits:
		if e := exitRe.FindStringSubmatch(msg); e != nil {
			t, _ := time.Parse(time.RFC3339Nano, m[1])
			c := crash{Time: t.Local().Format("Jan 2, 3:04 PM"), Unix: t.Unix(), Code: e[1], What: e[2], DXVK: dxvk}
			switch {
			case strings.Contains(strings.ToLower(e[2]), "heap"):
				c.Hint = "Memory (heap) crash."
			case strings.EqualFold(e[1], "0xC0000005"):
				c.Hint = "Access violation crash."
			default:
				c.Hint = "The game closed with an error."
			}
			if dxvk {
				c.Hint += " GPU Boost (DXVK) was on - the most likely cause."
			}
			list = append(list, c)
		}
	}
	// newest first, last 10
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	if len(list) > 10 {
		list = list[:10]
	}
	if dxvkEv == nil {
		dxvkEv = []toggle{}
	}
	return map[string]interface{}{"ok": true, "found": true, "crashes": list, "dxvk": dxvkEv, "dxvkOn": dxvk}
}

// a crash in the last 2 minutes, for the auto watcher
func recentCrash() map[string]interface{} {
	r, _ := crashes().(map[string]interface{})
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(r["crashes"])
	var list []map[string]interface{}
	_ = json.Unmarshal(b, &list)
	if len(list) == 0 {
		return nil
	}
	if u, ok := list[0]["unix"].(float64); ok && time.Since(time.Unix(int64(u), 0)) < 2*time.Minute {
		return list[0]
	}
	return nil
}
