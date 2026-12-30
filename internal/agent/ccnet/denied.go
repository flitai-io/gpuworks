package ccnet

import (
	"net/netip"
	"slices"
)

// denied are the IPv4 networks containers may not reach at all: the metadata
// and what r denies less what it allows, both less the resolvers, which have
// rules of their own.
func denied(r Reach, resolvers []netip.Addr) []netip.Prefix {
	out := ipv4(r.Deny)
	for _, allow := range ipv4(r.Allow) {
		out = without(out, allow)
	}
	out = append(slices.Clone(metadata), out...)
	for _, resolver := range resolvers {
		out = without(out, netip.PrefixFrom(resolver, resolver.BitLen()))
	}
	return out
}

// ipv4 are the IPv4 networks of list, sorted, each once.
func ipv4(list []netip.Prefix) []netip.Prefix {
	var out []netip.Prefix
	for _, prefix := range list {
		if prefix.IsValid() && prefix.Addr().Is4() {
			out = append(out, prefix.Masked())
		}
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	return slices.Compact(out)
}

// without is list with the addresses of hole cut out of it.
func without(list []netip.Prefix, hole netip.Prefix) []netip.Prefix {
	var out []netip.Prefix
	for _, prefix := range list {
		switch {
		case !prefix.Overlaps(hole):
			out = append(out, prefix)
		case prefix.Bits() < hole.Bits():
			low, high := halves(prefix)
			out = append(out, without([]netip.Prefix{low, high}, hole)...)
		}
	}
	return out
}

func halves(prefix netip.Prefix) (low, high netip.Prefix) {
	bits := prefix.Bits() + 1
	addr := prefix.Addr().As4()
	low = netip.PrefixFrom(prefix.Addr(), bits)
	addr[prefix.Bits()/8] |= 0x80 >> (prefix.Bits() % 8)
	return low, netip.PrefixFrom(netip.AddrFrom4(addr), bits)
}
