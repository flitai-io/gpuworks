package apps

import (
	"errors"
	"fmt"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Replacing an installed app's file (an import, a builtin's new version)
// must leave every existing instance able to run the new content. What the
// platform can supply by itself it supplies in the same transaction as the
// file: the ports a newly declared web interface, gateway access or calls
// need, picked exactly as instance creation picks them (allocatePorts);
// every instance already has its gateway key. What it cannot - a storage
// for an app that now keeps data, which an administrator must choose - makes
// the replacement fail with every instance that lacks it. Removing a
// capability needs nothing: the instance keeps what it held.

// What an instance lacks for new content (dto.AppInstanceLack.Lacks).
const lackStorage = "storage"

// What an import gave an instance (dto.AppImportInstance.Assigned).
const (
	assignedWebPort      = "web_port"
	assignedEndpointPort = "endpoint_port"
)

// instancesLack refuses content some instances cannot run: 409 with each
// instance and what it lacks.
type instancesLack struct {
	*messages.ProductError
	Instances []dto.AppInstanceLack
}

func (e *instancesLack) Unwrap() error { return e.ProductError }

// LackingInstances are the instances the refusal lists, for the response
// body.
func (e *instancesLack) LackingInstances() []dto.AppInstanceLack { return e.Instances }

// contentPorts checks the instances of an installed app against its new
// content spec: the ports each one needs and lacks, chosen on its node, or
// the instances that need a storage they were created without. s.placeMu
// is held, so the ports chosen stay free until they are written.
func (s *Service) contentPorts(app string, spec *appspec.Spec, instances []approw.Instance) ([]approw.PortAssignment, error) {
	var lacking []dto.AppInstanceLack
	if spec.Data != nil {
		for _, inst := range instances {
			if inst.StorageID == 0 {
				lacking = append(lacking, dto.AppInstanceLack{ID: inst.ID, Name: inst.Name, Lacks: []string{lackStorage}})
			}
		}
	}
	if len(lacking) > 0 {
		names := make([]string, 0, len(lacking))
		for _, l := range lacking {
			names = append(names, l.Name)
		}
		list := strings.Join(names, ", ")
		which := "instances " + list + " were created without a storage: delete and recreate them"
		if len(lacking) == 1 {
			which = "instance " + list + " was created without a storage: delete and recreate it"
		}
		return nil, &instancesLack{
			ProductError: messages.NewProductError(messages.ErrorAppInstancesLackStorage,
				fmt.Sprintf("app %s now keeps data, but %s with a storage, or keep the earlier declaration", app, which),
				map[string]any{"app": app, "count": len(lacking), "instances": list}),
			Instances: lacking,
		}
	}
	web, endpoint := residentPorts(spec.Resident())
	var out []approw.PortAssignment
	handed := map[uint]map[int]bool{} // per node, the ports this pass gave
	for _, inst := range instances {
		needWeb, needEndpoint := web && inst.WebPort == 0, endpoint && inst.GatewayPort == 0
		if !needWeb && !needEndpoint {
			continue
		}
		node, err := s.store.AppNodeByID(inst.NodeID)
		if err != nil {
			return nil, err
		}
		if handed[node.ID] == nil {
			handed[node.ID] = map[int]bool{}
		}
		webPort, endpointPort, err := s.allocatePorts(node, needWeb, needEndpoint, handed[node.ID])
		if err != nil {
			return nil, err
		}
		handed[node.ID][webPort], handed[node.ID][endpointPort] = true, true
		out = append(out, approw.PortAssignment{ID: inst.ID, WebPort: webPort, GatewayPort: endpointPort})
	}
	return out, nil
}

// putApp installs app, whose parsed file is spec, or replaces the installed
// one of its name, giving its instances what the new content needs
// (contentPorts) in the same transaction. It returns what was done and the
// instances as they were before, by ID. An app installed from another source
// is approw.ErrSourceConflict before anything is checked.
func (s *Service) putApp(app approw.App, spec *appspec.Spec, mounts *[]approw.StorageMountGrant) (approw.PutResult, map[string]approw.Instance, error) {
	s.placeMu.Lock()
	defer s.placeMu.Unlock()
	existing, err := s.store.AppByName(app.Name)
	switch {
	case errors.Is(err, approw.ErrNotFound):
		put, err := s.store.PutAppWithGrants(app, nil, mounts)
		return put, nil, err
	case err != nil:
		return approw.PutResult{}, nil, err
	case existing.Source != app.Source:
		return approw.PutResult{}, nil, approw.ErrSourceConflict
	}
	instances, err := s.store.AppInstancesOfApp(app.Name)
	if err != nil {
		return approw.PutResult{}, nil, err
	}
	ports, err := s.contentPorts(app.Name, spec, instances)
	if err != nil {
		return approw.PutResult{}, nil, err
	}
	put, err := s.store.PutAppWithGrants(app, ports, mounts)
	if err != nil {
		return approw.PutResult{}, nil, err
	}
	byID := make(map[string]approw.Instance, len(instances))
	for _, inst := range instances {
		byID[inst.ID] = inst
	}
	return put, byID, nil
}

// recreatedDTO lists the instances an import gave a new generation, with
// the ports it gave each (before are the instances as they were).
func recreatedDTO(put approw.PutResult, before map[string]approw.Instance, spec *appspec.Spec) []dto.AppImportInstance {
	web, endpoint := residentPorts(spec.Resident())
	assigned := map[string]bool{}
	for _, id := range put.Assigned {
		assigned[id] = true
	}
	out := make([]dto.AppImportInstance, 0, len(put.Bumped))
	for _, id := range put.Bumped {
		inst := before[id]
		item := dto.AppImportInstance{ID: id, Name: inst.Name, Assigned: []string{}}
		if assigned[id] {
			if web && inst.WebPort == 0 {
				item.Assigned = append(item.Assigned, assignedWebPort)
			}
			if endpoint && inst.GatewayPort == 0 {
				item.Assigned = append(item.Assigned, assignedEndpointPort)
			}
		}
		out = append(out, item)
	}
	return out
}
