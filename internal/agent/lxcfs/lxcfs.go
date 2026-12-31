// Package lxcfs shows a container its own CPU and memory where programs look
// for the machine's: /proc/meminfo, /proc/cpuinfo and the like, taken from the
// node's lxcfs. It uses the lxcfs the operator runs and neither installs nor
// configures one.
//
// The files are mounted into the running container from outside, not bound when
// it is created: a bind would keep the container from starting on the day
// lxcfs does not run, and after lxcfs is restarted a running container would
// be left with files that cannot be read. Show repairs both.
package lxcfs

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// files are the paths a container gets, the same below lxcfs's mount.
var files = []string{
	"/proc/cpuinfo", "/proc/diskstats", "/proc/loadavg", "/proc/meminfo", "/proc/stat", "/proc/swaps", "/proc/uptime",
	"/sys/devices/system/cpu/online",
}

// Shown is which of its own numbers a container sees, not the machine's.
type Shown struct {
	Memory bool
	CPU    bool
}

// Viewer shows containers their numbers (Show). The zero value is ready.
type Viewer struct {
	mu        sync.Mutex
	device    string // the lxcfs hidesCPU was read for
	hidesCPU  bool
	readHides func() bool // nil is HidesCPU
}

// shown is what the files offered by the lxcfs device show. How that lxcfs was
// started is read once: finding it goes through every process of the node.
func (v *Viewer) shown(device string, offered []string) Shown {
	s := Shown{Memory: slices.Contains(offered, "/proc/meminfo"), CPU: slices.Contains(offered, "/proc/cpuinfo")}
	if !s.CPU {
		return s
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.device != device {
		read := v.readHides
		if read == nil {
			read = HidesCPU
		}
		v.device, v.hidesCPU = device, read()
	}
	s.CPU = !v.hidesCPU
	return s
}

const fsType = "fuse.lxcfs"

// mount is one lxcfs mount in a mount table.
type mount struct {
	device string // major:minor, another one each time lxcfs starts
	path   string
}

// readMounts are the lxcfs mounts in a /proc/<pid>/mountinfo.
func readMounts(r io.Reader) ([]mount, error) {
	var out []mount
	lines := bufio.NewScanner(r)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		// 36 35 0:52 / /var/lib/lxcfs rw,nosuid - fuse.lxcfs lxcfs rw
		before, after, ok := strings.Cut(lines.Text(), " - ")
		fields := strings.Fields(before)
		if ok && len(fields) >= 5 && strings.HasPrefix(after, fsType+" ") {
			out = append(out, mount{device: fields[2], path: fields[4]})
		}
	}
	return out, lines.Err()
}

func mountsOf(process string) ([]mount, error) {
	f, err := os.Open(filepath.Join("/proc", process, "mountinfo"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readMounts(f)
}

// change is what a container needs: the mounts to take off, one entry for
// each, and the files to put on.
type change struct {
	unmount []string
	mount   []string
}

// changeFor compares the container's mounts with the files node offers, whose
// lxcfs is device; with no lxcfs on the node there are none.
func changeFor(device string, offered []string, container []mount) change {
	current := make([]string, 0, len(container))
	for _, m := range container {
		if m.device == device {
			current = append(current, m.path)
		}
	}
	slices.Sort(current)
	if len(current) == len(container) && slices.Equal(current, offered) {
		return change{}
	}
	c := change{mount: offered}
	for _, m := range container {
		c.unmount = append(c.unmount, m.path)
	}
	return c
}

// answerWithin bounds a read of lxcfs, which is a program that may hang.
const answerWithin = 2 * time.Second

// source is the node's running lxcfs: its device, where it is mounted and the
// files it has. All are empty when none runs or it does not answer.
func source() (device, dir string, offered []string, err error) {
	mounts, err := mountsOf("thread-self")
	if err != nil || len(mounts) == 0 {
		return "", "", nil, err
	}
	// The last mount covers the ones before it.
	m := mounts[len(mounts)-1]
	answer := make(chan []string, 1)
	go func() {
		var have []string
		if _, err := os.ReadFile(m.path + "/proc/meminfo"); err == nil {
			for _, f := range files {
				if _, err := os.Stat(m.path + f); err == nil {
					have = append(have, f)
				}
			}
		}
		answer <- have
	}()
	select {
	case offered = <-answer:
	case <-time.After(answerWithin):
	}
	if len(offered) == 0 {
		return "", "", nil, nil
	}
	return m.device, m.path, offered, nil
}

// HidesCPU reports whether an lxcfs runs on the node and shows containers the
// machine's CPUs, for want of its option --enable-cfs.
func HidesCPU() bool { return hidesCPU("/proc") }

func hidesCPU(proc string) bool {
	comms, _ := filepath.Glob(filepath.Join(proc, "[0-9]*", "comm"))
	for _, path := range comms {
		if comm, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(comm)) != "lxcfs" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), "cmdline"))
		if err != nil || len(raw) == 0 {
			continue
		}
		if !slices.Contains(strings.Split(string(raw), "\x00"), "--enable-cfs") {
			return true
		}
	}
	return false
}
