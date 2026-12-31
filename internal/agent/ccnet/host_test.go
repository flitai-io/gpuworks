package ccnet

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func addrs(list ...string) (out []netip.Addr) {
	for _, a := range list {
		out = append(out, netip.MustParseAddr(a))
	}
	return out
}

func TestAContainerOnTheNodesNetworkReachesItsPeersAndNoOtherMachine(t *testing.T) {
	p := Policy{Machines: addrs("10.0.0.12", "10.0.0.11", "10.0.0.30", "fd00::30"), Resolvers: addrs("10.0.0.2"), NodePorts: []int{8800}}
	h := &Host{Cgroup: "gpuworkscc.slice", Peers: addrs("10.0.0.11", "10.0.0.12", "10.0.0.11", "fd00::12"),
		Reach: Reach{Deny: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, Allow: []netip.Prefix{netip.MustParsePrefix("10.128.0.0/9")}}}
	other := "-A OUTPUT -j ACCEPT"
	n := &node{rules: map[string][]string{"OUTPUT": {other}}}
	if err := EnsureHostFilter(t.Context(), n.run, p, h); err != nil {
		t.Fatal(err)
	}
	const want = `*filter
:GPUWORKS-CC-HOST - [0:0]
-A GPUWORKS-CC-HOST -m cgroup ! --path gpuworkscc.slice -j RETURN
-A GPUWORKS-CC-HOST -o lo -j RETURN
-A GPUWORKS-CC-HOST -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
-A GPUWORKS-CC-HOST -d 10.0.0.11/32 -j RETURN
-A GPUWORKS-CC-HOST -d 10.0.0.12/32 -j RETURN
-A GPUWORKS-CC-HOST -d 10.0.0.2/32 -p udp --dport 53 -j RETURN
-A GPUWORKS-CC-HOST -d 10.0.0.2/32 -p tcp --dport 53 -j RETURN
-A GPUWORKS-CC-HOST -p tcp --dport 8800 -j RETURN
-A GPUWORKS-CC-HOST -d 10.0.0.11/32 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-HOST -d 10.0.0.12/32 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-HOST -d 10.0.0.30/32 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-HOST -d 169.254.0.0/16 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-HOST -d 100.100.100.200/32 -j REJECT --reject-with icmp-admin-prohibited
`
	if !strings.HasPrefix(n.restored, want) || strings.Contains(n.restored, "-d 10.128.0.0/9") || !strings.HasSuffix(n.restored, "COMMIT\n") {
		t.Errorf("rules:\n%s", n.restored)
	}
	if !strings.Contains(n.restore6, "-d fd00::12/128 -j RETURN\n-A GPUWORKS-CC-HOST -j REJECT\n") || strings.Contains(n.restore6, "fd00::30") {
		t.Errorf("IPv6 rules:\n%s", n.restore6)
	}
	jump := "-A OUTPUT -j GPUWORKS-CC-HOST"
	if got := strings.Join(n.rules["OUTPUT"], "\n"); got != jump+"\n"+other {
		t.Errorf("OUTPUT:\n%s", got)
	}
	// Gone with the container, and nothing else with them.
	for range 2 {
		if err := EnsureHostFilter(t.Context(), n.run, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(n.rules["OUTPUT"], "\n"); got != other || len(n.rules6["OUTPUT"]) != 0 {
		t.Errorf("OUTPUT after the container: %s, IPv6 %v", got, n.rules6["OUTPUT"])
	}
}

func TestTheHostFilterReportsWhatItCouldNotSet(t *testing.T) {
	h := &Host{Cgroup: "gpuworkscc"}
	for _, fail := range []string{"iptables-restore", "iptables -w 5 -I OUTPUT", "ip6tables-restore"} {
		n := &node{rules: map[string][]string{}, fail: fail}
		if err := EnsureHostFilter(t.Context(), n.run, Policy{}, h); err == nil {
			t.Errorf("no error although %s failed", fail)
		}
	}
	n := &node{rules: map[string][]string{}, fail: "ip6tables", noIPv6: true}
	if err := EnsureHostFilter(t.Context(), n.run, Policy{}, h); err != nil {
		t.Errorf("a node without IPv6: %v", err)
	}
}

func TestOrdinaryContainersReachNoMachineOfOthers(t *testing.T) {
	n := &node{rules: map[string][]string{}}
	if err := EnsureFilter(t.Context(), n.run, Policy{Machines: addrs("10.0.0.12", "fd00::1"), NodePorts: []int{8800}}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(n.rules["GPUWORKS-CC-MACH"], "\n")
	if got != "-A GPUWORKS-CC-MACH -p tcp --dport 8800 -j RETURN\n-A GPUWORKS-CC-MACH -d 10.0.0.12/32 -j REJECT --reject-with icmp-admin-prohibited" {
		t.Errorf("machines:\n%s", got)
	}
	if fwd := n.rules["GPUWORKS-CC-FWD"]; fwd[1] != "-A GPUWORKS-CC-FWD -m conntrack --ctstate NEW -j GPUWORKS-CC-MACH" {
		t.Errorf("forward:\n%s", strings.Join(fwd, "\n"))
	}
}

func TestTheHostCgroupIsMadeOnce(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "sys/fs/cgroup")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	var calls []string
	run := func(_ context.Context, _, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return "", os.MkdirAll(filepath.Join(base, "gpuworkscc.slice"), 0o755)
	}
	if _, _, err := EnsureHostCgroup(t.Context(), run, root, true); !errors.Is(err, ErrCgroupV1) {
		t.Fatalf("cgroup v1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(base, "cgroup.controllers"), []byte("cpu memory"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		parent, path, err := EnsureHostCgroup(t.Context(), run, root, true)
		if err != nil || parent != "gpuworkscc.slice" || path != "gpuworkscc.slice" {
			t.Fatalf("systemd: %q %q %v", parent, path, err)
		}
	}
	if len(calls) != 1 || !strings.Contains(calls[0], "StartTransientUnit") || strings.Contains(calls[0], "Reload") {
		t.Errorf("calls: %v", calls)
	}
	parent, path, err := EnsureHostCgroup(t.Context(), run, root, false)
	if _, there := os.Stat(filepath.Join(base, "gpuworkscc")); err != nil || there != nil || parent != "/gpuworkscc" || path != "gpuworkscc" {
		t.Errorf("cgroupfs: %q %q %v %v", parent, path, err, there)
	}
	broken := func(context.Context, string, string, ...string) (string, error) {
		return "Access denied", errors.New("exit status 1")
	}
	if err := os.Remove(filepath.Join(base, "gpuworkscc.slice")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := EnsureHostCgroup(t.Context(), broken, root, true); err == nil || !strings.Contains(err.Error(), "Access denied") {
		t.Errorf("systemd refuses: %v", err)
	}
}
