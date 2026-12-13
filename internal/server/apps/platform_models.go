package apps

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Models out of an app (ADR 0152): an instance whose service declares
// x-gpuworks.platform: [models], and was granted it, registers a directory
// of its data as a platform model through the platform API. Registration
// is the console's "register a local path": the node reads the directory
// as one complete model (refusing a link that leads out of the data
// directory), and the model row is the same kind, on the storage the app's
// data lives on. The model records which instance (and run) registered it;
// it is deployed like any other, and the instance may delete only its own,
// while no deployment names it.

// ModelRegistrar registers a directory of a node as a local model, the way
// the console's register-path route does (package api implements it).
type ModelRegistrar interface {
	RegisterAppModel(ctx context.Context, r ModelRegistration) (uint, error)
}

// ModelRegistration is one directory to register: on node NodeUUID, at
// HostPath, which must stay inside Within (a host directory: the data
// directory it was named in, symbolic links resolved on the node); in
// storage StorageID, whose row names the node (Shared false) or is the
// storage's one row with the storage-relative path RelPath (Shared true).
// Name, SourceID and Description describe the model.
type ModelRegistration struct {
	NodeUUID    string
	HostPath    string
	Within      string
	StorageID   uint
	Shared      bool
	RelPath     string
	Name        string
	SourceID    string
	Description string
}

// ModelRejectedError is a directory the node refused as a model (Reason:
// outside, invalid, unavailable), with the node's words.
type ModelRejectedError struct {
	Reason string
	Detail string
}

func (e *ModelRejectedError) Error() string { return "the directory is not a model: " + e.Detail }

// SetModels sets the registrar of models out of apps; until it is set they
// cannot register any.
func (s *Service) SetModels(r ModelRegistrar) { s.models = r }

// Bounds of a model an app registers.
const (
	appModelNameMax        = 255
	appModelDescriptionMax = 512
)

func modelSourceInvalid(p, reason string) error {
	return messages.NewProductError(messages.ErrorAppModelSourceInvalid, "source path "+p+" is not a directory of the instance's data ("+reason+")",
		map[string]any{"path": p, "reason": reason})
}

// PlatformRegisterModel registers req's directory of instanceID's data as
// a platform model, recorded as the instance's (and its run's).
func (s *Service) PlatformRegisterModel(ctx context.Context, instanceID string, req dto.AppPlatformModelRequest) (dto.AppPlatformModel, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > appModelNameMax || !utf8.ValidString(name) {
		return dto.AppPlatformModel{}, messages.NewProductError(messages.ErrorFieldInvalid, "name must be 1 to 255 bytes of text",
			map[string]any{"field": "name", "detail": "must be 1 to 255 bytes of text"})
	}
	if len(req.Description) > appModelDescriptionMax {
		return dto.AppPlatformModel{}, messages.NewProductError(messages.ErrorFieldInvalid, "description must be at most 512 bytes",
			map[string]any{"field": "description", "detail": "must be at most 512 bytes"})
	}
	src := strings.TrimSpace(req.SourcePath)
	clean := path.Clean(src)
	switch {
	case src == "" || clean == ".":
		return dto.AppPlatformModel{}, modelSourceInvalid(src, "empty")
	case path.IsAbs(src):
		return dto.AppPlatformModel{}, modelSourceInvalid(src, "absolute")
	case clean == ".." || strings.HasPrefix(clean, "../"):
		return dto.AppPlatformModel{}, modelSourceInvalid(src, "outside")
	}
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	if spec.Data == nil || inst.StorageID == 0 {
		return dto.AppPlatformModel{}, modelSourceInvalid(src, "no_data")
	}
	var base string
	switch req.Base {
	case "", "instance":
		base = InstanceDataRel(app.Name, inst.ID)
	case "app":
		base = AppDataRel(app.Name)
	default:
		return dto.AppPlatformModel{}, modelSourceInvalid(src, "base")
	}
	var run *approw.JobRun
	if req.JobRunID != "" {
		_, own, err := s.ownRun(inst.ID, req.JobRunID)
		if err != nil {
			return dto.AppPlatformModel{}, err
		}
		run = &own
	}
	storage, err := s.store.AppStorage(inst.StorageID)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	node, err := s.modelNode(inst, storage, run)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	root, err := js.AppStorageRootOn(storage.ID, node.ID)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	if root == "" {
		return dto.AppPlatformModel{}, modelSourceInvalid(src, "no_node")
	}
	if s.models == nil {
		return dto.AppPlatformModel{}, errors.New("registering models is not available on this server")
	}
	rel := path.Join(base, clean)
	reg := ModelRegistration{
		NodeUUID: node.UUID, HostPath: path.Join(root, rel), Within: path.Join(root, base), StorageID: storage.ID,
		Shared: proto.StorageShared(storage.Type), RelPath: rel, Name: name,
		// The instance's ID keeps one instance's models from taking
		// another's identity.
		SourceID: "app:" + inst.ID + "/" + name, Description: req.Description,
	}
	id, err := s.models.RegisterAppModel(ctx, reg)
	if err != nil {
		var rejected *ModelRejectedError
		if errors.As(err, &rejected) {
			return dto.AppPlatformModel{}, messages.NewProductError(messages.ErrorAppModelRejected, rejected.Detail,
				map[string]any{"path": src, "reason": rejected.Reason})
		}
		return dto.AppPlatformModel{}, err
	}
	runID := ""
	if run != nil {
		runID = run.ID
	}
	if err := js.SetModelAppOrigin(id, inst.ID, runID); err != nil {
		return dto.AppPlatformModel{}, err
	}
	m, err := js.AppModelByID(id)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	return platformModelDTO(m), nil
}

