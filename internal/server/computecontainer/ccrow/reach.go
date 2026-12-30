package ccrow

import (
	"fmt"
	"net/netip"
	"slices"
)

// Reach is what compute containers reach: those of the site (Policy.Reach) or
// one that has its own (ComputeContainer.Reach), which then holds instead.
type Reach struct {
	Mode string // Network*, NetworkSite only for one container
	// Allow stay open in every mode, Deny is closed besides what the mode closes.
	Allow, Deny []string
}

// The modes.
const (
	NetworkSite      = ""          // as the site's policy says
	NetworkOpen      = "open"      // everything but Deny
	NetworkInternet  = "internet"  // no private address either
	NetworkAllowlist = "allowlist" // nothing else
)

// maxAllowNetworks: a node cuts each out of what it denies, which takes up to
// 32 packet filter rules.
const (
	maxAllowNetworks = 32
	maxDenyNetworks  = 256
)

// privateNetworks are the addresses that are not of the internet: private ones
// (RFC 1918) and those of carriers (RFC 6598), which clouds use inside.
var privateNetworks = []string{"10.0.0.0/8", "100.64.0.0/10", "172.16.0.0/12", "192.168.0.0/16"}

// Check says what of r a node could not apply, by the names the policy has.
func (r Reach) Check() error {
	switch r.Mode {
	case NetworkOpen, NetworkInternet, NetworkAllowlist:
	default:
		return fmt.Errorf("network_mode must be %s, %s or %s", NetworkOpen, NetworkInternet, NetworkAllowlist)
	}
	if err := checkNetworks("allow_networks", r.Allow, maxAllowNetworks); err != nil {
		return err
	}
	return checkNetworks("deny_networks", r.Deny, maxDenyNetworks)
}

func checkNetworks(field string, list []string, most int) error {
	if len(list) > most {
		return fmt.Errorf("%s holds more than %d prefixes", field, most)
	}
	for _, n := range list {
		if prefix, err := netip.ParsePrefix(n); err != nil || !prefix.Addr().Is4() {
			return fmt.Errorf("%s: %q is not an IPv4 prefix such as 10.0.0.0/8", field, n)
		}
	}
	return nil
}

// Denied are the prefixes a node refuses by the mode; those of Allow come
// before them.
func (r Reach) Denied() []string {
	switch r.Mode {
	case NetworkInternet:
		return append(slices.Clone(privateNetworks), r.Deny...)
	case NetworkAllowlist:
		return []string{"0.0.0.0/0"}
	}
	return r.Deny
}
