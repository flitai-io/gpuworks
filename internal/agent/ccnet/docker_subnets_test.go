package ccnet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// dockerNode answers the commands of the check as a node does.
type dockerNode struct {
	pools, networks, routes, peers, resolv string
	failing                                string // the command that fails
}

const bridgeNetwork = `{"Name":"bridge","Id":"1116c1bb4a32ffff","Driver":"bridge","IPAM":{"Config":[{"Subnet":"172.17.0.0/16","Gateway":"172.17.0.1"}]},"Options":{"com.docker.network.bridge.name":"docker0"}}
{"Name":"host","Id":"79ece9d37194ffff","Driver":"host","IPAM":{"Config":null},"Options":{}}`

const bridgeRoutes = `172.17.0.0/16 dev docker0 proto kernel scope link src 172.17.0.1
local 172.17.0.1 dev docker0 table local proto kernel scope host src 172.17.0.1
`

func (n dockerNode) run(_ context.Context, _, name string, args ...string) (string, error) {
	command := name + " " + strings.Join(args, " ")
	if n.failing != "" && strings.HasPrefix(command, n.failing) {
		return "it broke", errors.New("exit status 1")
	}
	switch {
	case strings.HasPrefix(command, "docker info"):
		return n.pools + "\n", nil
	case command == "docker network ls -q":
		return "1116c1bb4a32\n79ece9d37194\n", nil
	case strings.HasPrefix(command, "docker network inspect"):
		return n.networks + "\n", nil
	case name == "ip":
		return n.routes, nil
	case name == "ss":
		return n.peers, nil
	case name == "sh":
		return n.resolv, nil
	}
	return "", fmt.Errorf("unexpected command %q", command)
}

func TestDockerSubnetsAreHeldAgainstWhatTheNodeUses(t *testing.T) {
	const lan = "default via 10.0.0.1 dev eth0 proto dhcp\n10.0.0.0/8 dev eth0 proto kernel scope link src 10.0.0.5\n"
	// All are nodes with Docker's own bridge on 172.17.0.0/16.
	for name, c := range map[string]struct {
		node     dockerNode
		used     string // "" is no overlap
		networks string
	}{
		"nothing of the site's is in 172.16.0.0/12": {node: dockerNode{pools: "null", routes: lan}},
		"a 192.168 network is no conflict":          {node: dockerNode{pools: "null", routes: "192.168.1.0/24 dev eth0 scope link\n"}},
		"a container's connection is not the site's": {node: dockerNode{pools: "null", routes: lan,
			peers: "0 0 172.17.0.1:43210 172.17.0.2:80\n0 0 10.0.0.5:22 10.0.0.9:50000\n"}},
		"the node is in it": {node: dockerNode{pools: "null", routes: "172.20.0.0/16 dev eth0 proto kernel scope link src 172.20.0.5\n"}, used: "172.20.0.0/16"},
		"a user of the node is, behind the default route": {node: dockerNode{pools: "null", routes: lan,
			peers: "0 0 10.0.0.5:22 172.24.3.9:50000\n0 0 10.0.0.5:22 172.24.3.9:50001\n"}, used: "172.24.3.9/32"},
		"a DNS server is, where Docker's bridge already hides it": {node: dockerNode{pools: "null", routes: lan,
			resolv: "nameserver 172.17.0.53\n"}, used: "172.17.0.53/32", networks: "bridge"},
		"other pools are configured":            {node: dockerNode{pools: `[{"Base":"100.64.200.0/22","Size":24}]`, routes: "172.20.0.0/16 dev eth0 scope link\n"}},
		"the configured pool is the node's too": {node: dockerNode{pools: `[{"Base":"10.0.0.0/16","Size":24}]`, routes: lan}, used: "10.0.0.0/8"},
	} {
		t.Run(name, func(t *testing.T) {
			c.node.networks = bridgeNetwork
			c.node.routes += bridgeRoutes
			o, err := CheckDockerSubnets(context.Background(), c.node.run)
			if err != nil {
				t.Fatal(err)
			}
			if o == nil {
				if c.used != "" {
					t.Fatal("no overlap found")
				}
				return
			}
			var used []string
			for _, u := range o.Used {
				used = append(used, u.String())
			}
			if strings.Join(used, " ") != c.used || strings.Join(o.Networks, " ") != c.networks || len(o.Pools) == 0 {
				t.Fatalf("overlap = %+v", o)
			}
			if got := o.DaemonJSON(); got != `{"default-address-pools": [{"base": "100.64.0.0/18", "size": 24}]}` {
				t.Errorf("setting = %s", got)
			}
		})
	}
}

func TestTheSuggestedPoolIsFree(t *testing.T) {
	node := dockerNode{pools: "null", networks: bridgeNetwork, routes: "172.20.0.0/16 dev eth0 scope link\n100.64.0.0/16 dev wg0 scope link\n"}
	o, err := CheckDockerSubnets(context.Background(), node.run)
	if err != nil || o == nil || o.Suggested.String() != "100.65.0.0/18" {
		t.Fatalf("overlap = %+v, %v", o, err)
	}
	node.routes += "100.64.0.0/10 dev wg1 scope link\n"
	if o, err = CheckDockerSubnets(context.Background(), node.run); err != nil || o == nil || o.DaemonJSON() != "" {
		t.Fatalf("with no free pool = %+v, %v", o, err)
	}
}

func TestDockerSubnetsUnreadIsNoVerdict(t *testing.T) {
	for _, failing := range []string{"docker info", "docker network ls", "docker network inspect", "ip", "ss"} {
		node := dockerNode{pools: "null", networks: bridgeNetwork, failing: failing}
		if o, err := CheckDockerSubnets(context.Background(), node.run); err == nil || o != nil {
			t.Errorf("%s failed: %+v, %v", failing, o, err)
		}
	}
	for _, node := range []dockerNode{{pools: "?", networks: bridgeNetwork}, {pools: "null", networks: "?"}} {
		if _, err := CheckDockerSubnets(context.Background(), node.run); err == nil {
			t.Errorf("an answer that is no JSON was taken: %+v", node)
		}
	}
	if got := connected("garbage\n0 0 127.0.0.1:1 127.0.0.1:2\n0 0 10.0.0.5:22 10.0.0.9:3\n"); !slices.Equal([]string{"10.0.0.9"}, func() (s []string) {
		for _, a := range got {
			s = append(s, a.String())
		}
		return
	}()) {
		t.Errorf("connected = %v", got)
	}
}
