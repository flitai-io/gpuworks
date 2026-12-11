package apps

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Create creates an instance of an installed app: it checks the name and the
// storage, chooses the node (the one named, or the best online one) and its
// ports, and stores it with a new gateway key owned by userID. Its creation
// then sends it to its node. An app with only jobs gets an instance too: no
// container, no ports, no entry, state jobs_only; it is the data location its
// jobs run against (ADR 0145).
func (s *Service) Create(ctx context.Context, req dto.AppInstanceCreateRequest, userID uint) (dto.AppInstance, error) {
	req.App, req.Name, req.NodeUUID = strings.TrimSpace(req.App), strings.TrimSpace(req.Name), strings.TrimSpace(req.NodeUUID)
	app, spec, err := s.installed(req.App)
	if err != nil {
		return dto.AppInstance{}, err
	}
	if err := s.checkStorage(app.Name, spec, req.StorageID); err != nil {
		return dto.AppInstance{}, err
	}
	s.placeMu.Lock()
	defer s.placeMu.Unlock()
	name, err := s.instanceName(app.Name, req.Name)
	if err != nil {
		return dto.AppInstance{}, err
	}
	nodes, err := s.candidates(req.NodeUUID, req.StorageID)
	if err != nil {
		return dto.AppInstance{}, err
	}
	id, err := newInstanceID()
	if err != nil {
		return dto.AppInstance{}, err
	}
	web, endpoint := residentPorts(spec.Resident())
	var portsErr error
	for _, node := range nodes {
		webPort, endpointPort, err := s.allocatePorts(node, web, endpoint, nil)
		if err != nil {
			portsErr = err
			continue
		}
		in := approw.NewInstance{ID: id, Name: name, App: app.Name, NodeID: node.ID, StorageID: req.StorageID, UserID: userID,
			WebPort: webPort, GatewayPort: endpointPort}
		row, err := s.store.CreateAppInstance(in)
		switch {
		case errors.Is(err, approw.ErrNameTaken):
			return dto.AppInstance{}, nameTaken(name)
		case errors.Is(err, approw.ErrNotInstalled):
			return dto.AppInstance{}, notInstalled(app.Name)
		case err != nil:
			return dto.AppInstance{}, err
		}
		mode := EntryMode(app, spec)
		if spec.Resident() == nil {
			row = s.markJobsOnly(row)
		} else {
			row = s.assignEntryPort(row, mode)
		}
		out := s.instanceDTO(row, text(spec.Title), mode, spec, &names{store: s.store})
		out.Actions = instanceActions(out, spec, len(s.entryPorts) > 0)
		return out, nil
	}
	return dto.AppInstance{}, portsErr
}

// List returns every instance, oldest first.
func (s *Service) List(ctx context.Context) ([]dto.AppInstance, error) {
	rows, err := s.store.ListAppInstances()
	if err != nil {
		return nil, err
	}
	n := &names{store: s.store}
	out := make([]dto.AppInstance, 0, len(rows))
	for _, row := range rows {
		title, mode, spec := s.appLabel(row.App)
		item := s.instanceDTO(row, title, mode, spec, n)
		item.Actions = instanceActions(item, spec, len(s.entryPorts) > 0)
		out = append(out, item)
	}
	return out, nil
}

// appLabel is an app's title, entry mode and spec for an instance's row;
// the name, none and nil for an app whose file does not parse.
func (s *Service) appLabel(name string) (dto.AppText, string, *appspec.Spec) {
	app, spec, err := s.installed(name)
	if err != nil {
		return dto.AppText{EN: name, ZH: name}, EntryNone, nil
	}
	return text(spec.Title), EntryMode(app, spec), spec
}

