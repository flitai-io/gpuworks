package ccnet

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Docker in a privileged container that is on the node's own network makes its
// bridges on the node. Without one to use it takes docker0, which is the node's
// runtime's, or removes that when told to have none. So it gets one of its own.

// InnerBridge is the bridge of Docker in a container on the node's network.
const InnerBridge = "gwcc-docker"

// InnerNetworks are what Docker in a container takes its networks from. Docker's
// own choice, 172.17 and on, would cut a site on those addresses off. These are
// the end of the range for carriers (RFC 6598), whose middle the compute
// containers' network is taken from by default.
var InnerNetworks = []netip.Prefix{netip.MustParsePrefix("100.127.0.0/16"), netip.MustParsePrefix("100.126.0.0/16")}

func hasInnerBridge(ctx context.Context, run Runner) bool {
	_, err := run(ctx, "", "ip", "link", "show", InnerBridge)
	return err == nil
}

// EnsureInnerBridge makes InnerBridge unless it is there. Docker gives it an
// address.
func EnsureInnerBridge(ctx context.Context, run Runner) error {
	if hasInnerBridge(ctx, run) {
		return nil
	}
	if out, err := run(ctx, "", "ip", "link", "add", InnerBridge, "type", "bridge"); err != nil {
		return fmt.Errorf("make the bridge %s: %w: %s", InnerBridge, err, strings.TrimSpace(out))
	}
	return nil
}

// RemoveInnerBridges removes from the node what Docker in a container left there:
// InnerBridge, and the bridges of the networks it made, which are named br-…, have
// an address of InnerNetworks and nothing on them. Without InnerBridge there was
// none, and what looks like its networks is somebody else's.
func RemoveInnerBridges(ctx context.Context, run Runner) error {
	if !hasInnerBridge(ctx, run) {
		return nil
	}
	out, err := run(ctx, "", "ip", "-o", "-4", "address", "show", "type", "bridge")
	if err != nil {
		return fmt.Errorf("read the node's bridges: %w: %s", err, strings.TrimSpace(out))
	}
	var failed error
	for _, name := range innerBridges(out) {
		if ports, err := run(ctx, "", "ip", "-o", "link", "show", "master", name); err != nil || strings.TrimSpace(ports) != "" {
			continue
		}
		if out, err := run(ctx, "", "ip", "link", "delete", name); err != nil {
			failed = errors.Join(failed, fmt.Errorf("remove the bridge %s: %w: %s", name, err, strings.TrimSpace(out)))
		}
	}
	if out, err := run(ctx, "", "ip", "link", "delete", InnerBridge); err != nil {
		failed = errors.Join(failed, fmt.Errorf("remove the bridge %s: %w: %s", InnerBridge, err, strings.TrimSpace(out)))
	}
	return failed
}

// innerBridges are the bridges of Docker's networks in the output of `ip -o -4
// address show type bridge`, whose lines are "7: br-1f2e    inet 100.127.1.1/24 …".
func innerBridges(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || fields[2] != "inet" || !strings.HasPrefix(fields[1], "br-") {
			continue
		}
		at, err := netip.ParsePrefix(fields[3])
		if err == nil && !slices.Contains(names, fields[1]) && slices.ContainsFunc(InnerNetworks, func(p netip.Prefix) bool { return p.Contains(at.Addr()) }) {
			names = append(names, fields[1])
		}
	}
	return names
}
