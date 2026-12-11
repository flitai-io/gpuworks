package store

import (
	"fmt"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The set deletions of the app platform's resources (ADR 0138 decision 1):
// installed apps, app repositories and app instances here, job runs and
// workspaces in app_job_run_delete.go. Each one reads its set and decides
// every item before it writes, deletes with one statement per table
// however many items there are, and returns what it deleted for its caller
// to announce once the transaction commits. App data is platform data: no
// tenant handle, except for the gateway keys an instance's deletion
// revokes, which are the default tenant's.

// deleteAppsTx removes the installed apps names of source with their kept
// versions, their capability grants and their storage mount grants. An app
// not installed is errAppRowNotFound, one of another source
// ErrAppSourceConflict, one with instances ErrAppInUse; those are kept. It
// returns the names it deleted and each refused name's outcome. What
// remembers a built-in app (app_builtins) stays: it is what keeps an
// uninstalled built-in app from being seeded again.
func deleteAppsTx(tx *gorm.DB, names []string, source string) ([]string, map[string]error, error) {
	names = uniqueStrings(names)
	found := map[string]InstalledApp{}
	if err := inChunks(names, func(chunk []string) error {
		var rows []InstalledApp
		if err := tx.Where("name IN ?", chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			found[r.Name] = r
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	present := make([]string, 0, len(found))
	for _, name := range names {
		if _, ok := found[name]; ok {
			present = append(present, name)
		}
	}
	used := map[string]bool{}
	if err := inChunks(present, func(chunk []string) error {
		var apps []string
		if err := tx.Model(&AppInstance{}).Distinct("app").Where("app IN ?", chunk).Pluck("app", &apps).Error; err != nil {
			return err
		}
		for _, a := range apps {
			used[a] = true
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	outcomes := map[string]error{}
	var doomed []string
	for _, name := range names {
		row, ok := found[name]
		switch {
		case !ok:
			outcomes[name] = errAppRowNotFound
		case row.Source != source:
			outcomes[name] = ErrAppSourceConflict
		case used[name]:
			outcomes[name] = ErrAppInUse
		default:
			doomed = append(doomed, name)
		}
	}
	if len(doomed) == 0 {
		return nil, outcomes, nil
	}
	if err := inChunks(doomed, func(chunk []string) error {
		for _, model := range []any{&AppGrant{}, &AppStorageMountGrant{}, &AppVersion{}} {
			if err := tx.Where("app IN ?", chunk).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Where("name IN ?", chunk).Delete(&InstalledApp{}).Error
	}); err != nil {
		return nil, nil, err
	}
	return doomed, outcomes, nil
}

// DeleteApp removes an installed app of the given source with its kept
// versions and grants. An app with instances is kept (ErrAppInUse); one of
// another source is ErrAppSourceConflict; none is ErrNotFound.
func (s *Store) DeleteApp(name, source string) error {
	var deleted []string
	var outcomes map[string]error
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		deleted, outcomes, err = deleteAppsTx(tx, []string{name}, source)
		return err
	}); err != nil {
		return err
	}
	if err := outcomes[name]; err != nil {
		return err
	}
	for _, n := range deleted {
		s.publishApp(approw.CatalogKey(n), approw.ChangeRemoved)
	}
	return nil
}

// appRepositoryKey is the bus key of an app repository's change.
func appRepositoryKey(name string) string { return "repository:" + name }

// deleteAppRepositoriesTx removes the added repositories names; the
// official one, or a name no repository has, is errAppRowNotFound. Apps
// installed from one stay installed, their versions naming it. It returns
// the names it deleted and each other name's outcome.
func deleteAppRepositoriesTx(tx *gorm.DB, names []string) ([]string, map[string]error, error) {
	names = uniqueStrings(names)
	found := map[string]uint{}
	if err := inChunks(names, func(chunk []string) error {
		var rows []AppRepository
		if err := tx.Select("ID", "Name").Where("name IN ? AND kind = ?", chunk, approw.RepositoryKindExtra).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			found[r.Name] = r.ID
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	outcomes := map[string]error{}
	var doomed []string
	var ids []uint
	for _, name := range names {
		id, ok := found[name]
		if !ok {
			outcomes[name] = errAppRowNotFound
			continue
		}
		doomed = append(doomed, name)
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, outcomes, nil
	}
	if err := inChunks(ids, func(chunk []uint) error {
		return tx.Where("id IN ?", chunk).Delete(&AppRepository{}).Error
	}); err != nil {
		return nil, nil, err
	}
	return doomed, outcomes, nil
}

// DeleteAppRepository removes an added repository; the official one, or a
// name no repository has, is approw.ErrNotFound. Apps installed from it stay
// installed.
func (s *Store) DeleteAppRepository(name string) error {
	var deleted []string
	var outcomes map[string]error
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		deleted, outcomes, err = deleteAppRepositoriesTx(tx, []string{name})
		return err
	}); err != nil {
		return err
	}
	if err := outcomes[name]; err != nil {
		return err
	}
	for _, n := range deleted {
		s.publishApp(appRepositoryKey(n), approw.ChangeRemoved)
	}
	return nil
}

// appInstanceDeletion is what deleteAppInstancesTx deleted, for its caller
// to answer and announce once the transaction commits.
type appInstanceDeletion struct {
	// instances are the deleted rows, in the order asked.
	instances []AppInstance
	// runs are the deleted runs of each deleted instance, with the nodes of
	// their ranks (which remove the containers).
	runs map[string][]approw.PrunedJobRun
	// keyPrefixes are the prefixes of the gateway keys revoked.
	keyPrefixes []string
}

// deleteAppInstancesTx removes the app instances ids with their ended job
// runs (through deleteAppJobRunsTx) and revokes their gateway keys. An
// instance not there is errAppRowNotFound; one with workspaces is kept
// (APP_INSTANCE_HAS_WORKSPACES), and so is one with a run that has not
// ended (approw.ErrInstanceHasActiveRuns). The data directories on the
// storage, and the models and deployments an instance created, stay.
func deleteAppInstancesTx(tx *gorm.DB, ids []string, now time.Time) (appInstanceDeletion, map[string]error, error) {
	ids = uniqueStrings(ids)
	found := map[string]AppInstance{}
	if err := inChunks(ids, func(chunk []string) error {
		var rows []AppInstance
		if err := tx.Where("id IN ?", chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			found[r.ID] = r
		}
		return nil
	}); err != nil {
		return appInstanceDeletion{}, nil, err
	}
	present := make([]string, 0, len(found))
	for _, id := range ids {
		if _, ok := found[id]; ok {
			present = append(present, id)
		}
	}
	runsOf := map[string][]AppJobRun{}
	workspaces := map[string]int{}
	if err := inChunks(present, func(chunk []string) error {
		var runs []AppJobRun
		if err := tx.Select("ID", "InstanceID", "State").Where("instance_id IN ?", chunk).Find(&runs).Error; err != nil {
			return err
		}
		for _, r := range runs {
			runsOf[r.InstanceID] = append(runsOf[r.InstanceID], r)
		}
		var counts []struct {
			InstanceID string
			N          int
		}
		if err := tx.Model(&AppWorkspace{}).Select("instance_id, COUNT(*) AS n").Where("instance_id IN ?", chunk).Group("instance_id").Scan(&counts).Error; err != nil {
			return err
		}
		for _, c := range counts {
			workspaces[c.InstanceID] = c.N
		}
		return nil
	}); err != nil {
		return appInstanceDeletion{}, nil, err
	}
	outcomes := map[string]error{}
	var doomed, runIDs []string
	var keyIDs []uint
	for _, id := range ids {
		row, ok := found[id]
		if !ok {
			outcomes[id] = errAppRowNotFound
			continue
		}
		if n := workspaces[id]; n > 0 {
			outcomes[id] = messages.NewProductError(messages.ErrorAppInstanceHasWorkspaces,
				fmt.Sprintf("app instance %s has %d workspaces; delete them first", id, n), map[string]any{"id": id, "count": n})
			continue
		}
		active := false
		for _, r := range runsOf[id] {
			active = active || !proto.AppJobRunFinal(r.State)
		}
		if active {
			outcomes[id] = approw.ErrInstanceHasActiveRuns
			continue
		}
		doomed = append(doomed, id)
		for _, r := range runsOf[id] {
			runIDs = append(runIDs, r.ID)
		}
		if row.GatewayKeyID != 0 {
			keyIDs = append(keyIDs, row.GatewayKeyID)
		}
	}
	if len(doomed) == 0 {
		return appInstanceDeletion{}, outcomes, nil
	}
	out := appInstanceDeletion{runs: map[string][]approw.PrunedJobRun{}}
	runs, _, err := deleteAppJobRunsTx(tx, runIDs)
	if err != nil {
		return appInstanceDeletion{}, nil, err
	}
	for _, r := range runs.pruned() {
		instance := runs.instanceOf[r.ID]
		out.runs[instance] = append(out.runs[instance], r)
	}
	if out.keyPrefixes, err = revokeAppKeysTx(tx, keyIDs, now); err != nil {
		return appInstanceDeletion{}, nil, err
	}
	if err := inChunks(doomed, func(chunk []string) error {
		return tx.Where("id IN ?", chunk).Delete(&AppInstance{}).Error
	}); err != nil {
		return appInstanceDeletion{}, nil, err
	}
	for _, id := range doomed {
		out.instances = append(out.instances, found[id])
	}
	return out, outcomes, nil
}

// revokeAppKeysTx revokes the key rows keyIDs and returns the prefixes of
// those there, one read and one update however many. App instances'
// gateway keys are the default tenant's: apps are platform data an
// administrator of that tenant manages (ADR 0094 decision 9), and a key
// belongs to a tenant.
func revokeAppKeysTx(tx *gorm.DB, keyIDs []uint, now time.Time) ([]string, error) {
	ids := make([]uint, 0, len(keyIDs))
	for _, id := range keyIDs {
		if id != 0 {
			ids = append(ids, id)
		}
	}
	ids = sortedUnique(ids)
	var prefixes []string
	err := inChunks(ids, func(chunk []uint) error {
		var rows []APIKey
		if err := tenantAPIKeys(markTenant(tx, DefaultTenantID), DefaultTenantID).Select("id", "prefix").Where("id IN ?", chunk).Order("id").Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			prefixes = append(prefixes, r.Prefix)
		}
		return tenantAPIKeys(markTenant(tx, DefaultTenantID), DefaultTenantID).Where("id IN ? AND revoked_at IS NULL", chunk).Update("revoked_at", now).Error
	})
	return prefixes, err
}

// DeleteAppInstanceWithRuns removes an instance, as DeleteAppInstance does,
// and its ended runs, in one transaction; an instance with a run that has
// not ended is kept (approw.ErrInstanceHasActiveRuns), and so is one with
// workspaces (APP_INSTANCE_HAS_WORKSPACES). It returns the removed instance
// and its deleted runs, with the nodes of their ranks (which remove the
// containers).
func (s *Store) DeleteAppInstanceWithRuns(id string) (approw.Instance, []approw.PrunedJobRun, error) {
	var gone appInstanceDeletion
	var outcomes map[string]error
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		gone, outcomes, err = deleteAppInstancesTx(tx, []string{id}, time.Now().UTC())
		return err
	}); err != nil {
		return approw.Instance{}, nil, err
	}
	if err := outcomes[id]; err != nil {
		return approw.Instance{}, nil, err
	}
	s.publishDeletedAppInstances(gone)
	if len(gone.instances) == 0 {
		return approw.Instance{}, nil, errAppRowNotFound
	}
	return instanceFromRow(gone.instances[0]), gone.runs[id], nil
}

// publishDeletedAppInstances announces a committed deletion of instances:
// their revoked keys, their deleted runs, and the instances.
func (s *Store) publishDeletedAppInstances(gone appInstanceDeletion) {
	for _, prefix := range gone.keyPrefixes {
		s.forgetAppKey(prefix)
	}
	for _, inst := range gone.instances {
		for _, r := range gone.runs[inst.ID] {
			s.publishApp(approw.JobRunKey(r.ID), approw.ChangeJobRunDeleted)
		}
		s.publishApp(inst.ID, approw.ChangeDeleted)
	}
}
