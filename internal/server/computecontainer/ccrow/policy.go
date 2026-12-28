package ccrow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

// Which nodes hold compute containers (Policy.Open).
const (
	OpenNone  = "none"
	OpenAll   = "all"
	OpenLabel = "label" // those with Policy.Label
	OpenList  = "list"  // those of Policy.Nodes
)

// Policy is what administrators decide about compute containers: the value of the
// setting "compute containers", read and written whole.
type Policy struct {
	Open  string   `json:"open"`
	Label string   `json:"label"` // "key=value" or "key"
	Nodes []string `json:"nodes"` // node UUIDs

	// MaxCards and MaxComputeContainers are one person's quota unless the account
	// has its own; 0 is no limit.
	MaxCards             int `json:"max_gpus"`
	MaxComputeContainers int `json:"max_compute_containers"`

	// IdleHours without use stop a compute container, 0 never does; it is told
	// IdleNoticeMinutes before, and its owner can put it off by at most
	// MaxKeepHours at a time.
	IdleHours         int `json:"idle_hours"`
	IdleNoticeMinutes int `json:"idle_notice_minutes"`
	MaxKeepHours      int `json:"max_keep_hours"`

	// WaitHours is how long a start may wait for cards.
	WaitHours int `json:"wait_hours"`

	// ReservePercent of a node's CPU and memory stays out of the share its
	// cards bring to a compute container.
	ReservePercent int `json:"reserve_percent"`
	// CPUOnlyMillis and CPUOnlyMemoryBytes size a compute container without cards.
	CPUOnlyMillis      int64 `json:"cpu_only_millis"`
	CPUOnlyMemoryBytes int64 `json:"cpu_only_memory_bytes"`

	// VolumeLimitBytes is a new data volume's size limit, ImageLimitBytes
	// the most a saved image may add; 0 is no limit.
	VolumeLimitBytes int64 `json:"volume_limit_bytes"`
	ImageLimitBytes  int64 `json:"image_limit_bytes"`
	// VolumeTrashHours is how long a deleted data volume can be restored; 0
	// deletes for good at once.
	VolumeTrashHours int `json:"volume_trash_hours"`

	// PublicPorts allows HTTP ports anyone may open without signing in.
	PublicPorts bool `json:"public_ports"`
	// DenyNetworks are prefixes no compute container may reach.
	DenyNetworks []string `json:"deny_networks"`
	// ContainerNetwork is the IPv4 prefix nodes take the compute containers' own
	// subnet from. A node that has their network already keeps it.
	ContainerNetwork string `json:"container_network"`
}

const gib = int64(1) << 30

// DefaultPolicy is the policy of a site that decided nothing: no node is open.
func DefaultPolicy() Policy {
	return Policy{
		Open: OpenNone, Nodes: []string{}, DenyNetworks: []string{},
		MaxCards: 4, MaxComputeContainers: 5,
		IdleHours: 8, IdleNoticeMinutes: 30, MaxKeepHours: 72, WaitHours: 24,
		ReservePercent: 10, CPUOnlyMillis: 2000, CPUOnlyMemoryBytes: 8 * gib,
		VolumeLimitBytes: 200 * gib, ImageLimitBytes: 50 * gib, VolumeTrashHours: 72,
		PublicPorts: true,
		// Of the range for carriers (RFC 6598): sites use 10, 172.16 and
		// 192.168, and a bridge on their addresses cuts a node off.
		ContainerNetwork: "100.96.0.0/16",
	}
}

var labelRE = regexp.MustCompile(`^[^=\s]{1,128}(=[^=\s]{0,128})?$`)

