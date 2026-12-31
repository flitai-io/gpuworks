package store

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/nodelabel"
)

// The tenant handle on deployments and instances (ADR 0099 decisions 3 and
// 6): creating a deployment, the reads that answer a signed-in caller with
// a whole table of its tenant (the deployment and instance lists, the
// playground's models), and the API's reads of the one deployment or
// instance a request names, with its node requirements and schedule. Every
// statement carries the tenant, reads by id and uuid included, so a row of
// another tenant reads as missing. The platform's
// own flows (scheduling, the controller, the gateway's route table) read
// every tenant through the cross-tenant handle instead.

// tenantDeployments is db limited to the deployments of tenant.
func tenantDeployments(db *gorm.DB, tenant TenantID) *gorm.DB {
	return db.Model(&Deployment{}).Where("tenant_id = ?", tenant)
}

// tenantInstances is db limited to the instances of tenant.
func tenantInstances(db *gorm.DB, tenant TenantID) *gorm.DB {
	return db.Model(&Instance{}).Where("tenant_id = ?", tenant)
}

// tenantDeletedDeployments is db limited to the deleted deployments of
// tenant.
func tenantDeletedDeployments(db *gorm.DB, tenant TenantID) *gorm.DB {
	return db.Model(&DeletedDeployment{}).Where("tenant_id = ?", tenant)
}

func (t *TenantStore) deployments(db *gorm.DB) *gorm.DB { return tenantDeployments(db, t.id) }
func (t *TenantStore) instances(db *gorm.DB) *gorm.DB   { return tenantInstances(db, t.id) }
func (t *TenantStore) deletedDeployments(db *gorm.DB) *gorm.DB {
	return tenantDeletedDeployments(db, t.id)
}

// ListDeployments is the tenant's deployments, newest first, by the
// per-tenant index (idx_deployments_tenant) with no sort.
func (t *TenantStore) ListDeployments() ([]Deployment, error) {
	var ds []Deployment
	err := t.deployments(t.reader()).Order("id desc").Find(&ds).Error
	return ds, err
}

// Deployment is the tenant's deployment id; ErrNotFound when there is none,
// or it is another tenant's.
func (t *TenantStore) Deployment(id uint) (*Deployment, error) {
	return t.DeploymentContext(context.Background(), id)
}

// DeploymentContext is Deployment bounded by ctx.
func (t *TenantStore) DeploymentContext(ctx context.Context, id uint) (*Deployment, error) {
	var d Deployment
	if err := t.deployments(t.reader().WithContext(ctx)).Where("id = ?", id).First(&d).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

// DeploymentsByServedName is the tenant's active deployments of served
// name, newest first (Store.DeploymentsByServedName).
func (t *TenantStore) DeploymentsByServedName(name string) ([]Deployment, error) {
	var deployments []Deployment
	err := t.deployments(t.reader()).Where("served_name = ? AND desired_state = ?", name, DeployActive).Order("id desc").Find(&deployments).Error
	return deployments, err
}

// DeploymentsServingName are the tenant's deployments of a served name that
// a batch may be sent to, newest first: the active ones and the stopped ones,
// which serve again once started. A deployment being deleted is neither, and
// another tenant's are not the tenant's (ADR 0099 decision 4).
func (t *TenantStore) DeploymentsServingName(name string) ([]Deployment, error) {
	var deployments []Deployment
	err := t.deployments(t.reader()).Where("served_name = ? AND desired_state IN ?", name, []DeploymentState{DeployActive, DeployStopped}).Order("id desc").Find(&deployments).Error
	return deployments, err
}

// ListInstances is the tenant's instances, newest first, in the order
// InstancesForDeployment and InstancesForDeployments share.
func (t *TenantStore) ListInstances() ([]Instance, error) {
	var is []Instance
	err := t.instances(t.reader()).Order("id desc").Find(&is).Error
	return is, err
}

// InstancesForDeployment is the instances of the tenant's deployment
// depID, newest first; none for another tenant's.
func (t *TenantStore) InstancesForDeployment(depID uint) ([]Instance, error) {
	return t.InstancesForDeploymentContext(context.Background(), depID)
}

// InstancesForDeploymentContext is InstancesForDeployment bounded by ctx.
func (t *TenantStore) InstancesForDeploymentContext(ctx context.Context, depID uint) ([]Instance, error) {
	var is []Instance
	err := t.instances(t.reader().WithContext(ctx)).Where("deployment_id = ?", depID).Order("id desc").Find(&is).Error
	return is, err
}

// InstancesForDeployments is the instances of the tenant's deployments ids,
// newest first.
func (t *TenantStore) InstancesForDeployments(ids []uint) ([]Instance, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var is []Instance
	err := t.instances(t.reader()).Where("deployment_id IN ?", ids).Order("id desc").Find(&is).Error
	return is, err
}

// InstanceMemoryLimits is InstanceMemoryLimits for the tenant's instances
// only: an instance of another tenant, or on no record, is absent.
func (t *TenantStore) InstanceMemoryLimits(uuids []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(uuids) == 0 {
		return out, nil
	}
	var rows []struct {
		UUID string
		Spec string
	}
	if err := t.instances(t.reader()).Model(&Instance{}).Select("uuid, spec").Where("uuid IN ?", uuids).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		if limit := launchMemoryLimit(row.Spec); limit > 0 {
			out[row.UUID] = limit
		}
	}
	return out, nil
}

