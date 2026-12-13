package apps

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Entry modes: how an app's web interface is reached.
const (
	// EntryPath: below the console's own origin, at /app/<instance name>/.
	EntryPath = "path"
	// EntryPort: on an entry port of its own (its own origin).
	EntryPort = "port"
	// EntryNone: the app serves no web interface.
	EntryNone = "none"
)

// EntryMode is how an app's web interface is reached. Only an app granted
// console_origin, which its resident service declares with web.base_path,
// is served below the console's origin, since a page there could reach the
// console's session; any other web interface gets an origin of its own.
func EntryMode(app approw.App, spec *appspec.Spec) string {
	res := spec.Resident()
	switch {
	case res == nil || res.Web == nil:
		return EntryNone
	case allowed(app, spec, appspec.CapConsoleOrigin):
		return EntryPath
	default:
		return EntryPort
	}
}

// specCache keeps the parsed compose files of installed app versions by
// their digest: a file never changes under its digest.
type specCache struct {
	mu    sync.Mutex
	specs map[string]*appspec.Spec
}

// maxCachedSpecs bounds the cache: the installed apps' kept versions, which
// a few dozen apps keep at most a few each.
const maxCachedSpecs = 1024

// parse returns the spec of a version's file, parsing it once per digest.
// A stored file that no longer parses (a server that reads the format more
// strictly) is an error carrying its problems.
func (c *specCache) parse(digest, compose string) (*appspec.Spec, error) {
	if digest == "" {
		digest = contentDigest(compose)
	}
	c.mu.Lock()
	spec, ok := c.specs[digest]
	c.mu.Unlock()
	if ok {
		return spec, nil
	}
	spec, problems := appspec.Parse([]byte(compose))
	if len(problems) > 0 {
		return nil, unresolved(problems)
	}
	c.mu.Lock()
	if c.specs == nil || len(c.specs) >= maxCachedSpecs {
		c.specs = map[string]*appspec.Spec{}
	}
	c.specs[digest] = spec
	c.mu.Unlock()
	return spec, nil
}

// lintApp checks a file as gpuworks app lint does, with the vendors the
// platform defines: what an import, its preview and the built-in seed
// accept.
func lintApp(data []byte) (*appspec.Spec, []appspec.Problem) {
	return appspec.Lint(data, accelerator.KnownVendors())
}

// unresolved is APP_SPEC_UNRESOLVED for a file's problems.
func unresolved(problems []appspec.Problem) error {
	first := problems[0]
	return messages.NewProductError(messages.ErrorAppSpecUnresolved,
		fmt.Sprintf("the app file does not resolve: %s (%s)", first.String(), problemCount(len(problems))),
		map[string]any{"count": len(problems), "first": first.Code})
}

// problemCount is "1 problem" or "<n> problems", for an English fallback.
func problemCount(n int) string {
	if n == 1 {
		return "1 problem"
	}
	return strconv.Itoa(n) + " problems"
}

// installed reads an installed app at its current version and its spec.
func (s *Service) installed(name string) (approw.App, *appspec.Spec, error) {
	app, err := s.store.AppByName(name)
	if errors.Is(err, approw.ErrNotFound) {
		return approw.App{}, nil, notInstalled(name)
	}
	if err != nil {
		return approw.App{}, nil, err
	}
	spec, err := s.specs.parse(app.Digest, app.Compose)
	return app, spec, err
}

// ofInstance reads the app an instance runs: its app at the version the
// instance runs (the current one unless the instance was moved alone), with
// the app's grants.
func (s *Service) ofInstance(inst approw.Instance) (approw.App, *appspec.Spec, error) {
	app, spec, err := s.installed(inst.App)
	if err != nil || inst.VersionID == 0 || inst.VersionID == app.VersionID {
		return app, spec, err
	}
	v, err := s.store.AppVersionByID(inst.VersionID)
	if err != nil {
		if errors.Is(err, approw.ErrNotFound) {
			return app, spec, nil
		}
		return approw.App{}, nil, err
	}
	return s.atVersion(app, v)
}

