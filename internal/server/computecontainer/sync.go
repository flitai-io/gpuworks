package computecontainer

import (
	"context"
	"errors"
	"reflect"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Keeping nodes and rows in step: what a node is told, and what it answers.

// NodeState is the compute container part of a node's full desired state.
func (s *Service) NodeState(nodeID uint) ([]proto.ComputeContainer, *proto.ComputeContainerNetwork, error) {
	set, err := s.Store.NodeComputeContainersAcrossTenants(nodeID)
	if err != nil {
		return nil, nil, err
	}
	policy := s.Store.ComputeContainerPolicy()
	machines, err := s.setMachines()
	if err != nil {
		return nil, nil, err
	}
	bodies, err := s.bodies(set, policy, map[string]*peers{})
	return bodies, network(policy, s.ServerPorts(), machines), err
}

// bodies renders the compute containers of set, all on one node or each on its own.
// seen are the sets the caller has read already; bodies adds to them.
func (s *Service) bodies(set ccrow.NodeSet, policy ccrow.Policy, seen map[string]*peers) ([]proto.ComputeContainer, error) {
	if len(set.ComputeContainers) == 0 {
		return nil, nil // most nodes, when a fleet reconnects at once
	}
	shared, err := s.sharedDirs()
	if err != nil {
		return nil, err
	}
	if err := s.peersOf(set.ComputeContainers, seen); err != nil {
		return nil, err
	}
	models := map[uint]map[uint]string{} // by model, by node
	out := make([]proto.ComputeContainer, 0, len(set.ComputeContainers))
	for _, cc := range set.ComputeContainers {
		if !placed(cc) {
			continue
		}
		in := surroundings{Shared: shared, ModelPaths: map[uint]string{}, Policy: policy}
		if cc.Set != nil {
			in.Set = seen[cc.Set.ID]
		}
		if in.HostKey, err = s.HostKey(cc.ID); err != nil {
			return nil, err
		}
		if v, ok := set.Volumes[cc.VolumeID]; ok {
			in.Volume = &v
		} else if in.Set != nil {
			in.Volume = in.Set.volume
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
			if in.Pull, err = s.pullPlan(cc); err != nil {
				s.Log.Warn("plan the pull of a compute container's image", "compute_container", cc.ID, "err", err)
			}
		}
		out = append(out, nodeBody(cc, in))
	}
	return out, nil
}

// push sends compute container id to its node. A node that is away gets it with its
// next full state. seen is that of bodies.
func (s *Service) push(id string, seen map[string]*peers) error {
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
	bodies, err := s.bodies(set, s.Store.ComputeContainerPolicy(), seen)
	if err != nil {
		return err
	}
	return s.Nodes.PushToNode(uuid, proto.StateUpdate{ComputeContainers: bodies})
}

// setOf is a NodeSet of one compute container.
func (s *Service) setOf(cc ccrow.ComputeContainer) (ccrow.NodeSet, error) {
	set := ccrow.NodeSet{ComputeContainers: []ccrow.ComputeContainer{cc}, Volumes: map[string]ccrow.Volume{}}
	volume, err := s.volumeOf(cc)
	if err != nil {
		return set, err
	}
	if volume != nil {
		set.Volumes[volume.ID] = *volume
	}
	return set, nil
}

// networksChanged tells the connected nodes that run compute containers about their
// network once what they may reach differs from told, those of the last look; nil
// is the first look, which sends nothing, as in keySync. A node that cannot be
// told now reads them with its next full state.
func (s *Service) networksChanged(ctx context.Context, told **proto.ComputeContainerNetwork) {
	machines, err := s.setMachines()
	if err != nil {
		s.warn(ctx, "read the nodes with a container on their network", err)
		return // looked at again with the next pass
	}
	now := network(s.Store.ComputeContainerPolicy(), s.ServerPorts(), machines)
	if *told == nil || reflect.DeepEqual(*told, now) {
		*told = now
		return
	}
	nodes, err := s.fleet.read(ctx)
	if err != nil {
		s.warn(ctx, "read the nodes to tell what compute containers may reach", err)
		return // looked at again with the next pass
	}
	update := proto.StateUpdate{ComputeContainerNetwork: now}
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

// reportOf is what the store is told of st. The message of a pull is the last
// line of the runtime's output, new every second; it is only shown (pullOf).
func reportOf(nodeID uint, st proto.ComputeContainerStatus) ccrow.Report {
	out := ccrow.Report{
		NodeID: nodeID, ID: st.ID, State: st.State, Generation: st.Generation, Binding: st.Binding, Start: st.Start,
		Container: st.Container, Code: st.Code, Message: st.Message, Removed: st.Removed,
	}
	if st.State == proto.ComputeContainerPulling {
		out.Message = ""
	}
	if sn := st.Snapshot; sn != nil {
		out.Snapshot = &ccrow.SnapshotReport{Seq: sn.Seq, State: sn.State, Ref: sn.Ref, ImageID: sn.ImageID, SizeBytes: sn.SizeBytes, Code: sn.Code, Message: sn.Message}
	}
	return out
}
