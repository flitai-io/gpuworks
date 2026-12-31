package computecontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// volumeFilesTimeout is how long a node may take to answer: it renames a
// directory, and erases in the background.
const volumeFilesTimeout = 40 * time.Second

// wantedFiles is where each unsettled state wants a volume's files.
var wantedFiles = map[ccrow.VolumeState]string{
	ccrow.VolumeTrashing:  proto.ComputeContainerVolumeInTrash,
	ccrow.VolumeRestoring: proto.ComputeContainerVolumeInPlace,
	ccrow.VolumeDeleting:  proto.ComputeContainerVolumeErased,
}

// settleVolumes moves and erases the files of deleted and restored volumes.
func (s *Service) settleVolumes(ctx context.Context) error {
	if err := s.Store.PurgeDueComputeContainerVolumesAcrossTenants(s.Now().UTC()); err != nil {
		return err
	}
	volumes, err := s.Store.UnsettledComputeContainerVolumesAcrossTenants()
	if err != nil || len(volumes) == 0 {
		return err
	}
	byNode, err := s.volumesByNode(volumes)
	if err != nil {
		return err
	}
	// One at a time on a node: it refuses two at once on a storage.
	eachNode(ctx, byNode, func(node string, v ccrow.Volume) {
		s.warn(ctx, "move the files of a data volume", s.settleVolume(ctx, node, v), "volume", v.ID, "state", v.State)
	})
	return nil
}

// settleVolume has node bring v's files to where its state wants them and
// notes it once they are there. Without a node there are no files.
func (s *Service) settleVolume(ctx context.Context, node string, v ccrow.Volume) error {
	if node != "" {
		if done, err := s.askVolumeFiles(ctx, node, v, wantedFiles[v.State]); err != nil || !done {
			return err
		}
	}
	if v.State == ccrow.VolumeDeleting {
		return s.InTenant(v.TenantID).RemoveComputeContainerVolume(v.ID)
	}
	return s.InTenant(v.TenantID).SettleComputeContainerVolume(v.ID, v.State)
}

// askVolumeFiles has node bring v's files to where want says.
func (s *Service) askVolumeFiles(ctx context.Context, node string, v ccrow.Volume, want string) (done bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, volumeFilesTimeout)
	defer cancel()
	raw, err := s.Nodes.CallNode(ctx, node, proto.RPCComputeContainerVolumeFiles,
		proto.ComputeContainerVolumeFilesParams{StorageID: v.StorageID, VolumeID: v.ID, Want: want})
	if err != nil {
		return false, err
	}
	var out proto.ComputeContainerVolumeFilesResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, fmt.Errorf("read the node's answer: %w", err)
	}
	return out.Done, nil
}

// volumesByNode groups volumes by the connected node that can reach their
// files, under "" those that have none: never mounted, or lost with a node
// that was deleted. A volume whose nodes are all away is left out.
func (s *Service) volumesByNode(volumes []ccrow.Volume) (map[string][]ccrow.Volume, error) {
	var storageIDs []uint
	nodeIDs := map[uint]bool{}
	for _, v := range volumes {
		storageIDs = append(storageIDs, v.StorageID)
		if v.NodeID != 0 {
			nodeIDs[v.NodeID] = true
		}
	}
	slices.Sort(storageIDs)
	storages, err := s.Store.StorageNames(slices.Compact(storageIDs))
	if err != nil {
		return nil, err
	}
	ready := map[uint][]uint{} // the nodes of each shared storage
	for id, storage := range storages {
		if !storage.Shared {
			continue
		}
		nodes, err := s.Store.StorageReadyNodes(id)
		if err != nil {
			return nil, err
		}
		ready[id] = slices.Sorted(maps.Keys(nodes))
		maps.Copy(nodeIDs, nodes)
	}
	names, err := s.Store.ComputeContainerNodeNames(slices.Sorted(maps.Keys(nodeIDs)))
	if err != nil {
		return nil, err
	}
	out := map[string][]ccrow.Volume{}
	for _, v := range volumes {
		candidates := ready[v.StorageID]
		if !storages[v.StorageID].Shared {
			if _, exists := names[v.NodeID]; !exists {
				out[""] = append(out[""], v)
				continue
			}
			candidates = []uint{v.NodeID}
		}
		for _, id := range candidates {
			if uuid := names[id].UUID; uuid != "" && s.Nodes.HasCap(uuid, proto.CapComputeContainers) {
				out[uuid] = append(out[uuid], v)
				break
			}
		}
	}
	return out, nil
}
