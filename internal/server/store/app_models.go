package store

import (
	"errors"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Models as apps see them (ADR 0152): a job's model parameter names a
// platform model whose files a node reads, located as a deployment locates
// them (ModelSourceOn: the node's local storages, the shared storages it
// mounts, an nfs_cache's node cache); and an app registers directories of
// its data as models of its own, recorded with the instance and run that
// registered them.

func appModelOf(m Model) approw.Model {
	return approw.Model{ID: m.ID, Name: m.DisplayName(), SourceID: m.SourceID, AppInstanceID: m.AppInstanceID,
		AppJobRunID: m.AppJobRunID, CreatedAt: m.CreatedAt.UTC()}
}

// AppModelByID is one model, or ErrNotFound.
func (s *Store) AppModelByID(id uint) (approw.Model, error) {
	var m Model
	if err := s.reader().Select("ID", "Name", "SourceID", "AppInstanceID", "AppJobRunID", "CreatedAt").First(&m, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Model{}, errAppRowNotFound
		}
		return approw.Model{}, err
	}
	return appModelOf(m), nil
}

// AppModelOn says whether model id's files are readable on node nodeID as
// they are: ready in a storage the node reads (no download, copy or cache
// fill is started: a job run never fetches a model), and at which host
// path and revision.
func (s *Store) AppModelOn(id, nodeID uint) (approw.ModelPresence, error) {
	m, err := s.AppModelByID(id)
	if err != nil {
		return approw.ModelPresence{}, err
	}
	node, err := s.NodeByID(nodeID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return approw.ModelPresence{}, errAppRowNotFound
		}
		return approw.ModelPresence{}, err
	}
	src, err := s.ModelSourceOn(id, node, SourceRules{})
	if err != nil {
		return approw.ModelPresence{}, err
	}
	out := approw.ModelPresence{ModelID: id, Name: m.Name}
	loc := src.Location
	if src.Action != SourceReady || !loc.Ready || strings.TrimSpace(loc.HostPath) == "" {
		out.Reason = src.Reason
		if out.Reason == "" {
			out.Reason = loc.Reason
		}
		return out, nil
	}
	out.Ready, out.HostPath = true, loc.HostPath
	if loc.File != nil {
		out.Revision = loc.File.Revision
	}
	return out, nil
}

// AppModels are the models with files ready somewhere (present or
// registered), by name, at most limit: what a job's model parameter may
// pick. One read of the model files' state index, then the models by ID.
func (s *Store) AppModels(limit int) ([]approw.Model, error) {
	var ids []uint
	if err := s.reader().Model(&ModelFile{}).Distinct("model_id").
		Where("state IN ?", []string{proto.MFPresent, proto.MFRegistered}).Pluck("model_id", &ids).Error; err != nil {
		return nil, err
	}
	out := []approw.Model{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []Model
	if err := s.reader().Select("ID", "Name", "SourceID", "AppInstanceID", "AppJobRunID", "CreatedAt").
		Where("id IN ?", ids).Order("name, id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, m := range rows {
		out = append(out, appModelOf(m))
	}
	return out, nil
}

// AppInstanceModels are the models an instance registered, newest first:
// one walk of idx_models_app_instance_id.
func (s *Store) AppInstanceModels(instanceID string) ([]approw.Model, error) {
	var rows []Model
	if err := s.reader().Select("ID", "Name", "SourceID", "AppInstanceID", "AppJobRunID", "CreatedAt").
		Where("app_instance_id = ?", instanceID).Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]approw.Model, 0, len(rows))
	for _, m := range rows {
		out = append(out, appModelOf(m))
	}
	return out, nil
}

// SetModelAppOrigin records that instance instanceID (in run runID, ""
// for none) registered model id.
func (s *Store) SetModelAppOrigin(id uint, instanceID, runID string) error {
	res := s.db.Model(&Model{}).Where("id = ?", id).Updates(map[string]any{"app_instance_id": instanceID, "app_job_run_id": runID, "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errAppRowNotFound
	}
	s.Bus.PublishChange("model", uintKey(id), "app_origin")
	return nil
}

// DeleteAppModel deletes model id when instance instanceID registered it
// and no deployment names it (an *approw.ModelInUseError); a model of
// anyone else is ErrNotFound. The model's files stay where the app wrote
// them.
func (s *Store) DeleteAppModel(id uint, instanceID string) error {
	m, err := s.AppModelByID(id)
	if err != nil {
		return err
	}
	if m.AppInstanceID == "" || m.AppInstanceID != instanceID {
		return errAppRowNotFound
	}
	// The platform deletes it for the app: no tenant's deployment goes with
	// it (withIdleDeployments is false), so the deleter only names who asks.
	_, err = s.DeleteModel(id, false, PlatformProcess)
	var refused *InUseError
	if errors.As(err, &refused) && refused.Code == messages.ErrorModelInUse {
		n := 0
		for _, group := range refused.Referrers {
			n += group.Count
		}
		return &approw.ModelInUseError{Deployments: n}
	}
	return err
}

// AppStorageRootOn is where storage storageID is on node nodeID, as the
// node reported it (a shared storage's mount point, a local storage's
// directory), else as the storage's effective configuration for the node
// says; "" when neither knows.
func (s *Store) AppStorageRootOn(storageID, nodeID uint) (string, error) {
	state, err := s.StorageNodeStateFor(storageID, nodeID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	if state != nil && strings.TrimSpace(state.Path) != "" {
		return state.Path, nil
	}
	storage, err := s.StorageByID(storageID)
	if err != nil {
		return "", err
	}
	node, err := s.NodeByID(nodeID)
	if err != nil {
		return "", err
	}
	eff, applies, err := s.EffectiveStorageForNode(storage, node)
	if err != nil || !applies {
		return "", err
	}
	return eff.Path, nil
}

// AppJobRunGroupStart is the first run of a run group of an instance: who
// created it and how, and when (found false for a group with no run). One
// read of idx_app_job_runs_group.
func (s *Store) AppJobRunGroupStart(instanceID, group string) (createdBy uint, via string, at time.Time, found bool, err error) {
	var row AppJobRun
	err = s.reader().Select("ID", "CreatedBy", "CreatedVia", "CreatedAt").
		Where("instance_id = ? AND group_name = ?", instanceID, group).Order("created_at, id").Limit(1).Find(&row).Error
	if err != nil || row.ID == "" {
		return 0, "", time.Time{}, false, err
	}
	return row.CreatedBy, row.CreatedVia, row.CreatedAt.UTC(), true, nil
}
