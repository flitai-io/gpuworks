package apps

import (
	"context"
	"errors"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Installing content (docs/how-to/run-apps.md "Versions"): every way an app
// gets a compose file - an import, a version from a repository, a rollback
// to a kept version, the embedded index at start - goes through install,
// so the same checks hold for all of them: the file lints; its platform
// requirement allows this platform; its grants are granted (or, for the
// embedded index's built-in apps, granted by the platform); a version below
// one whose data refuses a downgrade is refused unless forced; and moving
// one instance alone needs an app whose data is shared across versions.

// installRequest is content to install and how.
type installRequest struct {
	compose string
	// grants are the granted risky capabilities; nil with autoGrant.
	grants []string
	// autoGrant grants every risky capability the file declares: the
	// embedded index's built-in apps at start.
	autoGrant bool
	// keepGrants keeps the app's grants for the capabilities the file
	// declares (a rollback without grants).
	keepGrants bool
	origin     string
	repository string
	// source is the source of an app this installs anew; an installed app
	// keeps its own.
	source string
	// byIndex: the content comes from an index, which may move a built-in
	// app between versions; a hand-imported file may not.
	byIndex bool
	force   bool
	// instance moves that instance alone.
	instance string
	actor    string
	// storageMounts, when not nil, replaces the app's storage mount grants
	// (checked by the caller) in the transaction that installs the content.
	storageMounts *[]approw.StorageMountGrant
}

// install installs req's content (the comment above). It returns the
// result as an import does, or the file's problems.
func (s *Service) install(ctx context.Context, req installRequest) (dto.AppImportResult, []dto.AppProblem, error) {
	spec, problems := lintApp([]byte(req.compose))
	if len(problems) > 0 {
		return dto.AppImportResult{}, problemsDTO(problems), nil
	}
	if err := s.platformAllows(spec); err != nil {
		return dto.AppImportResult{}, nil, err
	}
	existing, err := s.store.AppByName(spec.Name)
	found := err == nil
	switch {
	case errors.Is(err, approw.ErrNotFound):
	case err != nil:
		return dto.AppImportResult{}, nil, err
	}
	source := req.source
	if source == "" {
		source = approw.SourceImported
	}
	if found {
		if existing.Source == approw.SourceBuiltin && !req.byIndex {
			return dto.AppImportResult{}, nil, builtinApp(spec.Name)
		}
		source = existing.Source
		if err := s.checkDowngrade(existing, spec, req.force, req.actor); err != nil {
			return dto.AppImportResult{}, nil, err
		}
	}
	content := approw.Content{Compose: req.compose, Version: spec.Version, Digest: contentDigest(req.compose), Origin: req.origin, Repository: req.repository}
	if req.instance != "" {
		return s.installInstance(existing, found, spec, content, req.instance)
	}
	var grants []string
	switch {
	case req.autoGrant:
		grants = spec.RiskyCapabilities()
	case req.keepGrants && found:
		grants = keptGrants(existing, spec)
		if missing := missingGrants(spec, grants); len(missing) > 0 {
			return dto.AppImportResult{}, nil, grantsMissingError(spec.Name, missing)
		}
	default:
		if grants, err = importGrants(spec, req.grants); err != nil {
			return dto.AppImportResult{}, nil, err
		}
	}
	app := approw.App{Name: spec.Name, Source: source, Grants: grants, Compose: req.compose, Version: spec.Version,
		Digest: content.Digest, Origin: req.origin, Repository: req.repository}
	put, before, err := s.putApp(app, spec, req.storageMounts)
	if errors.Is(err, approw.ErrSourceConflict) {
		return dto.AppImportResult{}, nil, builtinApp(spec.Name)
	}
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	s.registerImages(spec)
	return s.importResult(spec, put, before)
}

// importResult is what an install did, with the app as it now stands.
func (s *Service) importResult(spec *appspec.Spec, put approw.PutResult, before map[string]approw.Instance) (dto.AppImportResult, []dto.AppProblem, error) {
	stored, err := s.store.AppByName(spec.Name)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	entry, err := s.catalogEntry(stored)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	entry.UpdateAvailable = s.updateAvailable(stored, s.availableIndexes(context.Background()))
	out := dto.AppImportResult{App: entry, Created: put.Created, Recreated: len(put.Bumped),
		RecreatedInstances: recreatedDTO(put, before, spec), RestartInstances: []dto.AppImportInstance{}}
	if !put.Created && !put.Replaced && len(put.Bumped) == 0 {
		out.Notice, out.RestartInstances = unchangedNotice(spec, before)
	}
	return out, nil, nil
}

// platformAllows refuses a file whose x-gpuworks.requires.platform does not
// allow this platform (APP_NEEDS_NEWER_PLATFORM).
func (s *Service) platformAllows(spec *appspec.Spec) error {
	if spec.Requires.Platform != "" && appspec.DevelopmentBuild(s.platform) {
		s.log.Info("a development build satisfies every platform requirement", "app", spec.Name, "version", spec.Version,
			"requires", spec.Requires.Platform, "platform", s.platform)
	}
	return productOf(appindex.PlatformAllows(spec.Name, spec.Version, spec.Requires.Platform, s.platform))
}

// checkDowngrade refuses content below the installed version when the
// installed version's data refuses a downgrade (APP_DOWNGRADE_REFUSED),
// unless the administrator forces it, which is logged for the audit.
func (s *Service) checkDowngrade(existing approw.App, spec *appspec.Spec, force bool, actor string) error {
	if versionKind(existing.Version, spec.Version) != versionDowngrade || !s.dataRefusesDowngrade(existing) {
		return nil
	}
	if force {
		s.log.Warn("app downgrade forced below a version whose data refuses it", "audit", true, "actor", actor,
			"app", spec.Name, "from", existing.Version, "to", spec.Version)
		return nil
	}
	return messages.NewProductError(messages.ErrorAppDowngradeRefused,
		"app "+spec.Name+" "+existing.Version+" keeps data that "+spec.Version+" may not read (x-gpuworks.data.downgrade: refused); force it to install anyway",
		map[string]any{"app": spec.Name, "from": existing.Version, "to": spec.Version})
}

// dataRefusesDowngrade reports whether the installed version's file
// refuses a downgrade of its data; a file that no longer parses refuses
// none.
func (s *Service) dataRefusesDowngrade(existing approw.App) bool {
	current, err := s.specs.parse(existing.Digest, existing.Compose)
	return err == nil && current.RefusesDowngrade()
}

// keptGrants are the app's grants the file still declares.
func keptGrants(app approw.App, spec *appspec.Spec) []string {
	var out []string
	for _, c := range spec.RiskyCapabilities() {
		if app.Granted(c) {
			out = append(out, c)
		}
	}
	return out
}

// missingGrants are the risky capabilities the file declares that grants
// lack, console_origin aside.
func missingGrants(spec *appspec.Spec, grants []string) []string {
	var missing []string
	for _, c := range spec.RiskyCapabilities() {
		if c != appspec.CapConsoleOrigin && !slices.Contains(grants, c) {
			missing = append(missing, c)
		}
	}
	return missing
}

func grantsMissingError(app string, missing []string) error {
	return &grantsMissing{
		ProductError: messages.NewProductError(messages.ErrorAppGrantsMissing,
			"app "+app+" needs these permissions granted: "+strings.Join(missing, ", "),
			map[string]any{"app": app, "missing": strings.Join(missing, ", ")}),
		Missing: missing,
	}
}

// installInstance moves one instance alone to content: the app must be
// installed, the instance one of its, and the data of both the current
// and the new version shared across versions (or none kept); the app's
// grants must already cover what the new version declares, since grants
// are the app's, not an instance's.
func (s *Service) installInstance(existing approw.App, found bool, spec *appspec.Spec, content approw.Content, instanceID string) (dto.AppImportResult, []dto.AppProblem, error) {
	if !found {
		return dto.AppImportResult{}, nil, pinRefused(spec.Name, instanceID, "not_installed")
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	if inst.App != spec.Name {
		return dto.AppImportResult{}, nil, instanceNotFound(instanceID)
	}
	current, err := s.specs.parse(existing.Digest, existing.Compose)
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	if !current.VersionsShareData() || !spec.VersionsShareData() {
		return dto.AppImportResult{}, nil, pinRefused(spec.Name, inst.Name, "data_not_shared")
	}
	if missing := missingGrants(spec, existing.Grants); len(missing) > 0 {
		return dto.AppImportResult{}, nil, grantsMissingError(spec.Name, missing)
	}
	s.placeMu.Lock()
	ports, err := s.contentPorts(spec.Name, spec, []approw.Instance{inst})
	if err != nil {
		s.placeMu.Unlock()
		return dto.AppImportResult{}, nil, err
	}
	put, err := s.store.PutAppInstanceVersion(spec.Name, inst.ID, content, ports)
	s.placeMu.Unlock()
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	s.registerImages(spec)
	return s.importResult(spec, put, map[string]approw.Instance{inst.ID: inst})
}

func pinRefused(app, instance, reason string) error {
	return messages.NewProductError(messages.ErrorAppVersionPinRefused,
		"instance "+instance+" of app "+app+" cannot run another version than the app's ("+reason+"): "+
			"its instances share the app's data directory unless the app declares x-gpuworks.data.shared_across_versions",
		map[string]any{"app": app, "instance": instance, "reason": reason})
}

// registerImages adds the images the file's services run to the image
// catalog (store.RegisterAppImages); a failure is logged, not fatal: the
// app runs whether or not the catalog lists its images.
func (s *Service) registerImages(spec *appspec.Spec) {
	if s.images == nil {
		return
	}
	var images []approw.Image
	for _, img := range appindex.ImagesOf(spec) {
		images = append(images, approw.Image{Ref: img.Ref, Sources: img.Sources})
	}
	if _, err := s.images.RegisterAppImages(spec.Name, images); err != nil {
		s.log.Warn("register app images in the image catalog", "app", spec.Name, "err", err)
	}
}

// productOf turns an index or repository error into a product error with
// the same code and parameters; nil stays nil and any other error is
// returned as it is.
func productOf(err error) error {
	if err == nil {
		return nil
	}
	var ie *appindex.Error
	if errors.As(err, &ie) {
		return messages.NewProductError(ie.Code, ie.Message, paramsOf(ie.Params))
	}
	var re *repoError
	if errors.As(err, &re) {
		return messages.NewProductError(re.Code, re.Message, paramsOf(re.Params))
	}
	return err
}

func paramsOf(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