// modelNode is the node a registration asks: the instance's own for local
// data; for shared data the run's rank 0 node when it is online, else the
// instance's, else any online node that holds the storage.
func (s *Service) modelNode(inst approw.Instance, storage approw.Storage, run *approw.JobRun) (approw.Node, error) {
	var candidates []uint
	if run != nil && proto.StorageShared(storage.Type) {
		candidates = append(candidates, run.NodeID)
	}
	candidates = append(candidates, inst.NodeID)
	for _, id := range candidates {
		node, err := s.store.AppNodeByID(id)
		if err == nil && s.nodes.Online(node.UUID) {
			return node, nil
		}
	}
	if proto.StorageShared(storage.Type) {
		nodes, err := s.store.AppStorageNodes(storage.ID)
		if err != nil {
			return approw.Node{}, err
		}
		for _, node := range nodes {
			if s.nodes.Online(node.UUID) {
				return node, nil
			}
		}
	}
	return approw.Node{}, modelSourceInvalid("", "no_node")
}

// PlatformModels are the models instanceID registered, newest first.
func (s *Service) PlatformModels(ctx context.Context, instanceID string) ([]dto.AppPlatformModel, error) {
	js, err := s.jobStore()
	if err != nil {
		return nil, err
	}
	if _, err := s.instance(instanceID); err != nil {
		return nil, err
	}
	models, err := js.AppInstanceModels(instanceID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.AppPlatformModel, 0, len(models))
	for _, m := range models {
		out = append(out, platformModelDTO(m))
	}
	return out, nil
}

// PlatformModel is model id when instanceID registered it.
func (s *Service) PlatformModel(ctx context.Context, instanceID string, id uint) (dto.AppPlatformModel, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	m, err := js.AppModelByID(id)
	if errors.Is(err, approw.ErrNotFound) || (err == nil && m.AppInstanceID != inst.ID) {
		return dto.AppPlatformModel{}, messages.NewProductError(messages.ErrorAppModelNotFound,
			"instance "+inst.Name+" registered no model "+strconv.FormatUint(uint64(id), 10), map[string]any{"name": inst.Name, "id": id})
	}
	if err != nil {
		return dto.AppPlatformModel{}, err
	}
	return platformModelDTO(m), nil
}

// PlatformDeleteModel deletes model id when instanceID registered it and
// no deployment names it.
func (s *Service) PlatformDeleteModel(ctx context.Context, instanceID string, id uint) error {
	js, err := s.jobStore()
	if err != nil {
		return err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return err
	}
	err = js.DeleteAppModel(id, inst.ID)
	var inUse *approw.ModelInUseError
	switch {
	case errors.Is(err, approw.ErrNotFound):
		return messages.NewProductError(messages.ErrorAppModelNotFound, "instance "+inst.Name+" registered no model "+strconv.FormatUint(uint64(id), 10),
			map[string]any{"name": inst.Name, "id": id})
	case errors.As(err, &inUse):
		return messages.NewProductError(messages.ErrorAppModelInUse, "deployments name model "+strconv.FormatUint(uint64(id), 10),
			map[string]any{"id": id, "count": inUse.Deployments})
	}
	return err
}

func platformModelDTO(m approw.Model) dto.AppPlatformModel {
	return dto.AppPlatformModel{ID: m.ID, Name: m.Name, SourceID: m.SourceID, JobRunID: m.AppJobRunID, CreatedAt: m.CreatedAt,
		ConsolePath: menu.ModelPath(m.ID), DeployPath: menu.DeployModelPath(m.ID)}
}
