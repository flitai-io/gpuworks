package store

import (
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// The app methods answer approw's errors. A missing row is both
// approw.ErrNotFound and ErrNotFound.
var (
	ErrAppSourceConflict    = approw.ErrSourceConflict
	ErrAppInUse             = approw.ErrInUse
	ErrAppInstanceNameTaken = approw.ErrNameTaken
	ErrAppNotInstalled      = approw.ErrNotInstalled
	errAppRowNotFound       = errors.Join(ErrNotFound, approw.ErrNotFound)
)

// appNotFound makes a store ErrNotFound approw's too.
func appNotFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return errAppRowNotFound
	}
	return err
}

func (s *Store) publishApp(key, reason string) {
	if s.Bus != nil {
		s.Bus.PublishChange(approw.Topic, key, reason)
	}
}

func appFromRow(r InstalledApp, grants []string) approw.App {
	return approw.App{Name: r.Name, Source: r.Source, Compose: r.Compose, Grants: grants,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}
}

// appGrants reads the grants of the named apps (all of them when names is
// nil) by name, each in capability order: one read of the primary key.
func appGrants(db *gorm.DB, names []string) (map[string][]string, error) {
	q := db.Model(&AppGrant{}).Order("app, capability")
	if names != nil {
		q = q.Where("app IN ?", names)
	}
	var rows []AppGrant
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, g := range rows {
		out[g.App] = append(out[g.App], g.Capability)
	}
	return out, nil
}

// replaceAppGrants makes grants the app's grants; it reports whether they
// changed.
func replaceAppGrants(tx *gorm.DB, app string, grants []string, now time.Time) (bool, error) {
	before, err := appGrants(tx, []string{app})
	if err != nil {
		return false, err
	}
	want := slices.Clone(grants)
	slices.Sort(want)
	want = slices.Compact(want)
	if slices.Equal(before[app], want) {
		return false, nil
	}
	if err := tx.Where("app = ?", app).Delete(&AppGrant{}).Error; err != nil {
		return false, err
	}
	for _, capability := range want {
		if err := tx.Create(&AppGrant{App: app, Capability: capability, CreatedAt: now}).Error; err != nil {
			return false, err
		}
	}
	return true, nil
}

// PutApp installs app, or replaces the installed app of that name when it
// came from the same source. A replacement whose file or grants differ
// gives every instance of the app a new generation in the same
// transaction, so its containers are recreated from the new content; one
// that changes nothing writes nothing. The app's grants become exactly
// app.Grants. An app installed from another source is left alone
// (ErrAppSourceConflict).
func (s *Store) PutApp(app approw.App) (approw.PutResult, error) {
	return s.PutAppWithPorts(app, nil)
}

// PutAppWithPorts is PutApp that also gives existing instances of the app
// the ports its new content needs and they lack (a web port, the node-local
// endpoint port), in the same transaction: each assignment fills only a
// port the instance does not hold yet (0), and an instance given one gets a
// new generation even when the file itself is unchanged, so its container
// is recreated with the port. The caller chose the ports under the lock
// instance placement takes; an assignment to an instance of another app, or
// one that already holds the port, is refused (ErrAppPortsChanged) and
// nothing is written.
func (s *Store) PutAppWithPorts(app approw.App, ports []approw.PortAssignment) (approw.PutResult, error) {
	var out approw.PutResult
	now := time.Now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		out = approw.PutResult{}
		var existing InstalledApp
		err := tx.Where("name = ?", app.Name).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			out.Created = true
			if err := tx.Create(&InstalledApp{Name: app.Name, Source: app.Source, Compose: app.Compose, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
				return err
			}
			_, err := replaceAppGrants(tx, app.Name, app.Grants, now)
			return err
		}
		if err != nil {
			return err
		}
		if existing.Source != app.Source {
			return ErrAppSourceConflict
		}
		if err := assignAppPorts(tx, app.Name, ports, now); err != nil {
			return err
		}
		for _, p := range ports {
			out.Assigned = append(out.Assigned, p.ID)
		}
		regranted, err := replaceAppGrants(tx, app.Name, app.Grants, now)
		if err != nil {
			return err
		}
		if existing.Compose == app.Compose && !regranted {
			if len(ports) == 0 {
				return nil
			}
			out.Bumped = append(out.Bumped, out.Assigned...)
			slices.Sort(out.Bumped)
			return tx.Model(&AppInstance{}).Where("id IN ?", out.Bumped).Updates(newGeneration(now)).Error
		}
		out.Replaced = true
		if err := tx.Model(&InstalledApp{}).Where("name = ?", app.Name).
			Updates(map[string]any{"compose": app.Compose, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&AppInstance{}).Where("app = ?", app.Name).Order("id").Pluck("id", &out.Bumped).Error; err != nil {
			return err
		}
		if len(out.Bumped) == 0 {
			return nil
		}
		return tx.Model(&AppInstance{}).Where("app = ?", app.Name).Updates(newGeneration(now)).Error
	})
	if err != nil {
		return approw.PutResult{}, err
	}
	if out.Created || out.Replaced {
		s.publishApp(approw.CatalogKey(app.Name), approw.ChangeInstalled)
	}
	for _, id := range out.Bumped {
		s.publishApp(id, approw.ChangeContent)
	}
	return out, nil
}