// ofDigest reads app at its kept version whose file has digest:
// approw.ErrVersionNotKept when it keeps none.
func (s *Service) ofDigest(app approw.App, digest string) (approw.App, *appspec.Spec, error) {
	v, err := s.store.AppVersionByDigest(app.Name, digest)
	if errors.Is(err, approw.ErrNotFound) {
		return approw.App{}, nil, approw.ErrVersionNotKept
	}
	if err != nil {
		return approw.App{}, nil, err
	}
	return s.atVersion(app, v)
}

// ofRunAt is the content run was created from: inst's version when that
// is the run's (by digest), else the app's kept version with the run's
// digest (a run created before an upgrade keeps the content it was created
// with, whether it waited for its cards or not); approw.ErrVersionNotKept
// when the app no longer keeps it.
func (s *Service) ofRunAt(inst approw.Instance, run approw.JobRun) (approw.App, *appspec.Spec, error) {
	app, spec, err := s.ofInstance(inst)
	if err == nil && app.Digest != run.ContentDigest {
		return s.ofDigest(app, run.ContentDigest)
	}
	return app, spec, err
}

// ofJobRun is ofRunAt with the run's instance read.
func (s *Service) ofJobRun(run approw.JobRun) (approw.App, *appspec.Spec, error) {
	inst, err := s.store.AppInstanceByID(run.InstanceID)
	if err != nil {
		return approw.App{}, nil, err
	}
	return s.ofRunAt(inst, run)
}

// atVersion is app with v's content in place of its current version's.
func (s *Service) atVersion(app approw.App, v approw.Version) (approw.App, *appspec.Spec, error) {
	app.Compose, app.VersionID, app.Version, app.Digest, app.Origin, app.Repository = v.Compose, v.ID, v.Version, v.Digest, v.Origin, v.Repository
	spec, err := s.specs.parse(v.Digest, v.Compose)
	return app, spec, err
}

// Catalog lists the installed apps by name, each with whether a newer
// version is available from where it came from.
func (s *Service) Catalog(ctx context.Context) ([]dto.AppCatalogEntry, error) {
	apps, err := s.store.ListApps()
	if err != nil {
		return nil, err
	}
	available := s.availableIndexes(ctx)
	out := make([]dto.AppCatalogEntry, 0, len(apps))
	for _, app := range apps {
		entry, err := s.catalogEntry(app)
		if err != nil {
			s.log.Warn("installed app does not parse", "app", app.Name, "err", err)
			continue
		}
		entry.UpdateAvailable = s.updateAvailable(app, available)
		out = append(out, entry)
	}
	return out, nil
}

func (s *Service) catalogEntry(app approw.App) (dto.AppCatalogEntry, error) {
	spec, err := s.specs.parse(app.Digest, app.Compose)
	if err != nil {
		return dto.AppCatalogEntry{}, err
	}
	count, err := s.store.AppInstanceCount(app.Name)
	if err != nil {
		return dto.AppCatalogEntry{}, err
	}
	versions, err := s.store.AppVersions(app.Name)
	if err != nil {
		return dto.AppCatalogEntry{}, err
	}
	entry := catalogDTO(app, spec, count)
	entry.VersionsKept = len(versions)
	entry.StorageMounts = s.storageMountsDTO(app.Name)
	entry.GrantsEditable = app.Source != approw.SourceBuiltin && len(spec.RiskyCapabilities()) > 0
	entry.StorageMountsEditable = spec.Declares(appspec.CapPlatformWorkspaces)
	entry.Removable = true
	return entry, nil
}

