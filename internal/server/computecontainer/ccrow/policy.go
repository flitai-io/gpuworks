package ccrow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// Which nodes hold compute containers (Policy.Open).
const (
	OpenNone  = "none"
	OpenAll   = "all"
	OpenLabel = "label" // those with Policy.Label
	OpenList  = "list"  // those of Policy.Nodes
)

// Reach is what the site's compute containers reach that have none of their own.
func (p Policy) Reach() Reach {
	return Reach{Mode: p.NetworkMode, Allow: p.AllowNetworks, Deny: p.DenyNetworks}
}

// ImageRegistry is the host of ImageRepository, "" without one.
func (p Policy) ImageRegistry() string {
	host, _, _ := strings.Cut(p.ImageRepository, "/")
	return host
}

// NodeChoice picks nodes: none, those with a label or a list.
type NodeChoice struct {
	Open  string   `json:"open"`  // OpenNone, OpenLabel or OpenList
	Label string   `json:"label"` // "key=value" or "key"
	Nodes []string `json:"nodes"` // node UUIDs
}

// Check refuses a choice that is not one.
func (c NodeChoice) Check() error {
	switch c.Open {
	case OpenNone:
	case OpenLabel:
		if !labelRE.MatchString(c.Label) {
			return errors.New("label must be a key or key=value")
		}
	case OpenList:
		if len(c.Nodes) > 5000 {
			return errors.New("nodes holds more than 5000 nodes")
		}
	default:
		return fmt.Errorf("open must be %s, %s or %s", OpenNone, OpenLabel, OpenList)
	}
	return nil
}

// Has reports whether the node with these labels is among them.
func (c NodeChoice) Has(uuid string, labels map[string]string) bool {
	switch c.Open {
	case OpenLabel:
		key, want, valued := strings.Cut(c.Label, "=")
		got, ok := labels[key]
		return ok && (!valued || got == want)
	case OpenList:
		return slices.Contains(c.Nodes, uuid)
	}
	return false
}

// Policy is what administrators decide about compute containers: the value of the
// setting "compute containers", read and written whole.
type Policy struct {
	Open  string   `json:"open"`
	Label string   `json:"label"` // "key=value" or "key"
	Nodes []string `json:"nodes"` // node UUIDs

	// Privileged are the nodes a privileged compute container may have, each
	// whole, whether the site opens them to others or not. There is no "all":
	// who gets one is root on the node.
	Privileged NodeChoice `json:"privileged"`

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

	// ReservePercent of a node's CPU and memory is never given to compute
	// containers.
	ReservePercent int `json:"reserve_percent"`
	// CPUMillisPerCard and the memory of a card (MemoryPercent of the card's
	// own, at least MinMemoryBytesPerCard) are what each card brings along
	// unless the user asks for another size, of at most MaxSizePercent of it.
	CPUMillisPerCard      int64 `json:"cpu_millis_per_gpu"`
	MemoryPercent         int   `json:"memory_percent_of_gpu"`
	MinMemoryBytesPerCard int64 `json:"min_memory_bytes_per_gpu"`
	MaxSizePercent        int   `json:"max_size_percent"`
	// CPUOnlyMillis and CPUOnlyMemoryBytes size a compute container without cards.
	CPUOnlyMillis      int64 `json:"cpu_only_millis"`
	CPUOnlyMemoryBytes int64 `json:"cpu_only_memory_bytes"`

	// MaxVolumes (those in the trash too) and MaxSavedImages are how many of
	// each one person may keep; 0 is no limit.
	MaxVolumes     int `json:"max_volumes"`
	MaxSavedImages int `json:"max_saved_images"`
	// VolumeLimitBytes is a new data volume's size limit, ImageLimitBytes
	// the most a saved image may add; 0 is no limit.
	VolumeLimitBytes int64 `json:"volume_limit_bytes"`
	ImageLimitBytes  int64 `json:"image_limit_bytes"`
	// ImageRepository is where saved images are pushed to for every node to
	// pull, such as registry.example.com/team/saved; "" for nowhere.
	ImageRepository string `json:"image_repository"`
	// VolumeHardLimit makes new data volumes disks, which cannot grow over
	// their limit, unless the request says otherwise.
	VolumeHardLimit bool `json:"volume_hard_limit"`
	// VolumeTrashHours is how long a deleted data volume can be restored; 0
	// deletes for good at once.
	VolumeTrashHours int `json:"volume_trash_hours"`

	// PublicPorts allows ports that open without a console login: HTTP ports
	// that are public or have a password, and every TCP port of the entry.
	PublicPorts bool `json:"public_ports"`
	// NetworkMode is Network*; DenyNetworks are prefixes no compute container
	// may reach but where AllowNetworks open them.
	NetworkMode   string   `json:"network_mode"`
	AllowNetworks []string `json:"allow_networks"`
	DenyNetworks  []string `json:"deny_networks"`
	// ContainerNetwork is the IPv4 prefix nodes take the compute containers' own
	// subnet from. A node that has their network already keeps it.
	ContainerNetwork string `json:"container_network"`

	// Entry are the ways in from outside, unless the server's configuration
	// file has them.
	Entry serverconfig.ComputeContainers `json:"entry"`

	// Env is set in every compute container whose user does not set the same
	// name. Everybody who has a container reads it.
	Env map[string]string `json:"env"`
}

