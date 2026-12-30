package ccnet

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func prefixes(list ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range list {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

func TestWhatIsAllowedIsCutOutOfWhatIsDenied(t *testing.T) {
	resolver := []netip.Addr{netip.MustParseAddr("192.168.1.53"), netip.MustParseAddr("169.254.169.253")}
	p := Reach{Allow: prefixes("10.1.0.0/16", "8.8.8.8/32"), Deny: prefixes("0.0.0.0/0")}
	list := denied(p, resolver)
	for addr, want := range map[string]bool{
		"10.1.0.0": false, "10.1.255.255": false, "10.0.255.255": true, "10.2.0.0": true, "8.8.8.8": false, "8.8.8.9": true,
		"0.0.0.0": true, "255.255.255.255": true, "169.254.169.254": true, "100.100.100.200": true,
		"192.168.1.53": false, "169.254.169.253": false, "192.168.1.52": true,
	} {
		got := slices.ContainsFunc(list, func(n netip.Prefix) bool { return n.Contains(netip.MustParseAddr(addr)) })
		if got != want {
			t.Errorf("%s denied = %v, want %v", addr, got, want)
		}
	}
	rules := render(Policy{Reach: p, Resolvers: resolver})
	for _, r := range resolver {
		if !strings.Contains(rules, "-d "+r.String()+"/32 -p udp ! --dport 53 -j REJECT") {
			t.Errorf("only port 53 of the resolver %s is to be open:\n%s", r, rules)
		}
	}
	// The metadata stays denied although the site allows its network.
	if got := denied(Reach{Allow: prefixes("169.254.0.0/16", "100.64.0.0/10")}, nil); !slices.Equal(got, metadata) {
		t.Errorf("denied = %v", got)
	}
}

func TestResolversAreTheOnesOutsideTheNode(t *testing.T) {
	n := &node{resolvConf: "# made by hand\nnameserver 127.0.0.53\nsearch example.test\nnameserver 10.0.0.2 \nnameserver fd00::1\nnameserver 10.0.0.2\nnameserver bad\nnameserver 1.1.1.1\n"}
	got := Resolvers(context.Background(), n.run)
	if want := []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("10.0.0.2")}; !slices.Equal(got, want) {
		t.Fatalf("resolvers = %v, want %v", got, want)
	}
}