// Import installs an app from its compose file, or replaces the imported
// app of the same name (install): every instance of a replaced app gets a
// new generation, so its container is recreated from the new content, with
// the ports the new content needs and the instance lacked (reimport.go).
// The request grants the app its risky capabilities (grants.go): one the
// file declares and the request does not grant, console_origin aside,
// refuses the import (APP_GRANTS_MISSING), and the app's grants become
// exactly the granted ones the file declares; different grants for the
// same file are a change too. New content that keeps data while some
// instances have no storage is refused (APP_INSTANCES_LACK_STORAGE) and
// installs nothing. A file with problems installs nothing; they are
// returned, each with its path and code. A built-in app is not replaced by
// a file (APP_BUILTIN): it moves between the versions its repositories
// offer. Instance moves that one instance alone (versions.go).
func (s *Service) Import(ctx context.Context, req dto.AppImportRequest) (dto.AppImportResult, []dto.AppProblem, error) {
	var rows *[]approw.StorageMountGrant
	if req.StorageMounts != nil {
		// The grants are checked against the file before anything is
		// installed, and replaced in the transaction that installs it.
		if spec, problems := appspec.Parse([]byte(req.Compose)); spec != nil && len(problems) == 0 {
			checked, err := checkStorageGrants(s.store, spec, *req.StorageMounts)
			if err != nil {
				return dto.AppImportResult{}, nil, err
			}
			rows = &checked
		}
	}
	out, problems, err := s.install(ctx, installRequest{compose: req.Compose, grants: req.Grants, origin: approw.OriginImport,
		force: req.Force, instance: req.Instance, actor: req.Actor, storageMounts: rows})
	if err != nil || len(problems) > 0 || rows == nil {
		return out, problems, err
	}
	if req.Instance == "" {
		out.UngrantedWorkspaces = s.ungrantedWorkspaces(out.App.Name)
		return out, problems, nil
	}
	// Moving one instance changes none of the app's grants; storage mounts
	// given with it are the app's and are written after it.
	mounts, err := s.SetStorageMountGrants(ctx, out.App.Name, *req.StorageMounts)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	out.App.StorageMounts = mounts
	out.UngrantedWorkspaces = s.ungrantedWorkspaces(out.App.Name)
	return out, problems, nil
}

// unchangedNotice is what an import of the file already installed says:
// nothing was replaced or restarted, and which instances a restart would
// recreate (every one that runs a container; none for an app with only
// jobs), since a node that holds the image's tag does not pull it again.
func unchangedNotice(spec *appspec.Spec, before map[string]approw.Instance) (*dto.AppImportNotice, []dto.AppImportInstance) {
	restart := []dto.AppImportInstance{}
	if spec.Resident() != nil {
		for _, inst := range before {
			restart = append(restart, dto.AppImportInstance{ID: inst.ID, Name: inst.Name, Assigned: []string{}})
		}
		sort.Slice(restart, func(i, j int) bool { return restart[i].Name < restart[j].Name })
	}
	count := strconv.Itoa(len(before))
	return &dto.AppImportNotice{
		Code:   messages.NoticeAppImportUnchanged,
		Params: map[string]string{"app": spec.Name, "instances": count},
		Message: "the file of app " + spec.Name + " is the one installed; nothing was replaced and no instance was restarted " +
			"(a node that holds the image's tag does not pull it again: restart the instances to run an image rebuilt under the same tag)",
	}, restart
}

func builtinApp(name string) error {
	return messages.NewProductError(messages.ErrorAppBuiltin,
		"app "+name+" ships with the server; a file cannot replace it: install a version from a repository, or uninstall it first",
		map[string]any{"app": name})
}

// DeleteApp uninstalls an app that has no instances, with its kept
// versions and grants. A built-in app is remembered as uninstalled, so the
// next start does not install it again.
func (s *Service) DeleteApp(ctx context.Context, name string) error {
	app, err := s.store.AppByName(name)
	if errors.Is(err, approw.ErrNotFound) {
		return notInstalled(name)
	}
	if err != nil {
		return err
	}
	err = s.store.DeleteApp(name, app.Source)
	switch {
	case errors.Is(err, approw.ErrNotFound):
		return notInstalled(name)
	case errors.Is(err, approw.ErrInUse):
		count, _ := s.store.AppInstanceCount(name)
		return messages.NewProductError(messages.ErrorAppInUse,
			fmt.Sprintf("app %s has %d instances; delete them first", name, count), map[string]any{"app": name, "instances": count})
	case err != nil:
		return err
	}
	if app.Source == approw.SourceBuiltin {
		return s.store.SetAppBuiltinRemoved(name, true)
	}
	return nil
}
