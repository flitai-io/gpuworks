package ccnet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// dockerDefaultPools are the addresses Docker gives networks created without a
// subnet, while daemon.json has no default-address-pools: 172.17 to 172.31.
// It goes on with 192.168.0.0/16 only once all of them are taken.
var dockerDefaultPools = []netip.Prefix{
	netip.MustParsePrefix("172.17.0.0/16"), netip.MustParsePrefix("172.18.0.0/15"),
	netip.MustParsePrefix("172.20.0.0/14"), netip.MustParsePrefix("172.24.0.0/13"),
}

// Where a replacement for Docker's pools is looked for (shared address space,
// which sites do not route), and its size: 64 networks of 254 containers.
var suggestedPools = netip.MustParsePrefix("100.64.0.0/11")

const (
	suggestedPoolBits    = 18
	suggestedNetworkBits = 24
)

// DockerSubnetOverlap says that Docker may give a new network, or already
// gave one, addresses the node uses for something else. The node then sends
// what is meant for those addresses to the containers, and may be cut off.
type DockerSubnetOverlap struct {
	Pools    []netip.Prefix // of Docker's that overlap Used
	Used     []netip.Prefix // what the node routes, asks for names or is connected to
	Networks []string       // Docker networks that overlap Used now
	// Suggested is a free pool for daemon.json, zero when there is none.
	Suggested netip.Prefix
}

// DaemonJSON is the setting that has Docker use the suggested pool.
func (o DockerSubnetOverlap) DaemonJSON() string {
	if !o.Suggested.IsValid() {
		return ""
	}
	return fmt.Sprintf(`{"default-address-pools": [{"base": "%s", "size": %d}]}`, o.Suggested, suggestedNetworkBits)
}

