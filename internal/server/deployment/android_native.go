package deployment

import (
	"reflect"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func (s *Service) createAndroid(c Caller, r dto.DeployRequest) (*CreatedDeployment, error) {
	// A native launch has no host path, registry, container flags or shell.
	// Refuse other fields, including any future container options.
	allowed := dto.DeployRequest{ModelID: r.ModelID, HealthCheck: r.HealthCheck, HealthCheckThresholdSec: r.HealthCheckThresholdSec, NodeUUID: r.NodeUUID, TemplateSpecName: r.TemplateSpecName, Engine: proto.AndroidEngine, Replicas: r.Replicas}
	if c.Tenant != store.DefaultTenantID || r.ModelID == 0 || r.NodeUUID == "" || r.TemplateSpecName == "" || (r.Replicas != 0 && r.Replicas != 1) || !reflect.DeepEqual(r, allowed) {
		return nil, invalid(productError(messages.ErrorAndroidReplicaInvalid, "Expected a single installed Android model and its node", nil))
	}
	n, err := s.d.Store.NodeWithGPUs(r.NodeUUID)
	if err != nil {
		return nil, invalid(err)
	}
	if s.d.NodeCaps == nil || !slices.Contains(inferencecatalog.AndroidModels(n, s.d.NodeCaps(n.UUID)), r.TemplateSpecName) {
		return nil, conflict(productError(messages.ErrorAndroidBundleUnavailable, "Android model unavailable on this node", nil))
	}
	m, err := s.d.Store.GetModel(r.ModelID)
	if err != nil || inferencecatalog.AndroidProfile(m) != r.TemplateSpecName {
		return nil, invalid(productError(messages.ErrorAndroidReplicaInvalid, "Model does not match this Android profile", nil))
	}
	if err := ValidateHealthCheckThreshold(&r); err != nil {
		return nil, invalid(err)
	}
	check, threshold, err := CreateHealthCheck(&r, m)
	if err != nil {
		return nil, invalid(err)
	}
	reqs, err := requestRequirements(&r)
	if err != nil {
		return nil, invalid(err)
	}
	// One native engine owns the phone. Its stable name also serializes
	// concurrent create requests through the tenant's served-name check.
	d := &store.Deployment{ModelID: m.ID, HealthCheck: check, HealthCheckThresholdSec: threshold, State: store.DeployActive, NodeID: n.ID, Name: r.TemplateSpecName + " · " + n.Name, ServedName: "android-" + n.UUID, Engine: proto.AndroidEngine, TemplateSpecName: r.TemplateSpecName, Replicas: 1, NNodes: 1, QuickParams: "{}", Env: "{}", TokenizeDisabled: true}
	state := createState{s: s, caller: c, node: n, reqs: reqs}
	if err := state.persist(d); err != nil {
		return nil, err
	}
	return &CreatedDeployment{Deployment: state.created}, nil
}
