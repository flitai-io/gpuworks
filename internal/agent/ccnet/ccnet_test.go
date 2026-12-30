package ccnet

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// node is a packet filter with the two parent chains.
type node struct {
	resolvConf string
	rules      map[string][]string
	rules6     map[string][]string
	restored   string
	restore6   string
	noIPv6     bool
	// unreadable: the node does not say whether it has IPv6.
	unreadable bool
	noDocker   bool
	fail       string
	// disorder: this many loads put a chain's last rule first.
	disorder int
	// twice: this many listings of INPUT show every rule twice.
	twice int
	calls []string
}

// load replaces the chains a restore input declares.
func (n *node) load(rules map[string][]string, input string) {
	for _, line := range strings.Split(input, "\n") {
		if name, ok := strings.CutPrefix(line, ":"); ok {
			rules[strings.Fields(name)[0]] = nil
		}
		if strings.HasPrefix(line, "-A ") {
			chain := strings.Fields(line)[1]
			rules[chain] = append(rules[chain], line)
		}
	}
	if n.disorder > 0 {
		n.disorder--
		in := rules["GPUWORKS-CC-IN"]
		rules["GPUWORKS-CC-IN"] = append([]string{in[len(in)-1]}, in[:len(in)-1]...)
	}
}

func (n *node) run(_ context.Context, stdin, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	n.calls = append(n.calls, line)
	if n.fail != "" && strings.Contains(line, n.fail) {
		return "Permission denied", errors.New("exit status 4")
	}
	switch name {
	case "iptables-restore":
		n.restored = stdin
		n.load(n.rules, stdin)
		return "", nil
	case "ip6tables-restore":
		n.restore6 = stdin
		if n.rules6 == nil {
			n.rules6 = map[string][]string{}
		}
		n.load(n.rules6, stdin)
		return "", nil
	case "sh":
		if strings.Contains(line, "resolv.conf") {
			return n.resolvConf, nil
		}
		if n.noIPv6 {
			return "", nil
		}
		if n.unreadable {
			return "cat: /proc/net/if_inet6: Permission denied", errors.New("exit status 1")
		}
		return "00000000000000000000000000000001 01 80 10 80 lo\n", nil
	}
	rules := n.rules
	if name == "ip6tables" {
		if n.rules6 == nil {
			n.rules6 = map[string][]string{}
		}
		rules = n.rules6
	}
	args = args[2:] // -w 5
	switch args[0] {
	case "-n":
		if n.noDocker {
			return "No chain/target/match by that name.", errors.New("exit status 1")
		}
	case "-S":
		out := "-N " + args[1] + "\n"
		if n.twice > 0 && args[1] == "INPUT" {
			n.twice--
			out += strings.Join(rules[args[1]], "\n") + "\n"
		}
		for _, r := range rules[args[1]] {
			out += r + "\n"
		}
		return out, nil
	case "-I":
		rules[args[1]] = append([]string{"-A " + args[1] + " " + strings.Join(args[3:], " ")}, rules[args[1]]...)
	case "-D":
		i := slices.Index(rules[args[1]], "-A "+args[1]+" "+strings.Join(args[2:], " "))
		if i < 0 {
			return "Bad rule (does a matching rule exist in that chain?).", errors.New("exit status 1")
		}
		rules[args[1]] = slices.Delete(rules[args[1]], i, i+1)
	}
	return "", nil
}

const (
	fwdJump = "-A DOCKER-USER -i gwcc0 -j GPUWORKS-CC-FWD"
	inJump  = "-A INPUT -i gwcc0 -j GPUWORKS-CC-IN"
	inJump2 = "-A INPUT -i gwcc0 -m comment --comment gpuworks -j GPUWORKS-CC-IN"
	fwJump2 = "-A DOCKER-USER -i gwcc0 -m comment --comment gpuworks -j GPUWORKS-CC-FWD"
	topJump = "-A FORWARD -i gwcc0 -j GPUWORKS-CC-FWD"
)