// Get returns one instance with its access to deployed models and its data
// directories.
func (s *Service) Get(ctx context.Context, id string) (dto.AppInstanceDetail, error) {
	row, err := s.instance(id)
	if err != nil {
		return dto.AppInstanceDetail{}, err
	}
	title, mode, spec := s.appLabel(row.App)
	out := dto.AppInstanceDetail{AppInstance: s.instanceDTO(row, title, mode, spec, &names{store: s.store}), DataDirs: []dto.AppDataDir{}}
	out.Actions = instanceActions(out.AppInstance, spec, len(s.entryPorts) > 0)
	if spec == nil {
		return out, nil
	}
	res := spec.Resident()
	if res == nil {
		return out, nil
	}
	if res.Gateway {
		access := &dto.AppAccess{GatewayURL: GatewayURL(row.GatewayPort)}
		if prefix, err := s.store.APIKeyPrefixByID(row.GatewayKeyID); err == nil {
			access.GatewayKeyMasked = prefix + "…"
		}
		out.Access = access
	}
	if spec.Data != nil {
		for _, v := range res.Volumes {
			rel := AppDataRel(row.App)
			if v.Base == appspec.VarInstanceData {
				rel = InstanceDataRel(row.App, row.ID)
			}
			rel = path.Join(rel, v.Sub)
			dir := dto.AppDataDir{Path: rel, Mount: v.Target, ReadOnly: v.ReadOnly}
			if v.Label != nil {
				label := text(*v.Label)
				dir.Label = &label
			}
			out.DataDirs = append(out.DataDirs, dir)
		}
		// Parents first, as their binds are made.
		sort.SliceStable(out.DataDirs, func(i, j int) bool {
			return strings.Count(out.DataDirs[i].Mount, "/") < strings.Count(out.DataDirs[j].Mount, "/")
		})
	}
	return out, nil
}

// Start asks for the instance to run; starting a stopped one is a new
// generation.
func (s *Service) Start(ctx context.Context, id string) error {
	if err := s.hasResident(id); err != nil {
		return err
	}
	return storeErr(id, s.store.SetAppDesired(id, true, false))
}

// Stop stops the container; the instance keeps its ports, key and data.
// Its job runs are not touched: each ends on its own or by a cancel.
func (s *Service) Stop(ctx context.Context, id string) error {
	if err := s.hasResident(id); err != nil {
		return err
	}
	return storeErr(id, s.store.SetAppDesired(id, false, false))
}

// Restart recreates the container (a new generation) and starts a stopped
// instance.
func (s *Service) Restart(ctx context.Context, id string) error {
	if err := s.hasResident(id); err != nil {
		return err
	}
	return storeErr(id, s.store.SetAppDesired(id, true, true))
}

// Delete removes the instance and revokes its gateway key, and tells its
// node to remove the container; a node offline now is told by the full
// desired state it gets when it returns, which no longer lists it. Its job
// runs that have ended go with it (their containers too); an instance with a
// run that has not ended is kept (APP_INSTANCE_HAS_ACTIVE_RUNS): cancel the
// run first. The data directories on the storage stay.
func (s *Service) Delete(ctx context.Context, id string) error {
	if _, err := s.instance(id); err != nil {
		return err
	}
	if wst, err := s.workspaceStore(); err == nil {
		rows, err := wst.AppWorkspacesForInstance(id)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			return messages.NewProductError(messages.ErrorAppInstanceHasWorkspaces,
				fmt.Sprintf("app instance %s has %d workspaces; delete them first", id, len(rows)), map[string]any{"id": id, "count": len(rows)})
		}
	}
	s.placeMu.Lock()
	row, runs, err := s.deleteInstance(id)
	s.placeMu.Unlock()
	if errors.Is(err, approw.ErrInstanceHasActiveRuns) {
		return messages.NewProductError(messages.ErrorAppInstanceHasActiveRuns,
			"app instance "+id+" has job runs that have not ended; cancel them first", map[string]any{"id": id})
	}
	if err != nil {
		return storeErr(id, err)
	}
	s.removeRunContainers(runs)
	s.nodes.ForgetAppProgress(id)
	node, err := s.store.AppNodeByID(row.NodeID)
	if err != nil || !s.nodes.Online(node.UUID) {
		return nil
	}
	if err := s.nodes.PushToNode(node.UUID, proto.StateUpdate{RemovedApps: []string{id}}); err != nil {
		s.log.Warn("tell node to remove app instance", "app", id, "node", node.UUID, "err", err)
	}
	return nil
}

// RevealKey returns the instance's gateway key in clear.
func (s *Service) RevealKey(ctx context.Context, id string) (string, error) {
	if _, err := s.instance(id); err != nil {
		return "", err
	}
	key, err := s.store.AppGatewayKey(id)
	return key, storeErr(id, err)
}

// ResetKey replaces the gateway key, owned by userID: the old one stops
// working at once and the container is recreated with the new one.
func (s *Service) ResetKey(ctx context.Context, id string, userID uint) error {
	if _, err := s.instance(id); err != nil {
		return err
	}
	return storeErr(id, s.store.ResetAppGatewayKey(id, userID))
}

// NodeUUID is the node an instance is placed on, for the routes that reach
// its container (its logs).
func (s *Service) NodeUUID(ctx context.Context, id string) (string, error) {
	row, err := s.instance(id)
	if err != nil {
		return "", err
	}
	node, err := s.store.AppNodeByID(row.NodeID)
	return node.UUID, err
}