// CheckDockerSubnets compares the addresses Docker hands out with those the
// node uses; nil when they are apart. It only reads. What the node reaches
// through its default route shows only while a connection to it is open.
func CheckDockerSubnets(ctx context.Context, run Runner) (*DockerSubnetOverlap, error) {
	pools, err := dockerPools(ctx, run)
	if err != nil {
		return nil, err
	}
	networks, err := dockerNetworks(ctx, run)
	if err != nil {
		return nil, err
	}
	routes, err := run(ctx, "", "ip", "-4", "-o", "route", "show", "table", "all")
	if err != nil {
		return nil, fmt.Errorf("read the node's routes: %w: %s", err, strings.TrimSpace(routes))
	}
	peers, err := run(ctx, "", "ss", "-4", "-H", "-t", "-n", "state", "established")
	if err != nil {
		return nil, fmt.Errorf("read the node's connections: %w: %s", err, strings.TrimSpace(peers))
	}
	used := routed(withoutBridges(routes, networks))
	for _, addr := range Resolvers(ctx, run) {
		used = append(used, netip.PrefixFrom(addr, addr.BitLen()))
	}
	for _, addr := range connected(peers) {
		// A connection to a container is no use of its address by others.
		if !slices.ContainsFunc(networks, func(n dockerNetwork) bool { return overlaps(n.subnets, netip.PrefixFrom(addr, 32)) }) {
			used = append(used, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return overlapOf(pools, networks, used), nil
}

func overlapOf(pools []netip.Prefix, networks []dockerNetwork, used []netip.Prefix) *DockerSubnetOverlap {
	var o DockerSubnetOverlap
	taken := slices.Clone(used)
	theirs := slices.Clone(pools)
	for _, n := range networks {
		taken = append(taken, n.subnets...)
		theirs = append(theirs, n.subnets...)
		if slices.ContainsFunc(n.subnets, func(p netip.Prefix) bool { return overlaps(used, p) }) {
			o.Networks = append(o.Networks, n.name)
		}
	}
	for _, p := range pools {
		if overlaps(used, p) {
			o.Pools = append(o.Pools, p)
		}
	}
	if len(o.Pools) == 0 && len(o.Networks) == 0 {
		return nil
	}
	for _, u := range used {
		if overlaps(theirs, u) && !slices.Contains(o.Used, u) {
			o.Used = append(o.Used, u)
		}
	}
	slices.SortFunc(o.Used, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	o.Suggested, _ = freeSubnet(suggestedPools, suggestedPoolBits, taken)
	return &o
}

func overlaps(list []netip.Prefix, p netip.Prefix) bool {
	return slices.ContainsFunc(list, p.Overlaps)
}

// dockerPools are the pools the daemon hands subnets out of.
func dockerPools(ctx context.Context, run Runner) ([]netip.Prefix, error) {
	out, err := run(ctx, "", "docker", "info", "--format", "{{json .DefaultAddressPools}}")
	if err != nil {
		return nil, fmt.Errorf("read Docker's address pools: %w: %s", err, strings.TrimSpace(out))
	}
	var set []struct{ Base string }
	if err := json.Unmarshal([]byte(out), &set); err != nil {
		return nil, fmt.Errorf("read Docker's address pools: %w", err)
	}
	if len(set) == 0 {
		return dockerDefaultPools, nil
	}
	var pools []netip.Prefix
	for _, pool := range set {
		if p, err := netip.ParsePrefix(pool.Base); err == nil && p.Addr().Is4() {
			pools = append(pools, p.Masked())
		}
	}
	return pools, nil
}

// dockerNetwork is a Docker network with a subnet; bridge is its interface on
// the node, empty for other drivers.
type dockerNetwork struct {
	name, bridge string
	subnets      []netip.Prefix
}

func dockerNetworks(ctx context.Context, run Runner) ([]dockerNetwork, error) {
	ids, err := run(ctx, "", "docker", "network", "ls", "-q")
	if err != nil {
		return nil, fmt.Errorf("list Docker's networks: %w: %s", err, strings.TrimSpace(ids))
	}
	if strings.TrimSpace(ids) == "" {
		return nil, nil
	}
	out, err := run(ctx, "", "docker", append([]string{"network", "inspect", "--format", "{{json .}}"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, fmt.Errorf("read Docker's networks: %w: %s", err, strings.TrimSpace(out))
	}
	var list []dockerNetwork
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var raw struct {
			ID      string `json:"Id"`
			Name    string
			Driver  string
			Options map[string]string
			IPAM    struct{ Config []struct{ Subnet string } }
		}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return nil, fmt.Errorf("read Docker's networks: %w", err)
		}
		n := dockerNetwork{name: raw.Name, bridge: raw.Options["com.docker.network.bridge.name"]}
		if n.bridge == "" && raw.Driver == "bridge" {
			n.bridge = "br-" + raw.ID[:min(12, len(raw.ID))]
		}
		for _, c := range raw.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil && p.Addr().Is4() {
				n.subnets = append(n.subnets, p.Masked())
			}
		}
		if len(n.subnets) > 0 {
			list = append(list, n)
		}
	}
	return list, nil
}

// withoutBridges leaves out the routes to the networks' own bridges.
func withoutBridges(routes string, networks []dockerNetwork) string {
	var kept []string
	for _, line := range strings.Split(routes, "\n") {
		fields := strings.Fields(line)
		at := slices.Index(fields, "dev") + 1
		if at > 0 && at < len(fields) && slices.ContainsFunc(networks, func(n dockerNetwork) bool { return n.bridge == fields[at] }) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// connected are the other ends in the output of `ss -H -t -n state
// established`, whose last column is the peer's address and port.
func connected(out string) []netip.Addr {
	var list []netip.Addr
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		if peer, err := netip.ParseAddrPort(fields[3]); err == nil && peer.Addr().Is4() && !peer.Addr().IsLoopback() {
			list = append(list, peer.Addr())
		}
	}
	slices.SortFunc(list, netip.Addr.Compare)
	return slices.Compact(list)
}
