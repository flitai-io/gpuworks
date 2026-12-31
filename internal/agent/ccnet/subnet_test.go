package ccnet

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// nodeRoutes is `ip -4 -o route show table all` of a node behind a VPN whose
// office network is in a table of its own.
const nodeRoutes = `default via 172.19.0.2 dev tun0 table 2022
0.0.0.0/1 via 10.8.0.1 dev tun1
172.30.0.0/16 via 172.19.0.2 dev tun0 table 2022
default via 10.0.0.1 dev enp1s0 proto dhcp metric 100
10.0.0.0/8 dev enp1s0 proto kernel scope link src 10.0.28.247 metric 100
100.96.1.7 dev wg0 scope link
blackhole 100.96.4.0/24 proto bird
local 10.0.28.247 dev enp1s0 table local proto kernel scope host src 10.0.28.247
broadcast 10.255.255.255 dev enp1s0 table local proto kernel scope link src 10.0.28.247
`

func TestTheSubnetIsOneTheNodeDoesNotRoute(t *testing.T) {
	used := routed(nodeRoutes)
	for _, c := range []struct{ pool, want string }{
		{"100.96.0.0/16", "100.96.8.0/22"}, // past a host route and a refused network
		{"100.97.0.0/16", "100.97.0.0/22"},
		{"100.97.5.9/24", "100.97.5.0/24"}, // smaller than a subnet: used whole
		{"172.30.0.0/16", ""},
		{"10.4.0.0/16", ""},
		{"fd00::/64", ""},
	} {
		got, err := freeSubnet(netip.MustParsePrefix(c.pool), subnetBits, used)
		if (err != nil) != (c.want == "") || (err == nil && got.String() != c.want) {
			t.Errorf("%s: %s %v, want %q", c.pool, got, err, c.want)
		}
	}
	if _, err := freeSubnet(netip.Prefix{}, subnetBits, nil); err == nil {
		t.Error("a subnet out of no network")
	}
}

func TestTheRuntimeNeverPicksTheSubnet(t *testing.T) {
	pool := netip.MustParsePrefix("100.96.0.0/16")
	var created []string
	var routesErr error
	run := func(_ context.Context, _, name string, args ...string) (string, error) {
		switch {
		case name == "ip":
			return nodeRoutes, routesErr
		case args[1] == "create":
			created = args
			return "", nil
		}
		return "no such network", errors.New("exit status 1")
	}
	if err := EnsureNetwork(t.Context(), run, "docker", pool); err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(created, "--subnet"); i < 0 || created[i+1] != "100.96.8.0/22" {
		t.Fatalf("created with %v", created)
	}
	// Without the routes no network is made, not one that may cut the node off.
	created, routesErr = nil, errors.New("executable file not found")
	if err := EnsureNetwork(t.Context(), run, "docker", pool); err == nil || !strings.Contains(err.Error(), "routes") || created != nil {
		t.Fatalf("err %v, created with %v", err, created)
	}
	if err := EnsureCNINetwork(t.Context(), run, "nerdctl", configIn(t.TempDir()), pool); err == nil || created != nil {
		t.Fatalf("nerdctl: err %v, created with %v", err, created)
	}
}