const gib = int64(1) << 30

// DefaultPolicy is the policy of a site that decided nothing: no node is open.
func DefaultPolicy() Policy {
	return Policy{
		Open: OpenNone, Nodes: []string{}, Privileged: NodeChoice{Open: OpenNone, Nodes: []string{}}, AllowNetworks: []string{}, DenyNetworks: []string{}, Env: map[string]string{},
		Entry:    serverconfig.ComputeContainers{SSHListen: []string{}},
		MaxCards: 4, MaxComputeContainers: 5,
		IdleHours: 8, IdleNoticeMinutes: 30, MaxKeepHours: 72, WaitHours: 24,
		CPUMillisPerCard: 8000, MemoryPercent: 100, MinMemoryBytesPerCard: 32 * gib, MaxSizePercent: 200,
		ReservePercent: 10, CPUOnlyMillis: 2000, CPUOnlyMemoryBytes: 8 * gib,
		MaxVolumes: 10, MaxSavedImages: 10,
		VolumeLimitBytes: 200 * gib, VolumeHardLimit: true, ImageLimitBytes: 50 * gib, VolumeTrashHours: 72,
		PublicPorts: true, NetworkMode: NetworkOpen,
		// Of the range for carriers (RFC 6598): sites use 10, 172.16 and
		// 192.168, and a bridge on their addresses cuts a node off.
		ContainerNetwork: "100.96.0.0/16",
	}
}

// repositoryRE is a repository with its registry's host: without one it would be
// Docker Hub's, which is no place to send users' files by accident.
var repositoryRE = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)*(:[0-9]{1,5})?(/[a-z0-9]+((\.|_{1,2}|-+)[a-z0-9]+)*)+$`)

var labelRE = regexp.MustCompile(`^[^=\s]{1,128}(=[^=\s]{0,128})?$`)

// Check refuses a policy with a value out of its bounds.
func (p Policy) Check() error {
	if p.Open != OpenAll {
		if err := p.open().Check(); err != nil {
			return err
		}
	}
	if err := p.Privileged.Check(); err != nil {
		return fmt.Errorf("privileged: %w", err)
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
		{"cpu_millis_per_gpu", p.CPUMillisPerCard, 100, 1024 * 1000},
		{"memory_percent_of_gpu", int64(p.MemoryPercent), 0, 10000},
		{"min_memory_bytes_per_gpu", p.MinMemoryBytesPerCard, gib / 2, 4096 * gib},
		{"max_size_percent", int64(p.MaxSizePercent), 100, 10000},
		{"cpu_only_millis", p.CPUOnlyMillis, 100, 1024 * 1000},
		{"cpu_only_memory_bytes", p.CPUOnlyMemoryBytes, gib / 2, 1024 * gib},
		{"max_volumes", int64(p.MaxVolumes), 0, 10000},
		{"max_saved_images", int64(p.MaxSavedImages), 0, 10000},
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
	if p.ImageRepository != "" &&
		(len(p.ImageRepository) > 200 || !repositoryRE.MatchString(p.ImageRepository) || !strings.ContainsAny(p.ImageRegistry(), ".:")) {
		return fmt.Errorf("image_repository: %q is not a repository with its registry and without a tag, such as registry.example.com/team/saved", p.ImageRepository)
	}
	if err := p.Reach().Check(); err != nil {
		return err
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
	if out.Privileged.Nodes == nil {
		out.Privileged.Nodes = []string{}
	}
	if out.AllowNetworks == nil {
		out.AllowNetworks = []string{}
	}
	if out.DenyNetworks == nil {
		out.DenyNetworks = []string{}
	}
	if out.Entry.SSHListen == nil {
		out.Entry.SSHListen = []string{}
	}
	if out.Env == nil {
		out.Env = map[string]string{}
	}
	if err := out.Check(); err != nil {
		return DefaultPolicy(), err
	}
	return out, nil
}

// Opens reports whether the policy opens a node with these labels.
func (p Policy) Opens(uuid string, labels map[string]string) bool {
	return p.Open == OpenAll || p.open().Has(uuid, labels)
}

func (p Policy) open() NodeChoice { return NodeChoice{Open: p.Open, Label: p.Label, Nodes: p.Nodes} }

// Idle is the time without use that stops a compute container, 0 for never.
func (p Policy) Idle() time.Duration { return time.Duration(p.IdleHours) * time.Hour }

// Notice is how long before the stop the owner is told.
func (p Policy) Notice() time.Duration { return time.Duration(p.IdleNoticeMinutes) * time.Minute }

// Quota is the site's quota of one person.
func (p Policy) Quota() Quota {
	return Quota{MaxCards: p.MaxCards, MaxComputeContainers: p.MaxComputeContainers, MaxVolumes: p.MaxVolumes, MaxSavedImages: p.MaxSavedImages}
}

// Visibility is that of a port on this site: as declared, unless the site
// opens no port without a console login.
func (p Policy) Visibility(port Port) string {
	if !p.PublicPorts {
		return VisibilityPrivate
	}
	return port.Visibility
}
