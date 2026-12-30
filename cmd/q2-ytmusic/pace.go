package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Whether the song plays at its speed, for the card's log. A song that plays slower than the clock,
// or stands still while it says it plays, has one of two causes, and how much of it the relay holds
// tells them apart: nothing, and Wi-Fi didn't bring it; plenty, and the sound's output (Bluetooth
// headphones) didn't take it. The
// line also says how much memory was free and what used the CPU.

const paceSpan = 30 * time.Second

type pace struct {
	song string // the queue and the song's place in it
	sec  int
	at   time.Time
	told string           // the song already logged
	cpu  map[string]int64 // each process's CPU time at at, in ticks of 10 ms
}

// checkPace reads the firmware's .now, whose position moves in steps of 5 s, every tick.
func (d *daemon) checkPace(file, seq string, now time.Time) {
	b, _ := os.ReadFile(file)
	f := strings.Split(strings.TrimSpace(string(b)), "\t")
	p := &d.pace
	if len(f) < 4 || f[0] != seq || f[2] != "playing" {
		if len(f) >= 5 && f[2] == "stopped" && p.song != "" && p.song == f[0]+" "+f[1] {
			// stopped by the user or by a fault: the log can't tell, but says where
			sec, _ := strconv.Atoi(f[3])
			if length, _ := strconv.Atoi(f[4]); length-sec > 10 {
				d.cardLog("stopped at %d of %d s, after moving %d s in %d s; %s", sec, length, sec-p.sec,
					int(now.Sub(p.at)/time.Second), d.load(p.cpu, cpuTimes(), now.Sub(p.at)))
			}
		}
		p.song = ""
		return
	}
	sec, err := strconv.Atoi(f[3])
	if err != nil {
		return
	}
	song, gone := f[0]+" "+f[1], now.Sub(p.at)
	if song != p.song || sec < p.sec || sec-p.sec > int(gone/time.Second)+10 { // another song, a seek
		p.song, p.sec, p.at, p.cpu = song, sec, now, cpuTimes()
		return
	}
	if gone < paceSpan {
		return
	}
	cpu := cpuTimes()
	if moved := sec - p.sec; moved < 20 && p.told != song { // 20 of 30 s: a step of 5 either way is no fault
		p.told = song
		d.cardLog("slow: the song moved %d s in %d s, at %d s; %s", moved,
			int(gone/time.Second), sec, d.load(p.cpu, cpu, gone))
	}
	p.sec, p.at, p.cpu = sec, now, cpu
}

// load is what a log line says of the relay, the memory and the CPU.
func (d *daemon) load(was, is map[string]int64, gone time.Duration) string {
	return fmt.Sprintf("%d KB of it waiting for the player; %d MB of memory free; CPU:%s",
		d.ahead.Load()>>10, memFree(), busiest(was, is, gone))
}

// cpuTimes is the CPU time each process has used, by "name pid".
func cpuTimes() map[string]int64 {
	m := map[string]int64{}
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, name := range stats {
		b, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		// pid (name) state ppid ...: the name may hold spaces and brackets; utime and stime are 14 and 15
		s := string(b)
		i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if i < 0 || j < i {
			continue
		}
		f := strings.Fields(s[j+1:])
		if len(f) < 13 {
			continue
		}
		u, _ := strconv.ParseInt(f[11], 10, 64)
		k, _ := strconv.ParseInt(f[12], 10, 64)
		m[s[i+1:j]+" "+strings.TrimSpace(s[:i])] = u + k
	}
	return m
}

// busiest is the four processes that used the most CPU between two cpuTimes, in % of one core.
func busiest(was, is map[string]int64, d time.Duration) string {
	type use struct {
		name string
		pct  int64
	}
	var all []use
	for k, v := range is {
		if pct := (v - was[k]) * 1000 / max(1, d.Milliseconds()); pct > 0 {
			name, _, _ := strings.Cut(k, " ")
			all = append(all, use{name, pct})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].pct > all[j].pct })
	s := ""
	for _, u := range all[:min(4, len(all))] {
		s += fmt.Sprintf(" %s %d%%", u.name, u.pct)
	}
	return s
}

// memFree is the memory a program could still get, in MB.
func memFree() int {
	b, _ := os.ReadFile("/proc/meminfo")
	_, s, _ := strings.Cut(string(b), "MemAvailable:")
	if f := strings.Fields(s); len(f) > 0 {
		n, _ := strconv.Atoi(f[0])
		return n >> 10
	}
	return -1
}
