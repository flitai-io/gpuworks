// Package ccnet keeps the network compute containers run on (ADR 0173): a
// bridge of their own on which containers do not reach each other, and packet
// filter chains of the agent's own that keep them from the node itself, the
// cloud metadata address and the networks the site denies. Everything else
// (the internet, the site's network, the platform's gateway) stays reachable.
//
// The agent owns three chains and one jump to each of the first two. It never
// edits another rule.
package ccnet

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Names on the node.
const (
	// Network is the container network, Bridge its interface: rules match by
	// interface, so they need no address.
	Network = "gpuworks-compute-containers"
	Bridge  = "gwcc0"

	forwardChain = "GPUWORKS-CC-FWD"
	inputChain   = "GPUWORKS-CC-IN"
	// ownChain is where forwardChain sends containers that reach something else
	// than the others.
	ownChain   = "GPUWORKS-CC-OWN"
	dockerUser = "DOCKER-USER"
)

// metadata is where clouds answer a machine about itself, its credentials
// included: a link-local address (169.254.169.254 and its like) on most,
// 100.100.100.200 on Alibaba Cloud.
var metadata = []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("100.100.100.200/32")}

// Runner runs a command on the node with stdin and returns its combined
// output.
type Runner func(ctx context.Context, stdin, name string, args ...string) (string, error)

// Reach is what containers may not reach: Deny, but for what of it is in Allow.
type Reach struct{ Allow, Deny []netip.Prefix }

// Policy is what the containers may not reach, and what of the node they may.
type Policy struct {
	Reach
	// Own are the containers, by address, that have a reach of their own
	// instead.
	Own map[netip.Addr]Reach
	// Resolvers are the node's DNS servers, which containers ask in its
	// stead: names resolve whatever Deny covers.
	Resolvers []netip.Addr
	// NodePorts are TCP ports of the node itself they may reach: the
	// platform's, when its server runs on this node.
	NodePorts []int
}

// EnsureNetwork creates the network when the runtime (docker or nerdctl) has
// none. An existing one that lets containers reach each other is refused
// rather than used. A new one gets a subnet of pool that is free on the node.
func EnsureNetwork(ctx context.Context, run Runner, cli string, pool netip.Prefix) error {
	const format = `{{index .Options "com.docker.network.bridge.name"}}|{{index .Options "com.docker.network.bridge.enable_icc"}}`
	out, err := run(ctx, "", cli, "network", "inspect", "--format", format, Network)
	if err == nil {
		if got := strings.TrimSpace(out); got != Bridge+"|false" {
			return fmt.Errorf("network %s exists with other options (%s): remove it", Network, got)
		}
		return nil
	}
	args, err := createArgs(ctx, run, pool,
		"--opt", "com.docker.network.bridge.name="+Bridge,
		"--opt", "com.docker.network.bridge.enable_icc=false")
	if err != nil {
		return err
	}
	if out, err := run(ctx, "", cli, args...); err != nil {
		return fmt.Errorf("create network %s: %w: %s", Network, err, strings.TrimSpace(out))
	}
	return nil
}

// ErrNoFilter: the node has no iptables the agent can use.
var ErrNoFilter = errors.New("iptables is not usable on this node")

// EnsureFilter brings the agent's chains to the policy, each replaced in one
// step, and puts the jumps to them first. Calling it again changes nothing;
// call it periodically: a firewall reload drops the rules.
func EnsureFilter(ctx context.Context, run Runner, p Policy) error {
	if err := ensureChains(ctx, run, "iptables", render(p), dockerUser); err != nil {
		return err
	}
	// The network is IPv4 only, yet every interface on it has a link-local
	// IPv6 address: without rules of their own, containers reach whatever
	// listens on the node over it.
	err := ensureChains(ctx, run, "ip6tables", render6(), "")
	if err == nil {
		return nil
	}
	addresses, readErr := run(ctx, "", "sh", "-c", "[ ! -e /proc/net/if_inet6 ] || cat /proc/net/if_inet6")
	if readErr != nil || strings.TrimSpace(addresses) != "" {
		return err
	}
	return nil // the node has no IPv6 to reach
}

