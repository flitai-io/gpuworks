package apps

import (
	"errors"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Models as a job's input (ADR 0149): a parameter of type model names a
// platform model; every rank's node must read its files as they are (a
// local storage of the node, a shared storage it mounts, its nfs_cache
// copy: the model store's own location rule). A job run never downloads or
// copies a model: the administrator puts it there first. The node binds
// the directory read-only at appspec.ModelMountPath and the run records
// which model, where and of which revision.

// MaxJobModelOptions bounds the models a form offers for a model parameter.
const MaxJobModelOptions = 200

// jobNodeModel: the node cannot read a model the run names.
const jobNodeModel = "model"

// runModels resolves the models a run's model parameters name on every
// rank's node, in rank order. A model that does not exist is
// APP_JOB_MODEL_NOT_FOUND; one a node cannot read now is
// APP_JOB_MODEL_NOT_PRESENT with the store's reason.
func (s *Service) runModels(js JobStore, svc *appspec.Service, params []approw.JobParam, nodes []approw.Node) ([][]approw.JobModel, error) {
	out := make([][]approw.JobModel, len(nodes))
	given := map[string]string{}
	for _, p := range params {
		given[p.Name] = p.Value
	}
	for _, mp := range svc.Job.ModelParams() {
		value := given[mp.Name]
		if value == "" {
			continue
		}
		id, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return nil, modelNotFound(mp.Name, value)
		}
		for rank, node := range nodes {
			presence, err := js.AppModelOn(uint(id), node.ID)
			if errors.Is(err, approw.ErrNotFound) {
				return nil, modelNotFound(mp.Name, value)
			}
			if err != nil {
				return nil, err
			}
			if !presence.Ready {
				return nil, messages.NewProductError(messages.ErrorAppJobModelNotPresent,
					"node "+node.Name+" cannot read model "+presence.Name+" of parameter "+mp.Name+" ("+presence.Reason+")",
					map[string]any{"param": mp.Name, "model": presence.Name, "node": node.Name, "reason": presence.Reason})
			}
			out[rank] = append(out[rank], approw.JobModel{Param: mp.Name, ModelID: uint(id), Name: presence.Name,
				HostPath: presence.HostPath, Revision: presence.Revision})
		}
	}
	return out, nil
}

func modelNotFound(param, value string) error {
	return messages.NewProductError(messages.ErrorAppJobModelNotFound, "parameter "+param+" names no model "+value,
		map[string]any{"param": param, "model": value})
}

// modelOptions are a job's model parameters for the form, each with the
// models that have files ready somewhere.
func modelOptions(js JobStore, svc *appspec.Service) ([]dto.AppJobModelParam, error) {
	params := svc.Job.ModelParams()
	out := make([]dto.AppJobModelParam, 0, len(params))
	if len(params) == 0 {
		return out, nil
	}
	models, err := js.AppModels(MaxJobModelOptions)
	if err != nil {
		return nil, err
	}
	refs := make([]dto.AppJobModelRef, 0, len(models))
	for _, m := range models {
		refs = append(refs, dto.AppJobModelRef{ID: m.ID, Name: m.Name, SourceID: m.SourceID})
	}
	for _, p := range params {
		out = append(out, dto.AppJobModelParam{Param: p.Name, Required: p.Required, Title: text(p.Title), Models: refs})
	}
	return out, nil
}

// ChosenModels reads a job options query's model=PARAM:ID values (each a
// model parameter of the job and a model ID), or why one is not.
func ChosenModels(values []string) (map[string]uint, error) {
	out := map[string]uint{}
	for _, raw := range values {
		for _, v := range strings.Split(raw, ",") {
			param, id, ok := strings.Cut(strings.TrimSpace(v), ":")
			n, err := strconv.ParseUint(id, 10, 32)
			if !ok || param == "" || err != nil || n == 0 {
				return nil, messages.NewProductError(messages.ErrorFieldInvalid, "model must be PARAM:ID",
					map[string]any{"field": "model", "detail": "must be PARAM:ID"})
			}
			out[param] = uint(n)
		}
	}
	return out, nil
}

// missingModels are the parameters whose chosen model node cannot read.
func missingModels(js JobStore, svc *appspec.Service, chosen map[string]uint, node approw.Node) ([]string, error) {
	out := []string{}
	for _, mp := range svc.Job.ModelParams() {
		id, ok := chosen[mp.Name]
		if !ok {
			continue
		}
		presence, err := js.AppModelOn(id, node.ID)
		if err != nil && !errors.Is(err, approw.ErrNotFound) {
			return nil, err
		}
		if !presence.Ready {
			out = append(out, mp.Name)
		}
	}
	return out, nil
}

// modelMounts are the binds and the values a rank's models give its body:
// each model's directory read-only at its parameter's mount path, and the
// parameter's derived variables.
func modelMounts(svc *appspec.Service, rank approw.JobRank) ([]proto.AppJobModelMount, map[string]appspec.ModelValue) {
	values := map[string]appspec.ModelValue{}
	var mounts []proto.AppJobModelMount
	for _, m := range rank.Models {
		target := appspec.ModelMountPath(m.Param)
		mounts = append(mounts, proto.AppJobModelMount{Param: m.Param, HostPath: m.HostPath, Target: target})
		values[m.Param] = appspec.ModelValue{Path: target, Name: m.Name}
	}
	for _, mp := range svc.Job.ModelParams() {
		if _, ok := values[mp.Name]; !ok {
			values[mp.Name] = appspec.ModelValue{}
		}
	}
	return mounts, values
}

// runModelsDTO are a run's models on the wire, rank 0's (every rank names
// the same models).
func runModelsDTO(run approw.JobRun) []dto.AppJobRunModel {
	out := []dto.AppJobRunModel{}
	if len(run.Ranks) == 0 {
		return out
	}
	for _, m := range run.Ranks[0].Models {
		out = append(out, dto.AppJobRunModel{Param: m.Param, ID: m.ModelID, Name: m.Name})
	}
	return out
}
