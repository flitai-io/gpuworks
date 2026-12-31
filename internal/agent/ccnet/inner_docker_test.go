package ccnet

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// links is a node's `ip`: a link is there once added, and a bridge's address is
// what addresses says.
type links struct {
	there     []string
	addresses string
	used      string // a bridge with something on it
	fails     string // the command that does not work
	asked     []string
}

func (l *links) run(_ context.Context, _, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	l.asked = append(l.asked, line)
	if l.fails != "" && strings.HasPrefix(line, l.fails) {
		return "RTNETLINK answers: Operation not permitted", errors.New("exit status 2")
	}
	device := args[len(args)-1]
	switch {
	case strings.HasPrefix(line, "ip link show"):
		if !slices.Contains(l.there, device) {
			return `Device "` + device + `" does not exist.`, errors.New("exit status 1")
		}
	case strings.HasPrefix(line, "ip -o link show master"):
		if device == l.used {
			return "12: veth1@if11: <BROADCAST,UP> master " + device, nil
		}
	case strings.HasPrefix(line, "ip link add"):
		l.there = append(l.there, args[2])
	case strings.HasPrefix(line, "ip link delete"):
		l.there = slices.DeleteFunc(l.there, func(s string) bool { return s == device })
	case line == "ip -o -4 address show type bridge":
		return l.addresses, nil
	default:
		return "", errors.New("unexpected: " + line)
	}
	return "", nil
}

func TestTheBridgeOfDockerInAContainer(t *testing.T) {
	l := &links{there: []string{"docker0"}}
	for range 2 {
		if err := EnsureInnerBridge(t.Context(), l.run); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(l.there, []string{"docker0", InnerBridge}) {
		t.Errorf("the node has %v", l.there)
	}
	l = &links{fails: "ip link add"}
	if err := EnsureInnerBridge(t.Context(), l.run); err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Errorf("a bridge that cannot be made: %v", err)
	}
}

func TestWhatDockerInAContainerLeavesIsRemoved(t *testing.T) {
	const addresses = `3: docker0    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0\       valid_lft forever preferred_lft forever
7: gwcc-docker    inet 100.126.0.1/24 brd 100.126.0.255 scope global gwcc-docker\       valid_lft forever preferred_lft forever
8: br-ee1b3c2b5595    inet 100.126.1.1/24 brd 100.126.1.255 scope global br-ee1b3c2b5595\       valid_lft forever preferred_lft forever
11: br-222222222222    inet 100.127.5.1/24 brd 100.127.5.255 scope global br-222222222222\       valid_lft forever preferred_lft forever
9: br-111111111111    inet 172.18.0.1/16 brd 172.18.255.255 scope global br-111111111111\       valid_lft forever preferred_lft forever
10: site0    inet 100.127.9.1/24 scope global site0\       valid_lft forever preferred_lft forever
`
	have := []string{"docker0", "gwcc-docker", "br-ee1b3c2b5595", "br-111111111111", "br-222222222222", "site0"}
	l := &links{there: slices.Clone(have), addresses: addresses, used: "br-222222222222"}
	if err := RemoveInnerBridges(t.Context(), l.run); err != nil {
		t.Fatal(err)
	}
	// Those of the node's own runtime, one in use and what the site named stay.
	if want := []string{"docker0", "br-111111111111", "br-222222222222", "site0"}; !slices.Equal(l.there, want) {
		t.Errorf("the node has %v, want %v", l.there, want)
	}
	l = &links{there: []string{"docker0", "br-ee1b3c2b5595"}, addresses: addresses}
	if err := RemoveInnerBridges(t.Context(), l.run); err != nil || slices.ContainsFunc(l.asked, func(s string) bool { return strings.Contains(s, "delete") }) {
		t.Errorf("on a node without any: %v, asked %v", err, l.asked)
	}
	for _, fails := range []string{"ip -o -4 address", "ip link delete"} {
		l = &links{there: slices.Clone(have), addresses: addresses, fails: fails}
		if err := RemoveInnerBridges(t.Context(), l.run); err == nil {
			t.Errorf("%s fails and nothing says so", fails)
		}
	}
}