// InstanceByUUID is the tenant's instance uuid; ErrNotFound when there is
// none, or it is another tenant's.
func (t *TenantStore) InstanceByUUID(uuid string) (*Instance, error) {
	return t.InstanceByUUIDContext(context.Background(), uuid)
}

// InstanceByUUIDContext is InstanceByUUID bounded by ctx.
func (t *TenantStore) InstanceByUUIDContext(ctx context.Context, uuid string) (*Instance, error) {
	var i Instance
	err := t.instances(t.reader().WithContext(ctx)).Where("uuid = ?", uuid).First(&i).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &i, err
}

// requirementsOf is db on the node requirements of deployment depID, one
// the handle read in its tenant: the dynamic check reads the deployment
// again and refuses one of another tenant (ADR 0099 decision 2). The
// primary key (deployment_id, key, value) serves it in key order.
func requirementsOf(db *gorm.DB, depID uint) *gorm.DB {
	return db.Model(&DeploymentNodeRequirement{}).Where("deployment_id = ?", depID)
}

// schedulesOf is db on the schedule of deployment depID, one the handle
// read in its tenant, as requirementsOf; the deployment_id index serves it
// in id order.
func schedulesOf(db *gorm.DB, depID uint) *gorm.DB {
	return db.Model(&LifecycleSchedule{}).Where("deployment_id = ?", depID)
}

