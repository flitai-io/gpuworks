//go:build linux

package ccguest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"gpuworks.ai/gpuworks/internal/agent/ccnet"
)

// A privileged container can run Docker. What Docker assumes of a machine a
// container does not have; prepareDocker sets it up before anything else runs.

const (
	capSysAdmin = 21

	cgroupRoot = "/sys/fs/cgroup"
	// ownCgroup is where the container's processes go: a cgroup v2 whose
	// children are limited holds no process itself.
	ownCgroup = "gpuworks-init"

	dockerConfig = "/etc/docker/daemon.json"
	// dockerData is below the data volume.
	dockerData = ".docker-data"
)

// onHost says that the container is on its node's network.
func prepareDocker(volume, dns string, onHost bool) error {
	if !hasCapability(capSysAdmin) {
		return nil
	}
	return errors.Join(forgetRunning("/"), nestCgroups(cgroupRoot, "/proc/self/cgroup"), configureDocker(dockerConfig, volume, dns, ownPrefixes(), onHost))
}

// forgetRunning removes what Docker noted about running containers when this one
// last ran. A machine starts with an empty /run and Docker counts on it: left
// there, the containers to restart always do not start.
func forgetRunning(root string) error {
	var failed error
	for _, run := range []string{"run", "var/run"} {
		for _, name := range []string{"docker", "docker.pid", "containerd"} {
			failed = errors.Join(failed, os.RemoveAll(filepath.Join(root, run, name)))
		}
	}
	return failed
}

func hasCapability(n uint) bool {
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(status), "\n") {
		if hex, ok := strings.CutPrefix(line, "CapEff:"); ok {
			set, err := strconv.ParseUint(strings.TrimSpace(hex), 16, 64)
			return err == nil && set&(1<<n) != 0
		}
	}
	return false
}

// nestCgroups moves the processes of the container's own cgroup into one below
// it and hands its controllers on. It leaves alone a cgroup v1, which needs none
// of it, and a container that sees the node's cgroups, whose root is not its own.
func nestCgroups(root, self string) error {
	controllers, err := os.ReadFile(filepath.Join(root, "cgroup.controllers"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	in, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if at := strings.TrimSpace(string(in)); at != "0::/" {
		return nil
	}
	own := filepath.Join(root, ownCgroup)
	if err := os.Mkdir(own, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	pids, err := os.ReadFile(filepath.Join(root, "cgroup.procs"))
	if err != nil {
		return err
	}
	for _, pid := range strings.Fields(string(pids)) {
		if err := os.WriteFile(filepath.Join(own, "cgroup.procs"), []byte(pid), 0); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	var failed error
	for _, c := range strings.Fields(string(controllers)) {
		failed = errors.Join(failed, os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("+"+c), 0))
	}
	return failed
}

// configureDocker writes a configuration for Docker unless there is one of the
// user's. Its own, which an image saved from a container has too, it writes again:
// this container may be on another network. On the node's network Docker must leave alone what the node's own
// runtime made there, the bridge docker0 and the packet filter: it has a bridge of
// its own, without a way out, and its containers run with --network host.
func configureDocker(file, volume, dns string, own []netip.Prefix, onHost bool) error {
	if ours, err := wroteDockerConfig(file); err != nil || !ours {
		return err
	}
	type pool struct {
		Base string `json:"base"`
		Size int    `json:"size"`
	}
	config := struct {
		BIP      string   `json:"bip,omitempty"`
		Pools    []pool   `json:"default-address-pools,omitempty"`
		DNS      []string `json:"dns,omitempty"`
		DataRoot string   `json:"data-root,omitempty"`
		Bridge   string   `json:"bridge,omitempty"`
		Filter   *bool    `json:"iptables,omitempty"`
		Filter6  *bool    `json:"ip6tables,omitempty"`
		Forward  *bool    `json:"ip-forward,omitempty"`
		Restore  bool     `json:"live-restore,omitempty"`
	}{}
	if onHost {
		config.Bridge, config.Filter, config.Filter6, config.Forward = ccnet.InnerBridge, new(bool), new(bool), new(bool)
		// Without it, Docker with address pools removes docker0 every time it
		// starts but the first, whoever made it.
		config.Restore = true
		for _, p := range ccnet.InnerNetworks { // Docker passes over those the node is on
			config.Pools = append(config.Pools, pool{Base: p.String(), Size: 24})
		}
	} else if inner, ok := innerNetwork(own); ok {
		bridge := netip.PrefixFrom(inner.Addr().Next(), 24)
		config.BIP, config.Pools = bridge.String(), []pool{{Base: inner.String(), Size: 24}}
	}
	if dns != "" {
		config.DNS = strings.Split(dns, ",")
	}
	if holdsImages(volume) {
		config.DataRoot = filepath.Join(volume, dockerData)
	}
	text, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	text = append(text, '\n')
	return errors.Join(os.WriteFile(file, text, 0o644), os.WriteFile(file+writtenSuffix, text, 0o644))
}

// writtenSuffix names the copy of what configureDocker wrote, by which it tells its
// configuration from one the user made or changed.
const writtenSuffix = ".gpuworks"

// wroteDockerConfig says whether file is configureDocker's to write: it is not
// there, or is as configureDocker left it.
func wroteDockerConfig(file string) (bool, error) {
	if _, err := os.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	written, err := os.ReadFile(file + writtenSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now, err := os.ReadFile(file)
	return err == nil && bytes.Equal(now, written), err
}

// innerNetwork is the first of ccnet.InnerNetworks that the container is not on
// itself.
func innerNetwork(own []netip.Prefix) (netip.Prefix, bool) {
	for _, inner := range ccnet.InnerNetworks {
		taken := false
		for _, p := range own {
			taken = taken || p.Overlaps(inner)
		}
		if !taken {
			return inner, true
		}
	}
	return netip.Prefix{}, false
}

// ownPrefixes are the networks the container is on.
func ownPrefixes() []netip.Prefix {
	addrs, _ := net.InterfaceAddrs() // none known, none avoided
	var out []netip.Prefix
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, p.Masked())
		}
	}
	return out
}

// holdsImages reports whether Docker can keep images in dir with the overlay file
// system: not on a network share, nor on the container's own overlay.
func holdsImages(dir string) bool {
	var st unix.Statfs_t
	if dir == "" || unix.Statfs(dir, &st) != nil {
		return false
	}
	switch st.Type {
	case unix.EXT4_SUPER_MAGIC, unix.XFS_SUPER_MAGIC, unix.BTRFS_SUPER_MAGIC:
		return true
	}
	return false
}
