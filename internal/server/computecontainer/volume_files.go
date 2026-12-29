package computecontainer

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

const (
	// volumeFilesTimeout is how long a node may take to answer: it renames a
	// directory, and erases in the background.
	volumeFilesTimeout = 40 * time.Second
	// volumeNodesAtOnce bounds the nodes asked at the same time, so that some
	// that hang hold up no others.
	volumeNodesAtOnce = 16
)

// wantedFiles is where each unsettled state wants a volume's files.
var wantedFiles = map[ccrow.VolumeState]string{
	ccrow.VolumeTrashing:  proto.ComputeContainerVolumeInTrash,
	ccrow.VolumeRestoring: proto.ComputeContainerVolumeInPlace,
	ccrow.VolumeDeleting:  proto.ComputeContainerVolumeErased,
}

// keepVolumeFiles moves and erases the files of deleted and restored volumes
// until ctx ends, apart from Run's own loop: a slow storage must not hold up
// the queue. What cannot be done now is tried again with the next pass.
func (s *Service) keepVolumeFiles(ctx context.Context, b *bus.Bus) {
	sub := b.Subscribe(eventBuffer, ccrow.TopicVolumeFiles)
	defer sub.Close()
	pass := time.NewTicker(passEvery)
	defer pass.Stop()
	for {
		s.warn(ctx, "move the files of data volumes", s.settleVolumes(ctx))
		select {
		case <-ctx.Done():
			return
		case _, ok := <-sub.C():
			if !ok {
				return
			}
			for len(sub.C()) > 0 { // one pass does for all of them
				<-sub.C()
			}
		case <-pass.C:
		}
	}
}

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
	var wg sync.WaitGroup
	slots := make(chan struct{}, volumeNodesAtOnce)
	for node, list := range byNode {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			// One at a time: a node refuses two at once on a storage.
			for _, v := range list {
				if ctx.Err() != nil {
					return
				}
				s.warn(ctx, "move the files of a data volume", s.settleVolume(ctx, node, v), "volume", v.ID, "state", v.State)
			}
		}()
	}
	wg.Wait()
	return nil
}

// settleVolume has node bring v's files to where its state wants them and
// notes it once they are there. Without a node there are no files.
func (s *Service) settleVolume(ctx context.Context, node string, v ccrow.Volume) error {
	if node != "" {
		if done, err := s.moveVolumeFiles(ctx, node, v); err != nil || !done {
			return err
		}
	}
	if v.State == ccrow.VolumeDeleting {
		return s.InTenant(v.TenantID).RemoveComputeContainerVolume(v.ID)
	}
	return s.InTenant(v.TenantID).SettleComputeContainerVolume(v.ID, v.State)
}

func (s *Service) moveVolumeFiles(ctx context.Context, node string, v ccrow.Volume) (done bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, volumeFilesTimeout)
	defer cancel()
	raw, err := s.Nodes.CallNode(ctx, node, proto.RPCComputeContainerVolumeFiles,
		proto.ComputeContainerVolumeFilesParams{StorageID: v.StorageID, VolumeID: v.ID, Want: wantedFiles[v.State]})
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
