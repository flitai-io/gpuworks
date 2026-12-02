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

func appFromRow(r InstalledApp, v AppVersion, grants []string) approw.App {
	return approw.App{Name: r.Name, Source: r.Source, Compose: v.Compose, VersionID: v.ID, Version: v.Version, Digest: v.Digest,
		Origin: v.Origin, Repository: v.Repository, Grants: grants, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}
}

func versionFromRow(v AppVersion) approw.Version {
	return approw.Version{ID: v.ID, App: v.App, Version: v.Version, Digest: v.Digest, Compose: v.Compose,
		Origin: v.Origin, Repository: v.Repository, InstalledAt: v.InstalledAt.UTC()}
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

// appContent is the content of app as approw.App carries it: its compose
// file with its version and where it came from, the digest computed when
// the caller left it out.
func appContent(app approw.App) approw.Content {
	c := approw.Content{Compose: app.Compose, Version: app.Version, Digest: app.Digest, Origin: app.Origin, Repository: app.Repository}
	if c.Digest == "" {
		c.Digest = composeDigest(c.Compose)
	}
	if c.Origin == "" {
		c.Origin = approw.OriginImport
		if app.Source == approw.SourceBuiltin {
			c.Origin = approw.OriginBuiltin
		}
	}
	return c
}

// keepVersion makes c a kept version of app, now its newest: the row of the
// same file when the app keeps one (its origin and repository brought up
// to date), else a new row. It returns the row's ID.
func keepVersion(tx *gorm.DB, app string, c approw.Content, now time.Time) (uint, error) {
	var row AppVersion
	err := tx.Select("id").Where("app = ? AND digest = ?", app, c.Digest).First(&row).Error
	switch {
	case err == nil:
		return row.ID, tx.Model(&AppVersion{}).Where("id = ?", row.ID).
			Updates(map[string]any{"installed_at": now, "origin": c.Origin, "repository": c.Repository}).Error
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return 0, err
	}
	row = AppVersion{App: app, Version: c.Version, Digest: c.Digest, Compose: c.Compose, Origin: c.Origin, Repository: c.Repository, InstalledAt: now}
	if err := tx.Create(&row).Error; err != nil {
		return 0, err
	}
	return row.ID, nil
}

// pruneAppVersions drops the versions of app nothing needs: its current
// one, the ones its instances run, the ones its job runs that have not
// ended were created from (by digest), and the approw.KeptVersions most
// recently installed others are kept.
func pruneAppVersions(tx *gorm.DB, app string) error {
	var rows []AppVersion
	if err := tx.Select("id", "digest").Where("app = ?", app).Order("installed_at DESC, id DESC").Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) <= approw.KeptVersions+1 {
		return nil
	}
	var current uint
	if err := tx.Model(&InstalledApp{}).Where("name = ?", app).Pluck("current_version_id", &current).Error; err != nil {
		return err
	}
	var used []uint
	if err := tx.Model(&AppInstance{}).Where("app = ?", app).Distinct().Pluck("version_id", &used).Error; err != nil {
		return err
	}
	var running []string
	if err := tx.Model(&AppJobRun{}).Where("app = ? AND state IN ?", app, appJobActiveStates).Distinct().Pluck("content_digest", &running).Error; err != nil {
		return err
	}
	kept, drop := 0, []uint{}
	for _, r := range rows {
		switch {
		case r.ID == current:
		case slices.Contains(used, r.ID) || slices.Contains(running, r.Digest):
		case kept < approw.KeptVersions:
			kept++
		default:
			drop = append(drop, r.ID)
		}
	}
	if len(drop) == 0 {
		return nil
	}
	return tx.Where("id IN ?", drop).Delete(&AppVersion{}).Error
}

// PutApp installs app, or replaces the installed app of that name when it
// came from the same source (PutAppWithPorts with no ports).
func (s *Store) PutApp(app approw.App) (approw.PutResult, error) {
	return s.PutAppWithPorts(app, nil)
}

