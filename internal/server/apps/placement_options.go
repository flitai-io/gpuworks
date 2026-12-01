package apps

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// PlacementStore lists the storages the create dialog weighs. *store.Store
// satisfies it; a store without it gives the dialog no storages.
type PlacementStore interface {
	AppStorages() ([]approw.Storage, error)
}

// Placement is what the dialog that creates an instance of app needs: each
// storage that could hold its data and each node that could take it with
// its data on storageID, with why one cannot. The rules are the ones Create
// applies (storageReason, nodeReason), so the dialog and the create never
// disagree. It reads the storages once, the online nodes once and the
// nodes where the storage is ready once.
func (s *Service) Placement(ctx context.Context, app string, storageID uint) (dto.AppPlacement, error) {
	_, spec, err := s.installed(app)
	if err != nil {
		return dto.AppPlacement{}, err
	}
	out := dto.AppPlacement{Storages: []dto.AppPlacementStorage{}, Nodes: []dto.AppPlacementNode{}}
	if spec.Data != nil {
		if ps, ok := s.store.(PlacementStore); ok {
			storages, err := ps.AppStorages()
			if err != nil {
				return dto.AppPlacement{}, err
			}
			for _, st := range storages {
				reason := storageReason(spec, st)
				out.Storages = append(out.Storages, dto.AppPlacementStorage{
					ID: st.ID, Name: st.Name, Type: st.Type, Default: st.Default, Eligible: reason == "", Reason: reason,
				})
			}
		}
		if storageID == 0 {
			return out, nil
		}
	} else {
		storageID = 0
	}
	nodes, err := s.store.OnlineAppNodes()
	if err != nil {
		return dto.AppPlacement{}, err
	}
	var storageNodes []approw.Node
	if storageID != 0 {
		storageNodes, err = s.store.AppStorageNodes(storageID)
		if errors.Is(err, approw.ErrNotFound) {
			return out, nil
		}
		if err != nil {
			return dto.AppPlacement{}, err
		}
		for _, node := range storageNodes {
			if !containsNode(nodes, node.ID) {
				nodes = append(nodes, node)
			}
		}
	}
	for _, node := range nodes {
		reason := s.nodeReason(node, storageID, storageNodes)
		out.Nodes = append(out.Nodes, dto.AppPlacementNode{NodeUUID: node.UUID, NodeName: node.Name, Eligible: reason == "", Reason: reason})
	}
	return out, nil
}
