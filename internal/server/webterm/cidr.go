package webterm

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// MaxAllowedCIDRs bounds terminal.allowed_cidrs so admission and preflight
// stay O(1)-bounded even under high request volume.
const MaxAllowedCIDRs = 64

// CIDRError describes an invalid terminal.allowed_cidrs value so the API layer
// can map it directly to messages.ErrorTerminalCIDRInvalid with typed params.
type CIDRError struct {
	Entry string
	Max   int
}

func (e *CIDRError) Error() string {
	if e.Max > 0 {
		return fmt.Sprintf("terminal.allowed_cidrs may contain at most %d entries", e.Max)
	}
	return fmt.Sprintf("terminal.allowed_cidrs contains an invalid IP or CIDR: %q", e.Entry)
}

// NormalizeCIDRs validates, canonicalizes (masking host bits, unmapping
// IPv4-mapped IPv6, converting bare IPs to /32 or /128), and deduplicates a
// list of allowed source CIDRs while preserving order. An empty list returns
// nil (meaning no source restriction).
func NormalizeCIDRs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > MaxAllowedCIDRs {
		return nil, &CIDRError{Max: MaxAllowedCIDRs}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		p, ok := parseCanonicalPrefix(item)
		if !ok {
			return nil, &CIDRError{Entry: item}
		}
		s := p.String()
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// parseCanonicalPrefix parses a CIDR (e.g. "10.0.0.0/8") or bare IP
// ("192.168.1.5" -> "192.168.1.5/32"), rejecting empty strings, IPv6 zones,
// and malformed values. IPv4-mapped IPv6 addresses are unmapped to IPv4.
func parseCanonicalPrefix(raw string) (netip.Prefix, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "%") {
		return netip.Prefix{}, false
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil || !p.IsValid() || p.Addr().Zone() != "" {
			return netip.Prefix{}, false
		}
		addr := p.Addr()
		if addr.Is4In6() {
			if p.Bits() < 96 {
				return netip.Prefix{}, false
			}
			p = netip.PrefixFrom(addr.Unmap(), p.Bits()-96)
		}
		return p.Masked(), true
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.IsValid() || addr.Zone() != "" {
		return netip.Prefix{}, false
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), true
}

// CIDRAllowsIP reports whether clientAddr is allowed by cidrs. An empty cidrs
// slice permits any address. When cidrs is non-empty, an empty, unparseable,
// or "unknown" clientAddr fails closed (returns false).
func CIDRAllowsIP(cidrs []string, clientAddr string) bool {
	if len(cidrs) == 0 {
		return true
	}
	host := strings.TrimSpace(clientAddr)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	for _, entry := range cidrs {
		p, ok := parseCanonicalPrefix(entry)
		if ok && p.Contains(addr) {
			return true
		}
	}
	return false
}

// ipInterval is an inclusive [lo, hi] range of IPv4 or IPv6 addresses represented
// as two big-endian uint64s (for IPv4, hiWord is 0 and loWord holds the 32-bit IP).
type ipInterval struct {
	v6         bool
	loHi, loLo uint64
	hiHi, hiLo uint64
}

func prefixInterval(p netip.Prefix) ipInterval {
	p = p.Masked()
	addr := p.Addr()
	if addr.Is4() {
		b := addr.As4()
		start := uint64(b[0])<<24 | uint64(b[1])<<16 | uint64(b[2])<<8 | uint64(b[3])
		hostBits := uint(32 - p.Bits())
		var mask uint64
		if hostBits == 32 {
			mask = 0xffffffff
		} else {
			mask = (uint64(1) << hostBits) - 1
		}
		return ipInterval{v6: false, loLo: start, hiLo: start | mask}
	}
	b := addr.As16()
	var sHi, sLo uint64
	for i := 0; i < 8; i++ {
		sHi = (sHi << 8) | uint64(b[i])
		sLo = (sLo << 8) | uint64(b[i+8])
	}
	hostBits := uint(128 - p.Bits())
	var mHi, mLo uint64
	switch {
	case hostBits == 128:
		mHi, mLo = ^uint64(0), ^uint64(0)
	case hostBits >= 64:
		mLo = ^uint64(0)
		mHi = (uint64(1) << (hostBits - 64)) - 1
	default:
		mLo = (uint64(1) << hostBits) - 1
	}
	return ipInterval{v6: true, loHi: sHi, loLo: sLo, hiHi: sHi | mHi, hiLo: sLo | mLo}
}

func cmpU128(aHi, aLo, bHi, bLo uint64) int {
	if aHi != bHi {
		if aHi < bHi {
			return -1
		}
		return 1
	}
	if aLo != bLo {
		if aLo < bLo {
			return -1
		}
		return 1
	}
	return 0
}

func incU128(hi, lo uint64) (uint64, uint64, bool) {
	if lo == ^uint64(0) {
		if hi == ^uint64(0) {
			return hi, lo, false
		}
		return hi + 1, 0, true
	}
	return hi, lo + 1, true
}

func mergeIntervals(in []ipInterval) []ipInterval {
	if len(in) <= 1 {
		return in
	}
	slices.SortFunc(in, func(a, b ipInterval) int {
		if c := cmpU128(a.loHi, a.loLo, b.loHi, b.loLo); c != 0 {
			return c
		}
		return cmpU128(a.hiHi, a.hiLo, b.hiHi, b.hiLo)
	})
	out := []ipInterval{in[0]}
	for _, cur := range in[1:] {
		last := &out[len(out)-1]
		nextHi, nextLo, hasNext := incU128(last.hiHi, last.hiLo)
		if !hasNext || cmpU128(cur.loHi, cur.loLo, nextHi, nextLo) <= 0 {
			if cmpU128(cur.hiHi, cur.hiLo, last.hiHi, last.hiLo) > 0 {
				last.hiHi, last.hiLo = cur.hiHi, cur.hiLo
			}
		} else {
			out = append(out, cur)
		}
	}
	return out
}

func coveredBy(iv ipInterval, merged []ipInterval) bool {
	for _, m := range merged {
		if cmpU128(m.loHi, m.loLo, iv.loHi, iv.loLo) <= 0 && cmpU128(m.hiHi, m.hiLo, iv.hiHi, iv.hiLo) >= 0 {
			return true
		}
	}
	return false
}

// CIDRsLoosened reports whether replacing prev with next permits any IP
// address that prev refused (used by step-up policy loosening checks).
// An empty prev permits all IPs, so transitioning from empty is never
// loosening; clearing a non-empty prev to empty is always loosening.
func CIDRsLoosened(prev, next []string) bool {
	if len(prev) == 0 {
		return false
	}
	if len(next) == 0 {
		return true
	}
	var prevV4, prevV6 []ipInterval
	for _, s := range prev {
		p, ok := parseCanonicalPrefix(s)
		if !ok {
			continue
		}
		iv := prefixInterval(p)
		if iv.v6 {
			prevV6 = append(prevV6, iv)
		} else {
			prevV4 = append(prevV4, iv)
		}
	}
	mergedV4 := mergeIntervals(prevV4)
	mergedV6 := mergeIntervals(prevV6)
	for _, s := range next {
		p, ok := parseCanonicalPrefix(s)
		if !ok {
			return true
		}
		iv := prefixInterval(p)
		if iv.v6 {
			if !coveredBy(iv, mergedV6) {
				return true
			}
		} else {
			if !coveredBy(iv, mergedV4) {
				return true
			}
		}
	}
	return false
}