func TestFilterPutsItsJumpsFirstAndLeavesOtherRulesAlone(t *testing.T) {
	n := &node{rules: map[string][]string{
		"DOCKER-USER": {"-A DOCKER-USER -s 10.0.0.0/8 -j ACCEPT", fwdJump},
		"INPUT":       {"-A INPUT -p tcp --dport 22 -j ACCEPT"},
		"FORWARD":     {"-A FORWARD -j CNI-FORWARD"},
	}}
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(n.rules["DOCKER-USER"], "\n"); got != fwJump2+"\n-A DOCKER-USER -s 10.0.0.0/8 -j ACCEPT" {
		t.Fatalf("DOCKER-USER:\n%s", got)
	}
	if got := strings.Join(n.rules["INPUT"], "\n"); got != inJump+"\n-A INPUT -p tcp --dport 22 -j ACCEPT" {
		t.Fatalf("INPUT:\n%s", got)
	}
	// Ahead of CNI's chain, which accepts what a container sends.
	if got := strings.Join(n.rules["FORWARD"], "\n"); got != topJump+"\n-A FORWARD -j CNI-FORWARD" {
		t.Fatalf("FORWARD:\n%s", got)
	}
	n.calls = nil
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range n.calls {
		if strings.Contains(c, " -I ") || strings.Contains(c, " -D ") {
			t.Fatalf("a second run changed a rule: %s", c)
		}
	}
}

