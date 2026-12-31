package ccnet

import (
	"context"
	"net/netip"
	"slices"
	"strings"
)

// Resolvers are the IPv4 DNS servers outside the node that its resolver
// configuration names. The second file is where systemd-resolved, which the
// first then names by a loopback address, says whom it asks.
func Resolvers(ctx context.Context, run Runner) []netip.Addr {
	// A file that is not there leaves the servers of the other.
	out, _ := run(ctx, "", "sh", "-c", "cat /etc/resolv.conf /run/systemd/resolve/resolv.conf 2>/dev/null || true")
	var list []netip.Addr
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		addr, err := netip.ParseAddr(fields[1])
		if err == nil && addr.Is4() && !addr.IsLoopback() && !addr.IsUnspecified() {
			list = append(list, addr)
		}
	}
	slices.SortFunc(list, netip.Addr.Compare)
	return slices.Compact(list)
}
