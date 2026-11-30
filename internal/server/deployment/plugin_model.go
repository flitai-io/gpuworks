package deployment

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// PluginModel reports launch facts for a directly routable replica. A PD
// stage or distributed rank cannot itself serve the complete request.
func PluginModel(dep *store.Deployment, model *store.Model, inst *store.Instance) extapi.HostModel {
	result := extapi.HostModel{
		ID: inst.UUID, Label: model.DisplayName(), Model: dep.ServedName,
		Source: model.Source + ":" + model.SourceID, Revision: model.Revision,
		Quantization: model.QuantLabel, StorageDtype: model.Dtype,
		DeploymentID: strconv.FormatUint(uint64(dep.ID), 10),
	}
	switch {
	case !inferenceapi.AllowsContractRequest(inferenceapi.ModelContract(model), "POST", "/v1/chat/completions"):
		result.UnavailableReason = "chat_operation_unavailable"
	case inst.Role != "" || inst.NNodes > 1 || inst.Headless || dep.ServedName == "":
		result.UnavailableReason = "unsupported_topology"
	case inst.ContainerID == "" || inst.UUID == "":
		result.UnavailableReason = "instance_generation_unknown"
	default:
		var desired proto.InstanceDesiredState
		if json.Unmarshal([]byte(inst.DesiredStateJSON), &desired) == nil {
			result.ContextWindow, _ = strconv.Atoi(plugLaunchArg(desired.Argv, "--max-model-len", "--context-length"))
			result.ComputeDtype = plugLaunchArg(desired.Argv, "--dtype")
			if result.ComputeDtype == "auto" {
				result.ComputeDtype = ""
			}
			if quant := plugLaunchArg(desired.Argv, "--quantization"); quant != "" {
				result.Quantization = quant
			}
		}
		if result.ContextWindow < 2 {
			result.ContextWindow = 0
			result.UnavailableReason = "context_window_unknown"
			break
		}
		result.MaxOutputTokens = min(4096, result.ContextWindow/2)
		// Only immutable launch/binding facts participate. A reconnect or
		// periodic ping cannot change a workspace's binding.
		raw, _ := json.Marshal(struct {
			Deployment uint
			ModelID    uint
			Model      string
			Revision   string
			Instance   string
			Container  string
			Image      string
			Path       string
			Args       []string
		}{dep.ID, model.ID, dep.ServedName, model.Revision, inst.UUID, inst.ContainerID, inst.ImageDigestID, desired.ModelPath, desired.Argv})
		result.InstanceEpoch = strings.TrimPrefix(string(extapi.DigestOf(raw)), "sha256:")
		if inst.State != proto.InstRunning || inst.APIPort <= 0 || planning.InstanceAsleep(inst) {
			result.UnavailableReason = "instance_unavailable"
		} else {
			result.Ready = true
		}
	}
	return result
}

func plugLaunchArg(argv []string, names ...string) string {
	var value string
	for i, arg := range argv {
		name, inline, hasValue := strings.Cut(arg, "=")
		for _, key := range names {
			if name != key {
				continue
			}
			switch {
			case hasValue:
				value = inline
			case i+1 < len(argv):
				value = argv[i+1]
			default:
				value = ""
			}
		}
	}
	return value
}

type pluginModelRows interface {
	GetDeployment(uint) (*store.Deployment, error)
	GetModel(uint) (*store.Model, error)
	InstancesForDeployment(uint) ([]store.Instance, error)
	NodeByID(uint) (*store.Node, error)
}

// PluginModelCatalog reads the instances of a deployment already selected
// by the caller. Network authorization stays with the plugin host.
type PluginModelCatalog struct {
	Store  pluginModelRows
	Online func(string) bool
}

func (c PluginModelCatalog) Deployment(id uint) []extapi.HostModel {
	dep, err := c.Store.GetDeployment(id)
	if err != nil {
		return nil
	}
	model, err := c.Store.GetModel(dep.ModelID)
	if err != nil {
		return nil
	}
	instances, err := c.Store.InstancesForDeployment(id)
	if err != nil {
		return nil
	}
	slices.SortFunc(instances, func(a, b store.Instance) int { return strings.Compare(a.UUID, b.UUID) })
	nodes := make(map[uint]*store.Node)
	out := make([]extapi.HostModel, 0, len(instances))
	for _, inst := range instances {
		binding := PluginModel(dep, model, &inst)
		node, seen := nodes[inst.NodeID]
		if !seen {
			node, _ = c.Store.NodeByID(inst.NodeID)
			nodes[inst.NodeID] = node
		}
		if node != nil {
			binding.Placements = pluginModelPlacements(node, inst)
		}
		if binding.Ready && (node == nil || !c.Online(node.UUID)) {
			binding.Ready = false
			binding.UnavailableReason = "instance_offline"
		}
		out = append(out, binding)
	}
	return out
}

func pluginModelPlacements(node *store.Node, inst store.Instance) []extapi.HostModelPlacement {
	var ids []string
	var indexes []int
	_ = json.Unmarshal([]byte(inst.GPUIdents), &ids)
	_ = json.Unmarshal([]byte(inst.GPUIndexes), &indexes)
	out := make([]extapi.HostModelPlacement, 0, len(indexes))
	for i, index := range indexes {
		placement := extapi.HostModelPlacement{NodeID: node.UUID, NodeName: node.DisplayName(), Rank: inst.NodeRank}
		if i < len(ids) {
			placement.GPUID = ids[i]
		}
		for _, gpu := range node.GPUs {
			match := placement.GPUID != "" && (gpu.Ident == placement.GPUID || gpu.UUID == placement.GPUID)
			if match || placement.GPUID == "" && gpu.Index == index {
				placement.GPUName = gpu.Name
				if gpu.UUID != "" {
					placement.GPUID = gpu.UUID
				}
				break
			}
		}
		out = append(out, placement)
	}
	return out
}
