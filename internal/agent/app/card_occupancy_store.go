package app

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// cardOccupancyFile keeps, beside the agent's state, the foreign use the
// last reading established, by card identity. A restarted agent finds its
// own instances still on the cards, so without it the processes outside the
// platform that a partition was placed beside would be taken for our
// engines' at every upgrade, and the card would read as free (ADR 0068). Only this agent reads it; nothing reaches the server
// from it that a reading could not have said.
const cardOccupancyFile = "card-occupancy.json"

// procStat is where Linux gives the running boot's start (btime).
const procStat = "/proc/stat"

// hostBootTime is when the running boot started, zero where it cannot be
// read.
func hostBootTime() time.Time {
	data, err := os.ReadFile(procStat)
	if err != nil {
		return time.Time{}
	}
	return parseBootTime(string(data))
}

// parseBootTime reads the btime line of /proc/stat's content.
func parseBootTime(data string) time.Time {
	for _, line := range strings.Split(data, "\n") {
		if rest, ok := strings.CutPrefix(line, "btime "); ok {
			if secs, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64); err == nil && secs > 0 {
				return time.Unix(secs, 0)
			}
		}
	}
	return time.Time{}
}

// load reads what a previous run of this agent knew. A missing or broken
// file is no knowledge: the next reading examines every card nothing of
// ours runs on, as at first start. A PID names a process only within one
// boot - after a reboot our own engine may be given one the file names - so
// a file last written before the running boot started (or when that start
// cannot be read) is kept without its PIDs: the processes are restated at
// the figure they last held and matched against no live process; a card our
// instance shares is read afresh (classifyShared), and what did not come
// back is let go after the release rounds.
func (o *cardOccupancy) load(path string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.path = path
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var last map[string][]proto.CardProcess
	if err := json.Unmarshal(data, &last); err != nil {
		slog.Debug("card occupancy file unreadable; starting without it", "path", path, "err", err)
		return
	}
	if o.bootTime == nil {
		o.bootTime = hostBootTime
	}
	boot := o.bootTime()
	rebooted := !boot.IsZero() && info.ModTime().Before(boot)
	if boot.IsZero() || rebooted {
		for _, procs := range last {
			for i := range procs {
				procs[i].PID = 0
				// Only a confirmed reboot rules out a surviving omitted
				// process. Keep its unknown charge until normal release.
				if rebooted && procs[i] == omittedForeignProcesses() {
					procs[i] = proto.CardProcess{}
				}
			}
		}
	}
	o.byCard = make(map[string]cardUsage, len(last))
	for id, rows := range last {
		o.byCard[id] = cardUsage{foreign: rows}
	}
}

// Persist only the foreign charges in the existing on-disk format. Retain
// the memory of a guess across restarts without making its PID authoritative.
func occupancySnapshot(cards map[string]cardUsage) map[string][]proto.CardProcess {
	saved := make(map[string][]proto.CardProcess)
	for id, u := range cards {
		if len(u.foreign) == 0 {
			continue
		}
		rows := u.foreign
		if len(u.guessed) > 0 || len(u.own) > 0 {
			rows = slices.Clone(rows)
			for i, p := range rows {
				if u.unconfirmedForeign(p) {
					rows[i].PID = 0
				}
			}
		}
		saved[id] = rows
	}
	return saved
}

// Compare exactly what a restart will read. A positive sample fluctuating
// is routine. Becoming unknown changes admission and must reach disk.
func sameOccupancy(a, b map[string][]proto.CardProcess) bool {
	if len(a) != len(b) {
		return false
	}
	for id, rows := range a {
		other, ok := b[id]
		if !ok || !sameProcesses(rows, other) {
			return false
		}
		for i, p := range rows {
			if (p.MemoryBytes > 0) != (other[i].MemoryBytes > 0) {
				return false
			}
		}
	}
	return true
}

// saveLocked runs after a complete state update while the caller holds mu.
func (o *cardOccupancy) saveLocked(previous map[string]cardUsage) {
	if o.path == "" {
		return
	}
	saved := occupancySnapshot(o.byCard)
	if !o.savePending && sameOccupancy(occupancySnapshot(previous), saved) {
		return
	}
	o.savePending = true
	data, err := json.Marshal(saved)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(o.path), cardOccupancyFile+".*")
	if err != nil {
		slog.Debug("card occupancy not saved", "err", err)
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), o.path); err != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	o.savePending = false
}
