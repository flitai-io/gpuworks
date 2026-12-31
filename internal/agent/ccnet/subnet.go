package ccnet

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// subnetBits is the size of the network's subnet: a thousand containers.
const subnetBits = 22

// widestRoute: a wider route is a default route or a part of one, as VPN
// clients split it (0.0.0.0/1), and says nothing about who has an address.
const widestRoute = 8

// createArgs are the arguments that create the network, with options, on a
// free subnet of pool.
//
// The runtime never picks the subnet. It takes one of 172.16.0.0/12 and looks
// at some of the node's routes only; on a site that uses those addresses the
// new bridge would cut the node off.
func createArgs(ctx context.Context, run Runner, pool netip.Prefix, options ...string) ([]string, error) {
	out, err := run(ctx, "", "ip", "-4", "-o", "route", "show", "table", "all")
	if err != nil {
		return nil, fmt.Errorf("read the node's routes to choose a subnet: %w: %s", err, strings.TrimSpace(out))
	}
	subnet, err := freeSubnet(pool, subnetBits, routed(out))
	if err != nil {
		return nil, err
	}
	args := append([]string{"network", "create", "--driver", "bridge", "--subnet", subnet.String()}, options...)
	return append(args, Network), nil
}

// routed are the networks in the output of `ip route show table all`: those of
// every table, and the node's own addresses, which the local table holds.
func routed(out string) []netip.Prefix {
	var nets []netip.Prefix
	for _, line := range strings.Split(out, "\n") {
		// The destination comes first, or after the kind of route.
		fields := strings.Fields(line)
		for _, field := range fields[:min(2, len(fields))] {
			p, err := netip.ParsePrefix(field)
			if addr, addrErr := netip.ParseAddr(field); addrErr == nil {
				p, err = addr.Prefix(addr.BitLen())
			}
			if err != nil {
				continue
			}
			if p.Addr().Is4() && p.Bits() >= widestRoute {
				nets = append(nets, p.Masked())
			}
			break
		}
	}
	return nets
}

// freeSubnet is the first subnet of pool, bits long, that overlaps none of
// used; a pool smaller than that is taken whole.
func freeSubnet(pool netip.Prefix, bits int, used []netip.Prefix) (netip.Prefix, error) {
	if !pool.IsValid() || !pool.Addr().Is4() {
		return netip.Prefix{}, errors.New("the server named no IPv4 network for compute containers")
	}
	pool = pool.Masked()
	bits = max(pool.Bits(), bits)
	base := pool.Addr().As4()
	first := uint64(binary.BigEndian.Uint32(base[:]))
	for i := range uint64(1) << (bits - pool.Bits()) {
		var at [4]byte
		binary.BigEndian.PutUint32(at[:], uint32(first+i<<(32-bits)))
		subnet := netip.PrefixFrom(netip.AddrFrom4(at), bits)
		free := true
		for _, u := range used {
			free = free && !subnet.Overlaps(u)
		}
		if free {
			return subnet, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("the node routes all of %s elsewhere: set another container_network", pool)
}
