//go:build linux

package jobs

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// µPi: Linux /proc-based process-tree CPU (utime+stime) and disk write (write_bytes) sampler.
const linuxTickNs = uint64(10 * time.Millisecond)

// SampleProcessTree samples cumulative CPU time and disk write bytes across rootPID and its descendants.
// Returns (sample, true) when at least one non-zombie process is live, or (zero, false) otherwise.
func SampleProcessTree(rootPID int) (ActivitySample, bool) {
	if rootPID <= 0 {
		return ActivitySample{}, false
	}
	pids := collectProcessTreePIDs(rootPID)
	var sample ActivitySample
	for _, pid := range pids {
		cpuNs, alive := readProcStatCPU(pid)
		if !alive {
			continue
		}
		sample.CPUTimeNs += cpuNs
		sample.WriteBytes += readProcIOWriteBytes(pid)
		sample.Procs++
	}
	return sample, sample.Procs > 0
}

func collectProcessTreePIDs(rootPID int) []int {
	seen := make(map[int]struct{}, 8)
	queue := make([]int, 0, 8)
	enqueue := func(pid int) {
		if pid <= 0 {
			return
		}
		if _, ok := seen[pid]; ok {
			return
		}
		seen[pid] = struct{}{}
		queue = append(queue, pid)
	}

	rootAlive := false
	if _, alive := readProcStatCPU(rootPID); alive {
		rootAlive = true
		enqueue(rootPID)
	}

	childrenReadable := false
	for head := 0; head < len(queue); head++ {
		pid := queue[head]
		children, ok := readProcTaskChildren(pid)
		if ok {
			childrenReadable = true
			for _, child := range children {
				enqueue(child)
			}
		}
	}

	// Fallback: if rootPID exited (leaving descendants in its Setsid process group) or
	// /proc/<pid>/task/*/children is unavailable, scan /proc for matching pgid/ppid.
	if !rootAlive || !childrenReadable {
		for _, pid := range findProcessesByPGIDOrPPID(rootPID, seen) {
			enqueue(pid)
		}
	}
	return queue
}

func readProcTaskChildren(pid int) ([]int, bool) {
	taskDir := filepath.Join("/proc", strconv.Itoa(pid), "task")
	entries, err := os.ReadDir(taskDir)
	if err != nil {
		return nil, false
	}
	var out []int
	readable := false
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(taskDir, entry.Name(), "children"))
		if err != nil {
			continue
		}
		readable = true
		for _, field := range strings.Fields(string(data)) {
			if child, err := strconv.Atoi(field); err == nil && child > 0 {
				out = append(out, child)
			}
		}
	}
	return out, readable
}

func findProcessesByPGIDOrPPID(rootPID int, existing map[int]struct{}) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	type procInfo struct {
		pid  int
		ppid int
		pgid int
	}
	var all []procInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		ppid, pgid, ok := readProcStatParentAndGroup(pid)
		if !ok {
			continue
		}
		all = append(all, procInfo{pid: pid, ppid: ppid, pgid: pgid})
	}
	inTree := make(map[int]bool, len(existing)+4)
	inTree[rootPID] = true
	for pid := range existing {
		inTree[pid] = true
	}
	var found []int
	changed := true
	for changed {
		changed = false
		for _, p := range all {
			if inTree[p.pid] {
				continue
			}
			if p.pgid == rootPID || inTree[p.ppid] {
				inTree[p.pid] = true
				found = append(found, p.pid)
				changed = true
			}
		}
	}
	return found
}

// readProcStatCPU parses /proc/<pid>/stat and returns (utime+stime in ns, alive).
// Zombie processes ('Z') are treated as not alive.
func readProcStatCPU(pid int) (uint64, bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	rparen := bytes.LastIndexByte(data, ')')
	if rparen < 0 || rparen+2 >= len(data) {
		return 0, false
	}
	fields := strings.Fields(string(data[rparen+2:]))
	// Fields after ')': 0=state, 1=ppid, 2=pgrp, ..., 11=utime, 12=stime.
	if len(fields) < 13 || fields[0] == "Z" {
		return 0, false
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return (utime + stime) * linuxTickNs, true
}

func readProcStatParentAndGroup(pid int) (ppid, pgid int, ok bool) {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, 0, false
	}
	rparen := bytes.LastIndexByte(data, ')')
	if rparen < 0 || rparen+2 >= len(data) {
		return 0, 0, false
	}
	fields := strings.Fields(string(data[rparen+2:]))
	if len(fields) < 3 || fields[0] == "Z" {
		return 0, 0, false
	}
	pp, err1 := strconv.Atoi(fields[1])
	pg, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return pp, pg, true
}

// readProcIOWriteBytes reads write_bytes from /proc/<pid>/io, returning 0 on EACCES or missing file.
func readProcIOWriteBytes(pid int) uint64 {
	data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "io"))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "write_bytes:"); ok {
			val, err := strconv.ParseUint(strings.TrimSpace(rest), 10, 64)
			if err == nil {
				return val
			}
			return 0
		}
	}
	return 0
}