// Check refuses a policy with a value out of its bounds.
func (p Policy) Check() error {
	switch p.Open {
	case OpenNone, OpenAll:
	case OpenLabel:
		if !labelRE.MatchString(p.Label) {
			return errors.New("label must be a key or key=value")
		}
	case OpenList:
		if len(p.Nodes) > 5000 {
			return errors.New("nodes holds more than 5000 nodes")
		}
	default:
		return fmt.Errorf("open must be %s, %s, %s or %s", OpenNone, OpenAll, OpenLabel, OpenList)
	}
	for _, c := range []struct {
		name      string
		v, lo, hi int64
	}{
		{"max_gpus", int64(p.MaxCards), 0, 10000},
		{"max_compute_containers", int64(p.MaxComputeContainers), 0, 10000},
		{"idle_hours", int64(p.IdleHours), 0, 24 * 30},
		{"idle_notice_minutes", int64(p.IdleNoticeMinutes), 0, 24 * 60},
		{"max_keep_hours", int64(p.MaxKeepHours), 1, 24 * 30},
		{"wait_hours", int64(p.WaitHours), 1, 24 * 30},
		{"reserve_percent", int64(p.ReservePercent), 0, 90},
		{"cpu_only_millis", p.CPUOnlyMillis, 100, 1024 * 1000},
		{"cpu_only_memory_bytes", p.CPUOnlyMemoryBytes, gib / 2, 1024 * gib},
		{"volume_limit_bytes", p.VolumeLimitBytes, 0, 1 << 60},
		{"image_limit_bytes", p.ImageLimitBytes, 0, 1 << 60},
		{"volume_trash_hours", int64(p.VolumeTrashHours), 0, 24 * 365},
	} {
		if c.v < c.lo || c.v > c.hi {
			return fmt.Errorf("%s must be between %d and %d", c.name, c.lo, c.hi)
		}
	}
	if p.IdleHours > 0 && p.IdleNoticeMinutes >= p.IdleHours*60 {
		return errors.New("idle_notice_minutes must be shorter than idle_hours")
	}
	if len(p.DenyNetworks) > 256 {
		return errors.New("deny_networks holds more than 256 prefixes")
	}
	for _, n := range p.DenyNetworks {
		if _, err := netip.ParsePrefix(n); err != nil {
			return fmt.Errorf("deny_networks: %q is not a prefix such as 10.0.0.0/8", n)
		}
	}
	if n, err := netip.ParsePrefix(p.ContainerNetwork); err != nil || !n.Addr().Is4() || n.Bits() < 8 || n.Bits() > 28 {
		return fmt.Errorf("container_network: %q is not an IPv4 prefix of 8 to 28 bits, such as 100.96.0.0/16", p.ContainerNetwork)
	}
	return nil
}

// DecodePolicy reads the setting's value: a JSON object laid over the
// defaults, so a field it leaves out keeps its default.
func DecodePolicy(raw string) (Policy, error) {
	out := DefaultPolicy()
	if strings.TrimSpace(raw) == "null" || json.Unmarshal([]byte(raw), &out) != nil {
		return DefaultPolicy(), errors.New("compute containers must be a JSON object of the compute container policy")
	}
	if out.Nodes == nil {
		out.Nodes = []string{}
	}
	if out.DenyNetworks == nil {
		out.DenyNetworks = []string{}
	}
	if err := out.Check(); err != nil {
		return DefaultPolicy(), err
	}
	return out, nil
}

// Opens reports whether the policy opens a node with these labels.
func (p Policy) Opens(uuid string, labels map[string]string) bool {
	switch p.Open {
	case OpenAll:
		return true
	case OpenLabel:
		key, want, valued := strings.Cut(p.Label, "=")
		got, ok := labels[key]
		return ok && (!valued || got == want)
	case OpenList:
		for _, n := range p.Nodes {
			if n == uuid {
				return true
			}
		}
	}
	return false
}

// Idle is the time without use that stops a compute container, 0 for never.
func (p Policy) Idle() time.Duration { return time.Duration(p.IdleHours) * time.Hour }

// Notice is how long before the stop the owner is told.
func (p Policy) Notice() time.Duration { return time.Duration(p.IdleNoticeMinutes) * time.Minute }

// Quota is the site's quota of one person.
func (p Policy) Quota() Quota {
	return Quota{MaxCards: p.MaxCards, MaxComputeContainers: p.MaxComputeContainers}
}

// Public reports whether p is open to everybody: declared so, on a site that
// allows it.
func (p Policy) Public(port Port) bool {
	return p.PublicPorts && port.Protocol == PortHTTP && port.Visibility == VisibilityPublic
}