func TestJumpsAreReplacedWithoutTouchingOtherRules(t *testing.T) {
	const other, ssh = "-A INPUT -s 10.0.0.0/8 -j ACCEPT", "-A INPUT -p tcp --dport 22 -j ACCEPT"
	for name, c := range map[string]struct {
		before []string
		twice  int
		want   string
	}{
		"several":           {before: []string{other, inJump, inJump2, inJump, ssh}, want: inJump2},
		"doubled":           {before: []string{inJump2, inJump2, other, ssh}, want: inJump},
		"a listing doubled": {before: []string{inJump, other, ssh}, twice: 1, want: inJump2},
	} {
		n := &node{rules: map[string][]string{"INPUT": c.before}, twice: c.twice}
		if err := EnsureFilter(t.Context(), n.run, Policy{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := n.rules["INPUT"]; !slices.Equal(got, []string{c.want, other, ssh}) {
			t.Fatalf("%s: %v", name, got)
		}
	}
}

func TestFilterUsesOnlyForwardWithoutDockersChain(t *testing.T) {
	n := &node{rules: map[string][]string{}, noDocker: true}
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err != nil {
		t.Fatal(err)
	}
	if len(n.rules["FORWARD"]) != 1 || len(n.rules["DOCKER-USER"]) != 0 {
		t.Fatalf("rules: %v", n.rules)
	}
}

func TestFilterReportsWhatItCouldNotSet(t *testing.T) {
	n := &node{rules: map[string][]string{}, fail: "iptables-restore"}
	if err := EnsureFilter(t.Context(), n.run, Policy{}); !errors.Is(err, ErrNoFilter) || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("err = %v", err)
	}
	n.fail = "iptables -w 5 -I INPUT"
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err == nil {
		t.Fatal("a jump that was not added is not an error")
	}
}

func TestAFilterLoadedInAnotherOrderIsLoadedAgain(t *testing.T) {
	n := &node{rules: map[string][]string{}, disorder: 2}
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err != nil {
		t.Fatal(err)
	}
	if in := n.rules["GPUWORKS-CC-IN"]; !strings.Contains(in[len(in)-1], "REJECT") {
		t.Fatalf("INPUT chain: %v", in)
	}
	n.disorder = loadAttempts
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err == nil || !strings.Contains(err.Error(), "GPUWORKS-CC-IN") {
		t.Fatalf("a chain that stays out of order: %v", err)
	}
}

// A rule that accepts or returns would open the forward chain, were the order
// of its rules ever another than the one written.
func TestTheForwardChainOnlyRefuses(t *testing.T) {
	for _, rules := range []string{render(Policy{Reach: Reach{Allow: prefixes("10.1.0.0/16"), Deny: prefixes("10.0.0.0/8")}, Own: map[netip.Addr]Reach{netip.MustParseAddr("100.96.0.5"): {Deny: prefixes("0.0.0.0/0")}}, Resolvers: []netip.Addr{netip.MustParseAddr("10.2.0.53")}, NodePorts: []int{8800}}), render6()} {
		got := append(targets(rules, forwardChain), targets(rules, ownChain)...)
		if len(got) == 0 {
			t.Fatal("no rules")
		}
		for _, target := range got {
			if target != "REJECT" && target != "DROP" && target != ownChain {
				t.Fatalf("targets = %v", got)
			}
		}
	}
}

func TestPolicyRendersDeniedNetworksAndNodePorts(t *testing.T) {
	got := render(Policy{Reach: Reach{Deny: prefixes("10.9.8.7/16", "10.9.0.0/16", "fd00::/8")},
		Own:       map[netip.Addr]Reach{netip.MustParseAddr("100.96.0.7"): {}, netip.MustParseAddr("100.96.0.5"): {Allow: prefixes("128.0.0.0/1"), Deny: prefixes("0.0.0.0/0")}},
		NodePorts: []int{8800, 443, 8800, 0}})
	want := `*filter
:GPUWORKS-CC-FWD - [0:0]
:GPUWORKS-CC-OWN - [0:0]
:GPUWORKS-CC-IN - [0:0]
-A GPUWORKS-CC-FWD -o gwcc0 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-FWD -s 100.96.0.5/32 -g GPUWORKS-CC-OWN
-A GPUWORKS-CC-FWD -s 100.96.0.7/32 -g GPUWORKS-CC-OWN
-A GPUWORKS-CC-FWD -d 169.254.0.0/16 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-FWD -d 100.100.100.200/32 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-FWD -d 10.9.0.0/16 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-OWN -o gwcc0 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-OWN -s 100.96.0.5/32 -d 169.254.0.0/16 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-OWN -s 100.96.0.5/32 -d 100.100.100.200/32 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-OWN -s 100.96.0.5/32 -d 0.0.0.0/1 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-OWN -s 100.96.0.7/32 -d 169.254.0.0/16 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-OWN -s 100.96.0.7/32 -d 100.100.100.200/32 -j REJECT --reject-with icmp-admin-prohibited
-A GPUWORKS-CC-IN -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
-A GPUWORKS-CC-IN -p udp --dport 53 -j ACCEPT
-A GPUWORKS-CC-IN -p tcp --dport 53 -j ACCEPT
-A GPUWORKS-CC-IN -p tcp --dport 443 -j ACCEPT
-A GPUWORKS-CC-IN -p tcp --dport 8800 -j ACCEPT
-A GPUWORKS-CC-IN -j REJECT --reject-with icmp-admin-prohibited
COMMIT
`
	if got != want {
		t.Fatalf("got:\n%s", got)
	}
}

func TestNetworkThatLetsContainersTalkIsRefused(t *testing.T) {
	answers := map[string]string{}
	created := 0
	run := func(_ context.Context, _, name string, args ...string) (string, error) {
		if name == "ip" {
			return "", nil
		}
		if args[1] == "create" {
			created++
			return "", nil
		}
		if a, ok := answers["inspect"]; ok {
			return a, nil
		}
		return "no such network", errors.New("exit status 1")
	}
	if err := EnsureNetwork(t.Context(), run, "docker", testPool); err != nil || created != 1 {
		t.Fatalf("err %v, created %d", err, created)
	}
	answers["inspect"] = "gwcc0|false\n"
	if err := EnsureNetwork(t.Context(), run, "docker", testPool); err != nil || created != 1 {
		t.Fatalf("err %v, created %d", err, created)
	}
	answers["inspect"] = "gwcc0|true\n"
	if err := EnsureNetwork(t.Context(), run, "docker", testPool); err == nil {
		t.Fatal("a network with inter-container traffic was accepted")
	}
}

func TestIPv6FromContainersIsRefused(t *testing.T) {
	n := &node{rules: map[string][]string{}}
	if err := EnsureFilter(t.Context(), n.run, Policy{NodePorts: []int{8800}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(n.restore6, "-A GPUWORKS-CC-IN -j DROP") || !strings.Contains(n.restore6, "-A GPUWORKS-CC-FWD -j DROP") ||
		strings.Contains(n.restore6, "8800") {
		t.Fatalf("IPv6 rules:\n%s", n.restore6)
	}
	if len(n.rules6["INPUT"]) != 1 || len(n.rules6["FORWARD"]) != 1 {
		t.Fatalf("IPv6 jumps: %v", n.rules6)
	}
	// Reported where the node speaks IPv6, not where it cannot.
	n.fail = "ip6tables-restore"
	if err := EnsureFilter(t.Context(), n.run, Policy{}); !errors.Is(err, ErrNoFilter) {
		t.Fatalf("err = %v", err)
	}
	n.unreadable = true
	if err := EnsureFilter(t.Context(), n.run, Policy{}); !errors.Is(err, ErrNoFilter) {
		t.Fatalf("a node that does not say whether it has IPv6: %v", err)
	}
	n.unreadable = false
	n.noIPv6 = true
	if err := EnsureFilter(t.Context(), n.run, Policy{}); err != nil {
		t.Fatalf("without IPv6: %v", err)
	}
}
