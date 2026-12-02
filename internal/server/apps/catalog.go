package apps

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

// specCache keeps each installed app's parsed file, keyed by name and
// checked against the file it was parsed from.
type specCache struct {
	mu    sync.Mutex
	specs map[string]cachedSpec
}

type cachedSpec struct {
	compose string
	spec    *appspec.Spec
}

// parse returns app's spec, parsing its file once per content. A stored
// file that no longer parses (a server that reads the format more strictly)
// is an error carrying its problems.
func (c *specCache) parse(app approw.App) (*appspec.Spec, error) {
	c.mu.Lock()
	cached, ok := c.specs[app.Name]
	c.mu.Unlock()
	if ok && cached.compose == app.Compose {
		return cached.spec, nil
	}
	spec, problems := appspec.Parse([]byte(app.Compose))
	if len(problems) > 0 {
		return nil, unresolved(problems)
	}
	c.mu.Lock()
	if c.specs == nil {
		c.specs = map[string]cachedSpec{}
	}
	c.specs[app.Name] = cachedSpec{compose: app.Compose, spec: spec}
	c.mu.Unlock()
	return spec, nil
}

// forget drops an uninstalled app's spec.
func (c *specCache) forget(name string) {
	c.mu.Lock()
	delete(c.specs, name)
	c.mu.Unlock()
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

// installed reads an installed app and its spec.
func (s *Service) installed(name string) (approw.App, *appspec.Spec, error) {
	app, err := s.store.AppByName(name)
	if errors.Is(err, approw.ErrNotFound) {
		return approw.App{}, nil, notInstalled(name)
	}
	if err != nil {
		return approw.App{}, nil, err
	}
	spec, err := s.specs.parse(app)
	return app, spec, err
}

// Catalog lists the installed apps by name.
func (s *Service) Catalog(ctx context.Context) ([]dto.AppCatalogEntry, error) {
	apps, err := s.store.ListApps()
	if err != nil {
		return nil, err
	}
	out := make([]dto.AppCatalogEntry, 0, len(apps))
	for _, app := range apps {
		entry, err := s.catalogEntry(app)
		if err != nil {
			s.log.Warn("installed app does not parse", "app", app.Name, "err", err)
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func (s *Service) catalogEntry(app approw.App) (dto.AppCatalogEntry, error) {
	spec, err := s.specs.parse(app)
	if err != nil {
		return dto.AppCatalogEntry{}, err
	}
	count, err := s.store.AppInstanceCount(app.Name)
	if err != nil {
		return dto.AppCatalogEntry{}, err
	}
	entry := catalogDTO(app, spec, count)
	entry.Removable = s.removable(app)
	return entry, nil
}

// Import installs an app from its compose file, or replaces the imported
// app of the same name: every instance of a replaced app gets a new
// generation, so its container is recreated from the new content, with the
// ports the new content needs and the instance lacked (reimport.go). The
// request grants the app its risky capabilities (grants.go): one the file
// declares and the request does not grant, console_origin aside, refuses
// the import (APP_GRANTS_MISSING), and the app's grants become exactly the
// granted ones the file declares; different grants for the same file are a
// change too. New content that keeps data while some instances have no
// storage is refused (APP_INSTANCES_LACK_STORAGE) and installs nothing. A
// file with problems installs nothing; they are returned, each with its
// path and code. A builtin app cannot be replaced (APP_BUILTIN).
func (s *Service) Import(ctx context.Context, req dto.AppImportRequest) (dto.AppImportResult, []dto.AppProblem, error) {
	spec, problems := lintApp([]byte(req.Compose))
	if len(problems) > 0 {
		return dto.AppImportResult{}, problemsDTO(problems), nil
	}
	grants, err := importGrants(spec, req.Grants)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	app := approw.App{Name: spec.Name, Source: approw.SourceImported, Grants: grants, Compose: req.Compose}
	put, before, err := s.putApp(app, spec)
	if errors.Is(err, approw.ErrSourceConflict) {
		return dto.AppImportResult{}, nil, builtinApp(spec.Name)
	}
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	stored, err := s.store.AppByName(spec.Name)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	entry, err := s.catalogEntry(stored)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	out := dto.AppImportResult{App: entry, Created: put.Created, Recreated: len(put.Bumped),
		RecreatedInstances: recreatedDTO(put, before, spec), RestartInstances: []dto.AppImportInstance{}}
	if !put.Created && !put.Replaced && len(put.Bumped) == 0 {
		out.Notice, out.RestartInstances = unchangedNotice(spec, before)
	}
	return out, nil, nil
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
		"app "+name+" ships with the server; it cannot be replaced or deleted", map[string]any{"app": name})
}

// DeleteApp uninstalls an app that has no instances: an imported one, or a
// builtin this binary no longer ships (kept for instances that are gone
// now). A shipped builtin is refused (APP_BUILTIN).
func (s *Service) DeleteApp(ctx context.Context, name string) error {
	app, err := s.store.AppByName(name)
	if errors.Is(err, approw.ErrNotFound) {
		return notInstalled(name)
	}
	if err != nil {
		return err
	}
	if !s.removable(app) {
		return builtinApp(name)
	}
	err = s.store.DeleteApp(name, app.Source)
	switch {
	case errors.Is(err, approw.ErrNotFound):
		return notInstalled(name)
	case errors.Is(err, approw.ErrSourceConflict):
		return builtinApp(name)
	case errors.Is(err, approw.ErrInUse):
		count, _ := s.store.AppInstanceCount(name)
		return messages.NewProductError(messages.ErrorAppInUse,
			fmt.Sprintf("app %s has %d instances; delete them first", name, count), map[string]any{"app": name, "instances": count})
	case err != nil:
		return err
	}
	s.specs.forget(name)
	return nil
}

// SeedBuiltin installs the apps shipped with the server: every
// <dir>/compose.yaml of fsys, as builtin and granted every capability it
// declares (they ship with the platform, so a version that asks for more is
// granted it too), and records them as shipped. A builtin whose file changed is replaced (its instances get a new
// generation, so their containers are recreated from it). One no longer
// shipped is uninstalled unless it still has instances: it is kept for them,
// can no longer be replaced by a later seed, and can be deleted like an
// imported app once they are gone. A file with problems, or an app of the
// same name imported by an administrator (which is left alone), is skipped;
// the error lists what was skipped.
func (s *Service) SeedBuiltin(ctx context.Context, fsys fs.FS) error {
	files, skipped, err := readBuiltin(fsys)
	if err != nil {
		return err
	}
	shipped := map[string]bool{}
	for _, f := range files {
		shipped[f.spec.Name] = true
		// A new version gives the instances the ports it needs, as an
		// import does; one its instances cannot run is skipped.
		_, _, err = s.putApp(approw.App{Name: f.spec.Name, Source: approw.SourceBuiltin, Grants: f.spec.RiskyCapabilities(), Compose: string(f.raw)}, f.spec)
		if err != nil {
			skipped = append(skipped, fmt.Errorf("%s (app %s): %w", f.file, f.spec.Name, err))
		}
	}
	s.shipped.set(shipped)
	installed, err := s.store.ListApps()
	if err != nil {
		return errors.Join(append(skipped, err)...)
	}
	for _, app := range installed {
		if app.Source != approw.SourceBuiltin || shipped[app.Name] {
			continue
		}
		switch err := s.store.DeleteApp(app.Name, approw.SourceBuiltin); {
		case errors.Is(err, approw.ErrInUse):
			s.log.Info("builtin app no longer shipped is kept for its instances", "app", app.Name)
		case err != nil:
			skipped = append(skipped, fmt.Errorf("uninstall builtin app %s: %w", app.Name, err))
		default:
			s.specs.forget(app.Name)
		}
	}
	return errors.Join(skipped...)
}