// PutAppWithPorts installs app (its compose file as its current version),
// or moves the installed app of that name, when it came from the same
// source, to app's content: the file becomes a kept version (one row per
// distinct file) and the current one, and every instance of the app runs
// it. A change of content or grants gives each instance whose content
// changed (every instance, when the grants changed) a new generation in the
// same transaction, so its container is recreated; one that changes nothing
// writes nothing. The app's grants become exactly app.Grants. It also gives
// existing instances the ports the new content needs and they lack (a web
// port, the node-local endpoint port): each assignment fills only a port
// the instance does not hold yet (0), and an instance given one gets a new
// generation even when its content is unchanged. The caller chose the ports
// under the lock instance placement takes; an assignment to an instance of
// another app, or one that already holds the port, is refused
// (ErrAppPortsChanged) and nothing is written. Versions nothing needs any
// more are dropped (pruneAppVersions). An app installed from another source
// is left alone (ErrAppSourceConflict).
func (s *Store) PutAppWithPorts(app approw.App, ports []approw.PortAssignment) (approw.PutResult, error) {
	var out approw.PutResult
	now := time.Now().UTC()
	content := appContent(app)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		out = approw.PutResult{}
		var existing InstalledApp
		err := tx.Where("name = ?", app.Name).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			out.Created = true
			vid, err := keepVersion(tx, app.Name, content, now)
			if err != nil {
				return err
			}
			if err := tx.Create(&InstalledApp{Name: app.Name, Source: app.Source, CurrentVersionID: vid, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
				return err
			}
			_, err = replaceAppGrants(tx, app.Name, app.Grants, now)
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
		var current AppVersion
		if err := tx.Select("id", "digest").Where("id = ?", existing.CurrentVersionID).First(&current).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if current.Digest == content.Digest && !regranted {
			if len(ports) == 0 {
				return nil
			}
			out.Bumped = append(out.Bumped, out.Assigned...)
			slices.Sort(out.Bumped)
			return tx.Model(&AppInstance{}).Where("id IN ?", out.Bumped).Updates(newGeneration(now)).Error
		}
		out.Replaced = true
		vid, err := keepVersion(tx, app.Name, content, now)
		if err != nil {
			return err
		}
		if err := tx.Model(&InstalledApp{}).Where("name = ?", app.Name).
			Updates(map[string]any{"current_version_id": vid, "updated_at": now}).Error; err != nil {
			return err
		}
		bump := tx.Model(&AppInstance{}).Where("app = ?", app.Name)
		if !regranted {
			bump = tx.Model(&AppInstance{}).Where("app = ? AND (version_id <> ? OR id IN ?)", app.Name, vid, append([]string{""}, out.Assigned...))
		}
		if err := bump.Order("id").Pluck("id", &out.Bumped).Error; err != nil {
			return err
		}
		if len(out.Bumped) > 0 {
			updates := newGeneration(now)
			updates["version_id"] = vid
			if err := tx.Model(&AppInstance{}).Where("id IN ?", out.Bumped).Updates(updates).Error; err != nil {
				return err
			}
		}
		return pruneAppVersions(tx, app.Name)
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

// PutAppInstanceVersion moves one instance of an installed app to content
// (a kept version, or a new one), leaving the app's current version and
// grants alone: the instance gets a new generation when its content
// changes, or when ports gives it ports the content needs (only that
// instance's assignment is taken). An instance of another app is
// approw.ErrNotFound.
func (s *Store) PutAppInstanceVersion(app, instanceID string, c approw.Content, ports []approw.PortAssignment) (approw.PutResult, error) {
	var out approw.PutResult
	now := time.Now().UTC()
	if c.Digest == "" {
		c.Digest = composeDigest(c.Compose)
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		out = approw.PutResult{}
		var inst AppInstance
		if err := tx.Where("id = ? AND app = ?", instanceID, app).First(&inst).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if err := assignAppPorts(tx, app, ports, now); err != nil {
			return err
		}
		vid, err := keepVersion(tx, app, c, now)
		if err != nil {
			return err
		}
		if vid == inst.VersionID && len(ports) == 0 {
			return nil
		}
		out.Replaced = vid != inst.VersionID
		out.Bumped = []string{inst.ID}
		if len(ports) > 0 {
			out.Assigned = []string{inst.ID}
		}
		updates := newGeneration(now)
		updates["version_id"] = vid
		if err := tx.Model(&AppInstance{}).Where("id = ?", inst.ID).Updates(updates).Error; err != nil {
			return err
		}
		return pruneAppVersions(tx, app)
	})
	if err != nil {
		return approw.PutResult{}, err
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

// AppByName returns one installed app with its current version, or
// ErrNotFound.
func (s *Store) AppByName(name string) (approw.App, error) {
	var row InstalledApp
	if err := s.reader().Where("name = ?", name).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.App{}, errAppRowNotFound
		}
		return approw.App{}, err
	}
	var v AppVersion
	if err := s.reader().Where("id = ?", row.CurrentVersionID).First(&v).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return approw.App{}, err
	}
	grants, err := appGrants(s.reader(), []string{name})
	if err != nil {
		return approw.App{}, err
	}
	return appFromRow(row, v, grants[name]), nil
}

