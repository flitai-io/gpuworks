package apps

import (
	"context"
	"errors"
	"slices"
	"sort"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// WorkspaceOptions is what an app's form that creates a workspace of
// instanceID needs: every connected node with why it cannot hold a
// workspace (agent, offline), whether the instance's data is readable
// there, which of models it cannot read, and its cards with whether each is
// idle; the platform models a workspace may mount (at most
// MaxJobModelOptions); the app's storage mount grants; the instance's
// bounds. Node-scoped reads, as the job options make.
func (s *Service) WorkspaceOptions(ctx context.Context, instanceID string, models []uint) (dto.AppWorkspaceOptions, error) {
	out := dto.AppWorkspaceOptions{Nodes: []dto.AppWorkspaceNodeOption{}, Models: []dto.AppJobModelRef{},
		StorageMounts: []dto.AppWorkspaceStorageOpt{}}
	wst, err := s.workspaceStore()
	if err != nil {
		return out, err
	}
	js, err := s.jobStore()
	if err != nil {
		return out, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return out, err
	}
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return out, err
	}
	l := s.workspaceLimits()
	out.Limits = dto.AppWorkspaceOptionsLimits{Workspaces: l.PerInstance, Cards: l.CardsPerInstance, SnapshotMaxBytes: l.SnapshotMaxBytes}

	nodes, err := s.store.OnlineAppNodes()
	if err != nil {
		return out, err
	}
	var dataNodes []approw.Node
	hasData := spec.Data != nil && inst.StorageID != 0
	if hasData {
		if dataNodes, err = s.store.AppStorageNodes(inst.StorageID); err != nil {
			return out, err
		}
	}
	for _, node := range nodes {
		item := dto.AppWorkspaceNodeOption{NodeUUID: node.UUID, NodeName: node.Name, Reason: s.workspaceNodeReason(node),
			InstanceData:  hasData && slices.ContainsFunc(dataNodes, func(n approw.Node) bool { return n.ID == node.ID }),
			MissingModels: []uint{}, GPUs: []dto.AppPlatformGPU{}}
		if item.Reason == "" {
			cards, err := js.AppJobNodeCards(node.ID)
			if err != nil {
				return out, err
			}
			for _, c := range cards {
				if item.AcceleratorVendor == "" {
					item.AcceleratorVendor = c.Vendor
				}
				item.GPUs = append(item.GPUs, dto.AppPlatformGPU{Index: c.Index, Name: c.Name, MemoryBytes: c.MemoryBytes, Idle: c.Busy == ""})
			}
			for _, id := range models {
				presence, err := js.AppModelOn(id, node.ID)
				if err != nil && !errors.Is(err, approw.ErrNotFound) {
					return out, err
				}
				if !presence.Ready {
					item.MissingModels = append(item.MissingModels, id)
				}
			}
		}
		out.Nodes = append(out.Nodes, item)
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].NodeName < out.Nodes[j].NodeName })

	all, err := js.AppModels(MaxJobModelOptions)
	if err != nil {
		return out, err
	}
	for _, m := range all {
		out.Models = append(out.Models, dto.AppJobModelRef{ID: m.ID, Name: m.Name, SourceID: m.SourceID})
	}

	grants, err := wst.AppStorageMountGrants(app.Name)
	if err != nil {
		return out, err
	}
	for _, g := range grants {
		item := dto.AppWorkspaceStorageOpt{StorageID: g.StorageID, PathPrefix: g.PathPrefix, ReadOnly: g.ReadOnly}
		if st, err := s.store.AppStorage(g.StorageID); err == nil {
			item.StorageName = st.Name
		} else if !errors.Is(err, approw.ErrNotFound) {
			return out, err
		}
		out.StorageMounts = append(out.StorageMounts, item)
	}
	return out, nil
}