// ErrAppPortsChanged: a port assignment of an import no longer fits the
// instance (it is gone, belongs to another app, or holds the port already).
var ErrAppPortsChanged = approw.ErrPortsChanged

// assignAppPorts writes each assignment onto its instance of app, only where
// the instance holds no such port yet.
func assignAppPorts(tx *gorm.DB, app string, ports []approw.PortAssignment, now time.Time) error {
	for _, p := range ports {
		for _, col := range []struct {
			name string
			port int
		}{{"web_port", p.WebPort}, {"gateway_port", p.GatewayPort}} {
			if col.port <= 0 {
				continue
			}
			res := tx.Model(&AppInstance{}).Where("id = ? AND app = ? AND "+col.name+" = 0", p.ID, app).
				Updates(map[string]any{col.name: col.port, "updated_at": now})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrAppPortsChanged
			}
		}
	}
	return nil
}

// AppInstancesOfApp returns the instances of one installed app in ID order
// (the index on app): what a re-import checks against the new content.
func (s *Store) AppInstancesOfApp(app string) ([]approw.Instance, error) {
	var rows []AppInstance
	if err := s.db.Where("app = ?", app).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return instancesFromRows(rows), nil
}

// newGeneration is the update that asks for a new container: generation + 1,
// pending its node's report unless the node is offline, the old failure
// cleared.
func newGeneration(now time.Time) map[string]any {
	updates := map[string]any{
		"generation": gorm.Expr("generation + 1"),
		"state":      gorm.Expr("CASE WHEN state = ? THEN state ELSE ? END", approw.StateNodeOffline, approw.StatePending),
		"updated_at": now,
	}
	clearObservation(updates)
	return updates
}

// clearObservation adds to updates the clearing of what the node last
// reported beside the state: the failure, the step and the probe.
func clearObservation(updates map[string]any) {
	updates["code"], updates["message"] = "", ""
	updates["step"], updates["probe_status"], updates["probe_error"] = "", 0, ""
}

// AppByName returns one installed app, or ErrNotFound.
func (s *Store) AppByName(name string) (approw.App, error) {
	var row InstalledApp
	if err := s.reader().Where("name = ?", name).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.App{}, errAppRowNotFound
		}
		return approw.App{}, err
	}
	grants, err := appGrants(s.reader(), []string{name})
	if err != nil {
		return approw.App{}, err
	}
	return appFromRow(row, grants[name]), nil
}

// ListApps returns every installed app by name (the primary key's order).
func (s *Store) ListApps() ([]approw.App, error) {
	var rows []InstalledApp
	if err := s.reader().Order("name").Find(&rows).Error; err != nil {
		return nil, err
	}
	grants, err := appGrants(s.reader(), nil)
	if err != nil {
		return nil, err
	}
	out := make([]approw.App, 0, len(rows))
	for _, r := range rows {
		out = append(out, appFromRow(r, grants[r.Name]))
	}
	return out, nil
}

// DeleteApp removes an installed app of the given source. An app with
// instances is kept (ErrAppInUse); one of another source is
// ErrAppSourceConflict; none is ErrNotFound.
func (s *Store) DeleteApp(name, source string) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing InstalledApp
		if err := tx.Where("name = ?", name).First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if existing.Source != source {
			return ErrAppSourceConflict
		}
		var n int64
		if err := tx.Model(&AppInstance{}).Where("app = ?", name).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrAppInUse
		}
		if err := tx.Where("app = ?", name).Delete(&AppGrant{}).Error; err != nil {
			return err
		}
		return tx.Where("name = ?", name).Delete(&InstalledApp{}).Error
	})
	if err != nil {
		return err
	}
	s.publishApp(approw.CatalogKey(name), approw.ChangeRemoved)
	return nil
}

// AppInstanceCount counts the instances of one installed app (index on app).
func (s *Store) AppInstanceCount(app string) (int, error) {
	var n int64
	err := s.reader().Model(&AppInstance{}).Where("app = ?", app).Count(&n).Error
	return int(n), err
}
