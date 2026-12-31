package ccnet

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
)

// A container on the node's own network has no interface or address that tells
// its packets from the node's. What tells them is the cgroup of the socket: such
// a container is made below one that the platform keeps for them, and hostChain
// refuses what sockets below it may not reach. That takes cgroup v2.

const (
	hostChain = "GPUWORKS-CC-HOST"
	// hostCgroup is the parent, a slice where systemd manages the cgroups.
	hostCgroup = "gpuworkscc"
	cgroupRoot = "sys/fs/cgroup"
)

// ErrCgroupV1: the node's cgroups cannot tell a container's packets.
var ErrCgroupV1 = errors.New("the node does not use cgroup v2, by which a container on its network is told apart")

// Host is what a container on the node's network may not reach besides
// Policy.Machines, and the peers it reaches all the same.
type Host struct {
	Reach
	// Cgroup is where the container is (EnsureHostCgroup).
	Cgroup string
	Peers  []netip.Addr
}

// EnsureHostCgroup makes the cgroup containers on the node's network are made
// below, unless it is there. root is the host's file system ("/") and systemd
// says who manages the runtime's cgroups. parent is what the runtime calls it.
//
// It has to be there before a rule names it, and a rule goes on to mean the one
// that was there then: EnsureHostFilter has to follow.
func EnsureHostCgroup(ctx context.Context, run Runner, root string, systemd bool) (parent, path string, err error) {
	base := filepath.Join(root, cgroupRoot)
	if _, err := os.Stat(filepath.Join(base, "cgroup.controllers")); err != nil {
		return "", "", ErrCgroupV1
	}
	parent, path = "/"+hostCgroup, hostCgroup
	if systemd {
		parent, path = hostCgroup+".slice", hostCgroup+".slice"
	}
	dir := filepath.Join(base, path)
	if _, err := os.Stat(dir); err == nil {
		return parent, path, nil
	}
	if !systemd {
		return parent, path, os.MkdirAll(dir, 0o755)
	}
	// A unit without a file: nothing is written and nothing reloaded, which on
	// some nodes takes the cards from the containers that run.
	out, err := run(ctx, "", "busctl", "call", "org.freedesktop.systemd1", "/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager",
		"StartTransientUnit", "ssa(sv)a(sa(sv))", path, "replace", "0", "0")
	if err != nil {
		return "", "", fmt.Errorf("make the slice %s: %w: %s", path, err, strings.TrimSpace(out))
	}
	return parent, path, nil
}

// HostCgroupInUse says whether a container on the node's network has processes.
func HostCgroupInUse(root string) bool {
	for _, path := range []string{hostCgroup, hostCgroup + ".slice"} {
		events, err := os.ReadFile(filepath.Join(root, cgroupRoot, path, "cgroup.events"))
		if err == nil && strings.Contains(string(events), "populated 1") {
			return true
		}
	}
	return false
}

// EnsureHostFilter refuses containers below h.Cgroup what they may not reach, and
// takes the rules away when h is nil. Like EnsureFilter it is to be called again
// and again.
func EnsureHostFilter(ctx context.Context, run Runner, p Policy, h *Host) error {
	out := jump{parent: "OUTPUT", chain: hostChain}
	if h == nil {
		return errors.Join(out.remove(ctx, run, "iptables"), ignoreWithoutIPv6(ctx, run, out.remove(ctx, run, "ip6tables")))
	}
	if err := loadChains(ctx, run, "iptables", renderHost(p, *h)); err != nil {
		return err
	}
	if err := out.ensure(ctx, run, "iptables"); err != nil {
		return err
	}
	err := loadChains(ctx, run, "ip6tables", renderHost6(*h))
	if err == nil {
		err = out.ensure(ctx, run, "ip6tables")
	}
	return ignoreWithoutIPv6(ctx, run, err)
}

// hostStart are the first rules of hostChain: everything but new connections of
// the containers goes on.
func hostStart(cgroup string) string {
	return "*filter\n:" + hostChain + " - [0:0]\n" +
		"-A " + hostChain + " -m cgroup ! --path " + cgroup + " -j RETURN\n" +
		"-A " + hostChain + " -o lo -j RETURN\n" +
		"-A " + hostChain + " -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN\n"
}

// renderHost is the iptables-restore input of hostChain.
func renderHost(p Policy, h Host) string {
	var b strings.Builder
	b.WriteString(hostStart(h.Cgroup))
	rule := func(format string, args ...any) { fmt.Fprintf(&b, "-A "+hostChain+format, args...) }
	for _, addr := range addresses4(h.Peers) {
		rule(" -d %s/32 -j RETURN\n", addr)
	}
	for _, resolver := range p.Resolvers {
		for _, proto := range []string{"udp", "tcp"} {
			rule(" -d %s/32 -p %s --dport 53 -j RETURN\n", resolver, proto)
		}
	}
	for _, port := range tcpPorts(p.NodePorts) {
		rule(" -p tcp --dport %s -j RETURN\n", port)
	}
	for _, addr := range addresses4(p.Machines) {
		rule(" -d %s/32"+reject, addr)
	}
	for _, prefix := range denied(h.Reach, p.Resolvers) {
		rule(" -d %s"+reject, prefix)
	}
	b.WriteString("COMMIT\n")
	return b.String()
}

// renderHost6 leaves them their peers alone: what a site denies is stated in
// IPv4, as the containers' own network is.
func renderHost6(h Host) string {
	var b strings.Builder
	b.WriteString(hostStart(h.Cgroup))
	for _, addr := range h.Peers {
		if addr.Is6() && !addr.Is4In6() {
			b.WriteString("-A " + hostChain + " -d " + addr.WithZone("").String() + "/128 -j RETURN\n")
		}
	}
	b.WriteString("-A " + hostChain + " -j REJECT\nCOMMIT\n")
	return b.String()
}