// ensureChains loads the chains with tool's restore and puts the jumps to
// them first; alsoIn is a second chain the forward jump goes to when the node
// has it.
func ensureChains(ctx context.Context, run Runner, tool, rules, alsoIn string) error {
	if err := loadChains(ctx, run, tool, rules); err != nil {
		return err
	}
	// FORWARD itself, ahead of the chains a runtime or CNI plugin put there:
	// CNI's accepts everything a container sends. Docker's own chain too,
	// which stays first when docker restarts and puts its jumps back on top.
	if err := ensureJump(ctx, run, tool, "FORWARD", forwardChain); err != nil {
		return err
	}
	if alsoIn != "" {
		if _, err := run(ctx, "", tool, "-w", "5", "-n", "-L", alsoIn); err == nil {
			if err := ensureJump(ctx, run, tool, alsoIn, forwardChain); err != nil {
				return err
			}
		}
	}
	return ensureJump(ctx, run, tool, "INPUT", inputChain)
}

// loadAttempts bounds how often a change that came out wrong is repeated.
const loadAttempts = 3

// loadChains loads the chains and reads them back. On a node where other
// programs change the packet filter all the time, a load that succeeded was
// seen with its rules in another order.
func loadChains(ctx context.Context, run Runner, tool, rules string) error {
	var wrong string
	for range loadAttempts {
		if out, err := run(ctx, rules, tool+"-restore", "-w", "5", "--noflush"); err != nil {
			return fmt.Errorf("%w: %w: %s", ErrNoFilter, err, strings.TrimSpace(out))
		}
		wrong = ""
		for _, chain := range declared(rules) {
			out, err := run(ctx, "", tool, "-w", "5", "-S", chain)
			if err != nil {
				return fmt.Errorf("list %s: %w: %s", chain, err, strings.TrimSpace(out))
			}
			if want, got := targets(rules, chain), targets(out, chain); !slices.Equal(want, got) {
				wrong = fmt.Sprintf("%s of %s has the rules %v instead of %v", chain, tool, got, want)
			}
		}
		if wrong == "" {
			return nil
		}
	}
	return errors.New(wrong)
}

// declared are the chains the restore input rules replaces.
func declared(rules string) []string {
	var out []string
	for _, line := range strings.Split(rules, "\n") {
		if name, ok := strings.CutPrefix(line, ":"); ok {
			out = append(out, strings.Fields(name)[0])
		}
	}
	return out
}

// targets are what the rules of chain do, in order. The tools print the rest
// of a rule in a form of their own.
func targets(rules, chain string) []string {
	var out []string
	for _, line := range strings.Split(rules, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "-A" || fields[1] != chain {
			continue
		}
		target := ""
		if i := slices.IndexFunc(fields, func(f string) bool { return f == "-j" || f == "-g" }); i >= 0 && i+1 < len(fields) {
			target = fields[i+1]
		}
		out = append(out, target)
	}
	return out
}

// jumpForms are two spellings of the jump to chain. A new one goes in under the
// spelling the old one does not have, so that the old one can be taken out by
// what it says: by its number, a rule somebody else moved there would go.
func jumpForms(chain string) [2][]string {
	return [2][]string{
		{"-i", Bridge, "-j", chain},
		{"-i", Bridge, "-m", "comment", "--comment", "gpuworks", "-j", chain},
	}
}

// ensureJump makes the jump to chain the first rule of parent, and the only
// one: a rule before it could accept what it refuses. It looks again after a
// change, since other programs change the same chain.
func ensureJump(ctx context.Context, run Runner, tool, parent, chain string) error {
	var failed error
	for range loadAttempts {
		out, err := run(ctx, "", tool, "-w", "5", "-S", parent)
		if err != nil {
			return fmt.Errorf("list %s: %w: %s", parent, err, strings.TrimSpace(out))
		}
		first, count := findJumps(out, parent, chain)
		if first && count[0]+count[1] == 1 {
			return nil
		}
		if failed, err = replaceJumps(ctx, run, tool, parent, chain, count); err != nil {
			return err
		}
	}
	if failed != nil {
		return failed
	}
	return fmt.Errorf("the jump to %s does not stay the first rule of %s", chain, parent)
}