// DeploymentRequirements is the node requirements of the tenant's
// deployment id as stored (Store.DeploymentRequirements); none for another
// tenant's, as for a missing one.
func (t *TenantStore) DeploymentRequirements(id uint) (nodelabel.Requirements, error) {
	if _, err := t.Deployment(id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var rows []DeploymentNodeRequirement
	if err := requirementsOf(t.reader(), id).Order("key, value").Find(&rows).Error; err != nil {
		return nil, err
	}
	var out nodelabel.Requirements
	for _, row := range rows {
		if out == nil {
			out = nodelabel.Requirements{}
		}
		out[row.Key] = append(out[row.Key], row.Value)
	}
	return out, nil
}

// LifecycleSchedules is the schedule of the tenant's deployment
// deploymentID in creation order; none for another tenant's.
func (t *TenantStore) LifecycleSchedules(deploymentID uint) ([]LifecycleSchedule, error) {
	if _, err := t.Deployment(deploymentID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var out []LifecycleSchedule
	err := schedulesOf(t.reader(), deploymentID).Order("id").Find(&out).Error
	return out, err
}

// LifecycleSchedule is one order of the schedule of the tenant's deployment
// deploymentID; ErrNotFound when there is none, or the deployment is
// another tenant's.
func (t *TenantStore) LifecycleSchedule(deploymentID, id uint) (*LifecycleSchedule, error) {
	if _, err := t.Deployment(deploymentID); err != nil {
		return nil, err
	}
	var sc LifecycleSchedule
	err := schedulesOf(t.reader(), deploymentID).Where("id = ?", id).First(&sc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &sc, err
}

// CreateDeploymentWithRequirements creates d in the tenant, with its node
// requirements, in one transaction, so no reader ever sees the deployment
// without the requirements that bound where it may run. The requirements
// are validated and normalized here (nodelabel.NormalizeRequirements); rules
// that need more than the requirements themselves are the caller's.
//
// d.OwnerAccountID is the account that asks for it (ADR 0099 decision 3);
// the deployment package's create and clone use cases are the only callers
// (budget store_deployment_inserts_outside_use_cases).
func (t *TenantStore) CreateDeploymentWithRequirements(a Audit, d *Deployment, reqs nodelabel.Requirements) (*Deployment, error) {
	return t.createDeployment(a, d, reqs, nil)
}

// CreateDeploymentFromTemplate checks a freshly resolved spec before
// inserting the deployment that pins it. Unregistered template models, weight
// and metadata backfills, and template inference contract initialization all
// happen in the same transaction as the deployment and its audit events
// (ADR 0104 decision 2). Cloning a deployment instead copies its frozen
// snapshot through CreateDeploymentWithRequirements.
func (t *TenantStore) CreateDeploymentFromTemplate(a Audit, d *Deployment, reqs nodelabel.Requirements, spec TemplateDeploymentSpec) (*Deployment, error) {
	return t.createDeployment(a, d, reqs, &templateInferenceConfig{spec: spec})
}

func (t *TenantStore) createDeployment(a Audit, d *Deployment, reqs nodelabel.Requirements, config *templateInferenceConfig) (*Deployment, error) {
	var review *ReviewedLaunch
	if config != nil {
		review = config.review
	}
	normalized, err := nodelabel.NormalizeRequirements(reqs)
	if err != nil {
		return nil, err
	}
	d.TenantID = t.id
	if d.State == "" {
		d.State = DeployActive
	}
	if d.PlacementStrategy == "" {
		d.PlacementStrategy = PlacementSpread
	}
	var cached *Deployment
	// Hold each inspected source through commit (or rollback). An eviction
	// must see either the reservation or the committed links.
	var releases []func()
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	err = t.s.auditedTx(context.Background(), a, txOn(t.s.db), func(tx *gorm.DB, rec *auditTx) error {
		// A disabled tenant makes no new deployment (ADR 0100 decision 5),
		// read in the write's transaction.
		if err := tenantRefusalTx(tx, t.id); err != nil {
			return err
		}
		if review != nil {
			var err error
			cached, err = t.deploymentResult(tx, review.DeploymentAttempt)
			if err != nil {
				return err
			}
			if cached != nil {
				rec.unchanged()
				return nil
			}
		}
		if err := t.servedNameFree(t.mark(tx), d.ServedName); err != nil {
			return err
		}
		if err := t.deploymentRoom(t.mark(tx)); err != nil {
			return err
		}
		if config != nil && d.TemplateID != 0 {
			var count int64
			err := tx.Model(&InferenceSpecRow{}).
				Joins("JOIN inference_models ON inference_models.id = inference_specs.model_id").
				Where("inference_specs.model_id = ? AND inference_specs.source = ? AND inference_specs.name = ?", d.TemplateID, d.TemplateSpecSource, d.TemplateSpecName).
				Count(&count).Error
			if err != nil {
				return err
			}
			if count == 0 {
				return ErrDeploymentTemplateSelectionGone
			}
		}
		var registered []AuditObject
		if config != nil {
			var err error
			if plan := config.spec.LocalRanks; plan != nil {
				for i := range plan.Files {
					release, err := t.s.modelFiles.acquire(modelFileRef(&plan.Files[i]), false)
					if err != nil {
						return err
					}
					releases = append(releases, release)
				}
			}
			if registered, err = registerTemplateModelsTx(tx, d, &config.spec); err != nil {
				return err
			}
		}
		if err := t.mark(tx).Create(d).Error; err != nil {
			return err
		}
		rows := requirementRows(d.ID, normalized)
		if len(rows) > 0 {
			if err := t.mark(tx).Create(&rows).Error; err != nil {
				return err
			}
		}
		if review != nil {
			if err := t.freezeLaunch(tx, d, review); err != nil {
				return err
			}
		}
		var modelChanged bool
		var configModelID uint
		if config != nil {
			configModelID = config.spec.ModelID
			if configModelID == 0 && (config.spec.Operations != "" || config.spec.InputModalities != "") {
				configModelID = d.ModelID
			}
			if configModelID != 0 {
				var err error
				modelChanged, err = updateModelInferenceConfig(tx, configModelID, config.spec.Operations, config.spec.InputModalities, true)
				if err != nil {
					return err
				}
			}
		}
		rec.afterCommit(func() {
			if modelChanged {
				t.s.Bus.PublishChange("model", uintKey(configModelID), "inference_config")
			}
			t.s.publishOwned(t.id, "deployment", uintKey(d.ID), "created")
		})
		objs := make([]AuditObject, 0, 1+len(registered))
		objs = append(objs, DeploymentAuditObject(d))
		objs = append(objs, registered...)
		return rec.ok(objs...)
	})
	if err != nil {
		return nil, err
	}
	if cached != nil {
		return cached, nil
	}
	return d, nil
}

// registerTemplateModelsTx registers any unregistered template models and
// applies catalog weight/metadata backfills inside the deployment create
// transaction, returning a RegisteredModelAuditObject for each newly inserted
// model row (ADR 0104 decision 2).
func registerTemplateModelsTx(tx *gorm.DB, d *Deployment, spec *TemplateDeploymentSpec) ([]AuditObject, error) {
	var registered []AuditObject
	inserted := map[uint]bool{}
	registerOne := func(m *Model) error {
		if m == nil || m.ID != 0 {
			return nil
		}
		candidate := *m
		got, created, err := insertModelTx(tx, &candidate)
		if err != nil {
			return err
		}
		// Another create may have registered a rank since inspection. Do
		// not replace the inspected size with a different winning row.
		if !created && m.Source == "local" && m.ArtifactSubfolder != "" {
			owner, err := localRankRootID(tx, got.ID)
			if err != nil {
				return err
			}
			if spec.LocalRanks == nil {
				if owner != 0 {
					return ErrStateChanged
				}
			} else if owner == 0 {
				// Only a visible, independent registration may be named.
				return errors.Join(ErrStateChanged, &ModelRegisteredError{Model: got})
			} else if got.WeightBytes != m.WeightBytes {
				return ErrStateChanged
			}
		}
		*m = *got
		if created {
			inserted[got.ID] = true
			registered = append(registered, RegisteredModelAuditObject(got))
		}
		return nil
	}
	if spec.PrimaryModel != nil {
		if err := registerOne(spec.PrimaryModel); err != nil {
			return nil, err
		}
		d.ModelID = spec.PrimaryModel.ID
		if spec.BackfillMeta != "" {
			if err := tx.Model(&Model{}).Where("id = ? AND trim(meta) = ''", spec.PrimaryModel.ID).Update("meta", spec.BackfillMeta).Error; err != nil {
				return nil, err
			}
			if spec.PrimaryModel.Meta == "" {
				spec.PrimaryModel.Meta = spec.BackfillMeta
			}
		}
		if spec.BackfillWeightBytes > 0 {
			if err := tx.Model(&Model{}).Where("id = ? AND weight_bytes <= 0", spec.PrimaryModel.ID).Update("weight_bytes", spec.BackfillWeightBytes).Error; err != nil {
				return nil, err
			}
			if spec.PrimaryModel.WeightBytes <= 0 {
				spec.PrimaryModel.WeightBytes = spec.BackfillWeightBytes
			}
		}
	}
	for _, extra := range spec.ExtraModels {
		if err := registerOne(extra); err != nil {
			return nil, err
		}
	}
	if spec.LocalRanks != nil {
		if spec.BindSnapshot == nil {
			return nil, ErrStateChanged
		}
		for _, m := range spec.LocalRanks.Models {
			if err := registerOne(m); err != nil {
				return nil, err
			}
		}
		if err := bindLocalRanksTx(tx, spec.LocalRanks, spec.PrimaryModel, inserted); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrStateChanged
			}
			return nil, err
		}
	}
	if spec.BindSnapshot != nil {
		snap, err := spec.BindSnapshot()
		if err != nil {
			return nil, err
		}
		if plan := spec.LocalRanks; plan != nil && !plan.matchesSnapshot(snap) {
			return nil, ErrStateChanged
		}
		d.CatalogSelectionSnapshot = snap
	}
	return registered, nil
}

// servedNameFree reports whether no deployment of the tenant holds name
// (ADR 0099 decision 3): the gateway routes a key's requests among its
// tenant's deployments only, so another tenant's deployment neither holds a
// name here nor is named in the refusal. A stopped deployment keeps its
// name, since starting it again routes it under that name; one being
// deleted gives its name up, so a deployment can be recreated under the
// name of the one it replaces. idx_deployments_tenant_served_name serves
// the read.
func (t *TenantStore) servedNameFree(db *gorm.DB, name string) error {
	if name == "" {
		return nil
	}
	var holder Deployment
	err := t.deployments(db).Select("id", "name").Where("served_name = ? AND desired_state <> ?", name, string(DeployDeleting)).Order("id").Limit(1).Find(&holder).Error
	if err != nil {
		return err
	}
	if holder.ID != 0 {
		return &ServedNameInUseError{ServedName: name, HolderID: holder.ID, HolderName: holder.Name}
	}
	return nil
}
