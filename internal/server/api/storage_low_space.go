package api

import (
	"net/url"
	"strconv"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// storageSpaceLow is the one value of GET /storages?space=: the storages with
// less free than the site's reserve on a connected node.
const storageSpaceLow = "low"

func storageSpaceFilterOf(values url.Values) (lowOnly bool, err error) {
	raw, ok := listParam(values, "space")
	if ok && raw != storageSpaceLow {
		return false, listFilterError("space", raw)
	}
	return ok, nil
}

// attentionLowStorages: GET /storages?space=low. It goes through the fleet
// snapshot once for all storages.
func (a *apiHandlers) attentionLowStorages() ([]attentionFound, error) {
	storages, err := a.d.Store.ListStorages()
	if err != nil {
		return nil, err
	}
	nodes, err := a.d.Store.FleetNodes()
	if err != nil {
		return nil, err
	}
	policy := a.d.Store.StoragePolicy()
	low := map[uint][]*store.Node{}
	views := a.nodeConnectionViews(nodes)
	for i := range views {
		node := &views[i]
		if node.State == store.NodeStateOffline || node.State == store.NodeStateConnecting {
			continue // what it measured is stale
		}
		for id, room := range store.StorageRooms(policy, node) {
			if room < 0 {
				low[id] = append(low[id], node)
			}
		}
	}
	found := attentionFound{list: "storages", filter: dto.ListFilter{"space": {storageSpaceLow}}}
	for i := range storages {
		row := &storages[i]
		if len(low[row.ID]) == 0 {
			continue
		}
		targets, err := a.d.Store.StorageNodes(row.ID)
		if err != nil {
			return nil, err
		}
		for _, node := range low[row.ID] {
			if _, applies := store.StorageOnNode(row, targets, node); applies {
				found.objects = append(found.objects, dto.AttentionObject{ID: strconv.FormatUint(uint64(row.ID), 10), Name: row.Name})
				break
			}
		}
	}
	return []attentionFound{found}, nil
}