// findJumps counts the jumps to chain by spelling in the listing of parent,
// and says whether its first rule is one.
func findJumps(listing, parent, chain string) (first bool, count [2]int) {
	forms, rules := jumpForms(chain), 0
	for _, line := range strings.Split(listing, "\n") {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "-A ") {
			continue
		}
		for i, form := range forms {
			if line == "-A "+parent+" "+strings.Join(form, " ") {
				count[i]++
				first = first || rules == 0
			}
		}
		rules++
	}
	return first, count
}

// replaceJumps puts a new jump first and takes the others out. While there is
// a jump there is never a moment without one. failed is a removal that did
// not work; the next look tells whether it matters.
func replaceJumps(ctx context.Context, run Runner, tool, parent, chain string, count [2]int) (failed, err error) {
	forms := jumpForms(chain)
	old, next := 0, 1
	if count[0] == 0 {
		old, next = 1, 0
	}
	remove := func(form int) {
		for range count[form] {
			if out, err := run(ctx, "", tool, append([]string{"-w", "5", "-D", parent}, forms[form]...)...); err != nil {
				failed = fmt.Errorf("remove a duplicate jump from %s: %w: %s", parent, err, strings.TrimSpace(out))
			}
		}
	}
	remove(next)
	if out, err := run(ctx, "", tool, append([]string{"-w", "5", "-I", parent, "1"}, forms[next]...)...); err != nil {
		return failed, fmt.Errorf("add the jump from %s: %w: %s", parent, err, strings.TrimSpace(out))
	}
	remove(old)
	return failed, nil
}

// render is the iptables-restore input of the chains. Declaring a chain
// empties it, in the same commit that fills it.
func render(p Policy) string {
	var b strings.Builder
	b.WriteString("*filter\n")
	for _, chain := range []string{forwardChain, ownChain, inputChain} {
		b.WriteString(":" + chain + " - [0:0]\n")
	}
	const reject = " -j REJECT --reject-with icmp-admin-prohibited\n"
	// These two chains only refuse, so the order of their rules lets nothing
	// through that it should not; what none refuses goes on to the parent
	// chain's next rule. What is allowed is therefore cut out of what is
	// denied.
	refuseAll := func(chain string) {
		// Never one container to another, whatever the network's own setting.
		b.WriteString("-A " + chain + " -o " + Bridge + reject)
		for _, resolver := range p.Resolvers {
			for _, proto := range []string{"udp", "tcp"} {
				b.WriteString("-A " + chain + " -d " + resolver.String() + "/32 -p " + proto + " ! --dport 53" + reject)
			}
		}
	}
	refuseAll(forwardChain)
	own := slices.SortedFunc(maps.Keys(p.Own), netip.Addr.Compare)
	for _, addr := range own {
		b.WriteString("-A " + forwardChain + " -s " + addr.String() + "/32 -g " + ownChain + "\n") // and not back
	}
	for _, prefix := range denied(p.Reach, p.Resolvers) {
		b.WriteString("-A " + forwardChain + " -d " + prefix.String() + reject)
	}
	refuseAll(ownChain)
	for _, addr := range own {
		for _, prefix := range denied(p.Own[addr], p.Resolvers) {
			b.WriteString("-A " + ownChain + " -s " + addr.String() + "/32 -d " + prefix.String() + reject)
		}
	}

	b.WriteString("-A " + inputChain + " -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT\n")
	// A resolver on the node itself.
	for _, proto := range []string{"udp", "tcp"} {
		b.WriteString("-A " + inputChain + " -p " + proto + " --dport 53 -j ACCEPT\n")
	}
	ports := append([]int(nil), p.NodePorts...)
	sort.Ints(ports)
	for i, port := range ports {
		if port < 1 || port > 65535 || (i > 0 && port == ports[i-1]) {
			continue
		}
		b.WriteString("-A " + inputChain + " -p tcp --dport " + strconv.Itoa(port) + " -j ACCEPT\n")
	}
	b.WriteString("-A " + inputChain + reject + "COMMIT\n")
	return b.String()
}

// render6 refuses everything a container sends over IPv6, through the node or
// to it.
func render6() string {
	return "*filter\n:" + forwardChain + " - [0:0]\n:" + inputChain + " - [0:0]\n" +
		"-A " + forwardChain + " -j DROP\n" +
		"-A " + inputChain + " -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT\n" +
		"-A " + inputChain + " -j DROP\nCOMMIT\n"
}
