package apps

import (
	"context"
	"slices"
	"strconv"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Kinds of a version change (dto.AppVersionChange.Kind).
const (
	versionUpgrade     = "upgrade"
	versionDowngrade   = "downgrade"
	versionSame        = "same"
	versionUnversioned = "unversioned"
)

// versionKind says what moving from one version to another is: either one
// names no version, so the order is unknown (unversioned), or their order
// by semantic versioning.
func versionKind(from, to string) string {
	c, ok := appspec.CompareVersions(from, to)
	switch {
	case !ok:
		return versionUnversioned
	case c < 0:
		return versionUpgrade
	case c > 0:
		return versionDowngrade
	}
	return versionSame
}

// versionChange is what installing spec over the installed app changes in
// its version, and whether its data refuses it (a downgrade below a
// version that declares x-gpuworks.data.downgrade: refused).
func (s *Service) versionChange(installed approw.App, spec *appspec.Spec) *dto.AppVersionChange {
	out := &dto.AppVersionChange{From: installed.Version, To: spec.Version, Kind: versionKind(installed.Version, spec.Version)}
	if out.Kind == versionDowngrade {
		if current, err := s.specs.parse(installed.Digest, installed.Compose); err == nil {
			out.Refused = current.RefusesDowngrade()
		}
	}
	return out
}

// Versions lists the kept versions of an installed app, the most recently
// installed first, each with how many instances run it and whether rolling
// back to it is refused without force.
func (s *Service) Versions(ctx context.Context, name string) ([]dto.AppVersionEntry, error) {
	app, _, err := s.installed(name)
	if err != nil {
		return nil, err
	}
	versions, err := s.store.AppVersions(name)
	if err != nil {
		return nil, err
	}
	instances, err := s.store.AppInstancesOfApp(name)
	if err != nil {
		return nil, err
	}
	running := map[uint]int{}
	for _, inst := range instances {
		running[inst.VersionID]++
	}
	current, _ := s.specs.parse(app.Digest, app.Compose)
	out := make([]dto.AppVersionEntry, 0, len(versions))
	for _, v := range versions {
		kind := versionKind(app.Version, v.Version)
		if v.ID == app.VersionID {
			kind = versionSame
		}
		out = append(out, dto.AppVersionEntry{
			ID: v.ID, Version: v.Version, Digest: v.Digest, Origin: v.Origin, Repository: v.Repository, InstalledAt: v.InstalledAt,
			Current: v.ID == app.VersionID, Instances: running[v.ID], Kind: kind,
			DowngradeRefused: kind == versionDowngrade && current != nil && current.RefusesDowngrade(),
		})
	}
	return out, nil
}

// Rollback installs a kept version of an app again: by ID, or the most
// recently installed kept version named version. The app keeps the grants
// the version declares unless req.Grants says otherwise; a version that
// declares a risky capability the app is not granted needs it granted. It
// is an install like any other (install.go): a version below one whose
// data refuses a downgrade needs force, and one instance alone moves only
// when the app's data is shared across versions.
func (s *Service) Rollback(ctx context.Context, name string, req dto.AppRollbackRequest) (dto.AppImportResult, []dto.AppProblem, error) {
	if _, _, err := s.installed(name); err != nil {
		return dto.AppImportResult{}, nil, err
	}
	v, err := s.keptVersion(name, req.ID, req.Version)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	full, err := s.store.AppVersionByID(v.ID)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	return s.install(ctx, installRequest{compose: full.Compose, grants: req.Grants, keepGrants: req.Grants == nil,
		origin: full.Origin, repository: full.Repository, byIndex: true, force: req.Force, instance: req.Instance, actor: req.Actor})
}

// keptVersion finds a kept version by ID, or by its version string (the
// most recently installed one).
func (s *Service) keptVersion(app string, id uint, version string) (approw.Version, error) {
	versions, err := s.store.AppVersions(app)
	if err != nil {
		return approw.Version{}, err
	}
	i := slices.IndexFunc(versions, func(v approw.Version) bool {
		if id != 0 {
			return v.ID == id
		}
		return version != "" && v.Version == version
	})
	if i < 0 {
		return approw.Version{}, versionNotKept(app, version, id)
	}
	return versions[i], nil
}

func versionNotKept(app, version string, id uint) error {
	what := version
	if what == "" {
		what = "#" + strconv.FormatUint(uint64(id), 10)
	}
	return messages.NewProductError(messages.ErrorAppVersionNotKept, "app "+app+" keeps no version "+what,
		map[string]any{"app": app, "version": what})
}