// ListApps returns every installed app with its current version by name
// (the primary key's order): one read of the apps, one of their current
// versions by primary key, one of the grants.
func (s *Store) ListApps() ([]approw.App, error) {
	var rows []InstalledApp
	if err := s.reader().Order("name").Find(&rows).Error; err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.CurrentVersionID)
	}
	var versions []AppVersion
	if len(ids) > 0 {
		if err := s.reader().Where("id IN ?", ids).Find(&versions).Error; err != nil {
			return nil, err
		}
	}
	byID := make(map[uint]AppVersion, len(versions))
	for _, v := range versions {
		byID[v.ID] = v
	}
	grants, err := appGrants(s.reader(), nil)
	if err != nil {
		return nil, err
	}
	out := make([]approw.App, 0, len(rows))
	for _, r := range rows {
		out = append(out, appFromRow(r, byID[r.CurrentVersionID], grants[r.Name]))
	}
	return out, nil
}

// AppVersions lists the kept versions of an app, the most recently
// installed first (idx_app_versions_app), without their compose files.
func (s *Store) AppVersions(app string) ([]approw.Version, error) {
	var rows []AppVersion
	if err := s.reader().Select("id", "app", "version", "digest", "origin", "repository", "installed_at").
		Where("app = ?", app).Order("installed_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]approw.Version, 0, len(rows))
	for _, r := range rows {
		out = append(out, versionFromRow(r))
	}
	return out, nil
}

// AppVersionByID returns one kept version with its compose file, or
// approw.ErrNotFound.
func (s *Store) AppVersionByID(id uint) (approw.Version, error) {
	return s.appVersionWhere("id = ?", id)
}

// AppVersionByDigest returns the kept version of app whose compose file has
// digest (idx_app_versions_digest), or approw.ErrNotFound.
func (s *Store) AppVersionByDigest(app, digest string) (approw.Version, error) {
	return s.appVersionWhere("app = ? AND digest = ?", app, digest)
}

func (s *Store) appVersionWhere(query string, args ...any) (approw.Version, error) {
	var row AppVersion
	if err := s.reader().Where(query, args...).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Version{}, errAppRowNotFound
		}
		return approw.Version{}, err
	}
	return versionFromRow(row), nil
}

// DeleteApp removes an installed app of the given source with its kept
// versions and grants. An app with instances is kept (ErrAppInUse); one of
// another source is ErrAppSourceConflict; none is ErrNotFound. A built-in
// app is remembered as uninstalled (AppBuiltins), so the next start does
// not install it again.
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
		if err := tx.Where("app = ?", name).Delete(&AppVersion{}).Error; err != nil {
			return err
		}
		if source == approw.SourceBuiltin {
			if err := setBuiltinRemoved(tx, name, true); err != nil {
				return err
			}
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
