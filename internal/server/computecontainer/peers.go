package computecontainer

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// What the members of a set (ADR 0174) are told of each other.

// peers is what the bodies of a set's members have in common.
type peers struct {
	list []proto.ComputeContainerPeer
	// key is the private one that logs the members in to each other.
	key string
	// volume is the first member's, which the others mount too, nil when it has
	// none or each has its own.
	volume *ccrow.Volume
	// ready: every member may start.
	ready bool
}

// peersOf adds the sets of the compute containers of list to seen, by ID, but for
// those that are there.
func (s *Service) peersOf(list []ccrow.ComputeContainer, seen map[string]*peers) error {
	ids := map[string]bool{}
	for _, cc := range list {
		if cc.Set != nil && seen[cc.Set.ID] == nil {
			ids[cc.Set.ID] = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sets, err := s.Store.SetMembersAcrossTenants(slices.Sorted(maps.Keys(ids)))
	if err != nil {
		return err
	}
	var nodes []uint
	for _, members := range sets {
		for _, m := range members {
			nodes = append(nodes, m.NodeID)
		}
	}
	addresses, err := s.NodeAddresses(nodes)
	if err != nil {
		return err
	}
	for id, members := range sets {
		if seen[id], err = s.peersIn(id, members, addresses); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) peersIn(id string, members []ccrow.ComputeContainer, addresses map[uint][]string) (*peers, error) {
	out := &peers{ready: true}
	var err error
	if out.key, err = s.HostKey("set " + id); err != nil {
		return nil, err
	}
	for _, m := range members {
		if m.Desired == proto.ComputeContainerDesiredDeleted {
			continue
		}
		out.ready = out.ready && ccrow.Ready(m.Created, m.State)
		if m.Set.Address == "" {
			continue
		}
		public, err := s.publicHostKey(m.ID)
		if err != nil {
			return nil, err
		}
		out.list = append(out.list, proto.ComputeContainerPeer{Name: PeerName(m.Set.Pos), Address: m.Set.Address, HostKey: public, NodeAddresses: addresses[m.NodeID]})
	}
	if first := members[0]; first.VolumeID != "" {
		v, err := s.volumeOf(first)
		if err != nil {
			return nil, err
		}
		if v.NodeID == 0 { // one of a node's own storage is that member's alone
			out.volume = v
		}
	}
	return out, nil
}

// publicHostKey is what container's SSH server shows, as a line of known_hosts has
// it.
func (s *Service) publicHostKey(container string) (string, error) {
	private, err := s.HostKey(container)
	if err != nil {
		return "", err
	}
	signer, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

// addTo completes body, that of the member cc.
func (p *peers) addTo(body *proto.ComputeContainer, cc ccrow.ComputeContainer) {
	body.HostNetwork = &proto.ComputeContainerHostNetwork{Address: cc.Set.Address, RDMA: cc.Set.RDMA, Peers: p.list, PeerKey: p.key}
	body.Prepare = !cc.Created && !p.ready
}

// setMachines are the addresses of the nodes with a container on their own
// network, which no compute container but its peers may reach. Every node that
// connects is told them, so the addresses are read again only when the nodes
// change or the last look is old.
func (s *Service) setMachines() ([]string, error) {
	nodes, err := s.Store.SetNodesAcrossTenants()
	if err != nil || len(nodes) == 0 {
		return nil, err
	}
	s.machines.mu.Lock()
	defer s.machines.mu.Unlock()
	if slices.Equal(nodes, s.machines.nodes) && s.Now().Sub(s.machines.at) < addressesFor {
		return s.machines.addresses, nil
	}
	addresses, err := s.NodeAddresses(nodes)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, list := range addresses {
		out = append(out, list...)
	}
	slices.Sort(out)
	s.machines.nodes, s.machines.addresses, s.machines.at = nodes, slices.Compact(out), s.Now()
	return s.machines.addresses, nil
}

// addressesFor is how long a node's addresses are taken for what they were.
const addressesFor = 30 * time.Second

// setAddresses is the last look of setMachines.
type setAddresses struct {
	mu        sync.Mutex
	nodes     []uint
	addresses []string
	at        time.Time
}
