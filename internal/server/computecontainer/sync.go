package computecontainer

import (
	"context"
	"errors"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// Keeping nodes and rows in step: what a node is told, and what it answers.

// NodeState is the compute container part of a node's full desired state.
func (s *Service) NodeState(nodeID uint) ([]proto.ComputeContainer, *proto.ComputeContainerNetwork, error) {
	set, err := s.Store.NodeComputeContainersAcrossTenants(nodeID)
	if err != nil {
		return nil, nil, err
	}
	policy := s.Store.ComputeContainerPolicy()
	bodies, err := s.bodies(set, policy)
	return bodies, network(policy, s.ServerPorts()), err
}

// bodies renders the compute containers of set, all on one node or each on its own.
func (s *Service) bodies(set ccrow.NodeSet, policy ccrow.Policy) ([]proto.ComputeContainer, error) {
	if len(set.ComputeContainers) == 0 {
		return nil, nil // most nodes, when a fleet reconnects at once
	}
	shared, err := s.sharedDirs()
	if err != nil {
		return nil, err
	}
	administrators, err := s.Store.AdministratorSSHKeysAcrossTenants()
	if err != nil {
		return nil, err
	}
	models := map[uint]map[uint]string{} // by model, by node
	out := make([]proto.ComputeContainer, 0, len(set.ComputeContainers))
	for _, cc := range set.ComputeContainers {
		if !placed(cc) {
			continue
		}
		in := surroundings{Shared: shared, ModelPaths: map[uint]string{}, AuthorizedKeys: lines(set.Keys[cc.UserID], administrators[siteWide], administrators[cc.TenantID]), Policy: policy}
		if v, ok := set.Volumes[cc.VolumeID]; ok {
			in.Volume = &v
		}
		for _, m := range cc.Mounts {
			if m.Kind != ccrow.MountModel {
				continue
			}
			if models[m.RefID] == nil {
				if models[m.RefID], err = s.Store.ModelPathsByNode(m.RefID); err != nil {
					return nil, err
				}
			}
			in.ModelPaths[m.RefID] = models[m.RefID][cc.NodeID]
		}
		if !cc.Created && cc.Desired == proto.ComputeContainerDesiredRunning {
			// Only a first start pulls. A node with no way to pull says so
			// itself, as a failure of the container.
			if in.Pull, err = s.Nodes.ImagePullPlan(cc.NodeID, cc.Image); err != nil {
				s.Log.Warn("plan the pull of a compute container's image", "compute_container", cc.ID, "err", err)
			}
		}
		out = append(out, nodeBody(cc, in))
	}
	return out, nil
}

// siteWide is where the keys of the site's administrators are listed.
const siteWide = 0

// lines are the authorized_keys lines of every key once. A container's sshd
// takes the keys of all who may log in; the gateway, the only way there,
// decides at each login whether they still may.
func lines(lists ...[]sshkeys.Key) []string {
	out := []string{}
	for _, keys := range lists {
		for _, k := range keys {
			if !slices.Contains(out, k.PublicKey) {
				out = append(out, k.PublicKey)
			}
		}
	}
	return out
}

// push sends compute container id to its node. A node that is away gets it with its
// next full state.
func (s *Service) push(id string) error {
	cc, err := s.Store.GetComputeContainerAcrossTenants(id)
	if errors.Is(err, ccrow.ErrNotFound) {
		s.live.Forget(id)
		return nil
	}
	if err != nil {
		return err
	}
	s.live.renewed(id)
	if !placed(cc) {
		return nil
	}
	nodes, err := s.Store.ComputeContainerNodeNames([]uint{cc.NodeID})
	if err != nil {
		return err
	}
	uuid := nodes[cc.NodeID].UUID
	if uuid == "" || !s.Nodes.HasCap(uuid, proto.CapComputeContainers) {
		return nil
	}
	set, err := s.setOf(cc)
	if err != nil {
		return err
	}
	bodies, err := s.bodies(set, s.Store.ComputeContainerPolicy())
	if err != nil {
		return err
	}
	return s.Nodes.PushToNode(uuid, proto.StateUpdate{ComputeContainers: bodies})
}

// setOf is a NodeSet of one compute container.
func (s *Service) setOf(cc ccrow.ComputeContainer) (ccrow.NodeSet, error) {
	set := ccrow.NodeSet{ComputeContainers: []ccrow.ComputeContainer{cc}, Volumes: map[string]ccrow.Volume{}, Keys: map[uint][]sshkeys.Key{}}
	volume, err := s.volumeOf(cc)
	if err != nil {
		return set, err
	}
	if volume != nil {
		set.Volumes[volume.ID] = *volume
	}
	set.Keys[cc.UserID], err = s.InTenant(cc.TenantID).SSHKeys(cc.UserID)
	return set, err
}

// networksChanged tells the connected nodes that run compute containers about their
// network once the site's prefixes differ from told, those of the last look; nil
// is the first look, which sends nothing, as in keySync. A node that cannot be
// told now reads them with its next full state.
func (s *Service) networksChanged(ctx context.Context, told *[]string) {
	p := s.Store.ComputeContainerPolicy()
	now := append([]string{p.ContainerNetwork}, p.DenyNetworks...)
	if *told == nil || slices.Equal(*told, now) {
		*told = now
		return
	}
	nodes, err := s.fleet.read(ctx)
	if err != nil {
		s.warn(ctx, "read the nodes to tell what compute containers may reach", err)
		return // looked at again with the next pass
	}
	update := proto.StateUpdate{ComputeContainerNetwork: network(p, s.ServerPorts())}
	for _, n := range nodes {
		if n.Capable {
			s.warn(ctx, "tell a node what compute containers may reach", s.Nodes.PushToNode(n.UUID, update), "node", n.Name)
		}
	}
	*told = now
}

// HandleStatus takes a node's report of a compute container.
func (s *Service) HandleStatus(nodeID uint, st proto.ComputeContainerStatus) error {
	if !proto.ValidComputeContainerID(st.ID) {
		return nil
	}
	report := reportOf(nodeID, st)
	store, volume := s.live.see(st, report)
	if store {
		if err := s.Store.ApplyComputeContainerReportAcrossTenants(report); err != nil {
			return err
		}
		if st.Removed {
			s.live.Forget(st.ID)
			return nil
		}
		s.live.applied(st.ID, report)
	}
	if volume {
		return s.recordVolume(nodeID, st)
	}
	return nil
}

func (s *Service) recordVolume(nodeID uint, st proto.ComputeContainerStatus) error {
	cc, err := s.Store.GetComputeContainerAcrossTenants(st.ID)
	if errors.Is(err, ccrow.ErrNotFound) || (err == nil && (cc.VolumeID == "" || cc.NodeID != nodeID)) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.InTenant(cc.TenantID).RecordComputeContainerVolumeUsage(cc.VolumeID, *st.VolumeBytes, st.VolumeQuota, s.Now().UTC().Truncate(time.Second)); err != nil {
		return err
	}
	s.live.measured(st.ID, *st.VolumeBytes, st.VolumeQuota)
	return nil
}

func reportOf(nodeID uint, st proto.ComputeContainerStatus) ccrow.Report {
	out := ccrow.Report{
		NodeID: nodeID, ID: st.ID, State: st.State, Generation: st.Generation, Binding: st.Binding, Start: st.Start,
		Container: st.Container, Code: st.Code, Message: st.Message, Removed: st.Removed,
	}
	if sn := st.Snapshot; sn != nil {
		out.Snapshot = &ccrow.SnapshotReport{Seq: sn.Seq, State: sn.State, Ref: sn.Ref, ImageID: sn.ImageID, SizeBytes: sn.SizeBytes, Code: sn.Code, Message: sn.Message}
	}
	return out
}
