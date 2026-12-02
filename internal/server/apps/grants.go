package apps

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Permissions (docs/how-to/run-apps.md "Approving an app's permissions"):
// an app file declares capabilities (appspec.Capabilities), and an
// administrator grants the risky ones item by item when importing it. An
// app runs with what it declares and is granted: console_origin not granted
// only means the app gets an entry port; any other risky capability it
// declares must be granted for the import to succeed. Every enforcement
// point (the entry mode, the gateway, calls, the sandbox, the platform API,
// privileged containers) asks allowed, never the file alone.

// allowed reports whether the app declares capability and was granted it.
func allowed(app approw.App, spec *appspec.Spec, capability string) bool {
	return spec.Declares(capability) && app.Granted(capability)
}

// ungranted are the risky capabilities the app declares and was not
// granted, console_origin aside (which only changes its entry mode).
func ungranted(app approw.App, spec *appspec.Spec) []string {
	var out []string
	for _, c := range spec.RiskyCapabilities() {
		if c != appspec.CapConsoleOrigin && !app.Granted(c) {
			out = append(out, c)
		}
	}
	return out
}

// grantMissing refuses what needs a capability the app declares but was
// not granted (APP_GRANT_MISSING).
func grantMissing(app, capability string) error {
	return messages.NewProductError(messages.ErrorAppGrantMissing,
		"app "+app+" was not granted "+capability+"; import it again and grant it", map[string]any{"app": app, "capability": capability})
}

// requireGrants refuses an app that declares a risky capability it was not
// granted: a container is never started without what its file needs.
func requireGrants(app approw.App, spec *appspec.Spec) error {
	if missing := ungranted(app, spec); len(missing) > 0 {
		return grantMissing(app.Name, missing[0])
	}
	return nil
}

// grantsMissing is an import refused for risky capabilities the request
// did not grant: 409 with each one.
type grantsMissing struct {
	*messages.ProductError
	Missing []string
}

func (e *grantsMissing) Unwrap() error { return e.ProductError }

// MissingGrants are the capabilities the refusal lists, for the response
// body.
func (e *grantsMissing) MissingGrants() []string { return e.Missing }

// importGrants checks the grants of an import against the file: every name
// a capability the file declares (else APP_GRANT_INVALID, reason unknown or
// undeclared), every risky capability but console_origin among them (else
// APP_GRANTS_MISSING). It returns what the app is granted: the risky ones
// granted, in name order.
func importGrants(spec *appspec.Spec, grants []string) ([]string, error) {
	var out []string
	for _, name := range grants {
		reason := ""
		switch {
		case !appspec.KnownCapability(name):
			reason = "unknown"
		case !spec.Declares(name):
			reason = "undeclared"
		}
		if reason != "" {
			return nil, messages.NewProductError(messages.ErrorAppGrantInvalid,
				"cannot grant "+name+" ("+reason+")", map[string]any{"capability": name, "reason": reason})
		}
		if appspec.RiskyCapability(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	var missing []string
	for _, c := range spec.RiskyCapabilities() {
		if c != appspec.CapConsoleOrigin && !slices.Contains(out, c) {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, &grantsMissing{
			ProductError: messages.NewProductError(messages.ErrorAppGrantsMissing,
				"app "+spec.Name+" needs these permissions granted: "+strings.Join(missing, ", "),
				map[string]any{"app": spec.Name, "missing": strings.Join(missing, ", ")}),
			Missing: missing,
		}
	}
	return out, nil
}

// capabilitiesDTO lists what the app declares with whether it is granted:
// a risky capability by the app's grant, an informational one always (it
// needs no approval).
func capabilitiesDTO(spec *appspec.Spec, granted func(string) bool) []dto.AppCapability {
	out := []dto.AppCapability{}
	for _, c := range spec.Capabilities() {
		out = append(out, dto.AppCapability{Name: c.Name, Risky: c.Risky, Granted: !c.Risky || granted(c.Name)})
	}
	return out
}

// Preview says what installing a file would do, changing nothing: a file
// imported by hand, or a version a repository offers (req.Repository).
// It lists the file's problems (the same as the install's), the app it
// names with its version, the capabilities it declares with their current
// grants (none for an app not installed), the risky ones the install would
// have to grant anew, the change of the app's version (and whether the
// installed version's data refuses it), and what would happen to each
// existing instance, or to req.Instance alone (the install's rules: new
// content restarts every instance that runs a container, an instance
// without the storage new content needs blocks the install). A file whose
// platform requirement this platform does not meet is refused as the
// install refuses it.
func (s *Service) Preview(ctx context.Context, req dto.AppImportPreviewRequest) (dto.AppImportPreview, error) {
	out := dto.AppImportPreview{Problems: []dto.AppProblem{}, Capabilities: []dto.AppCapability{},
		Changes: dto.AppImportChanges{CapabilitiesAdded: []string{}, Instances: []dto.AppImportInstanceEffect{}}}
	compose, byIndex := req.Compose, req.Repository != ""
	var changelog *dto.AppText
	if byIndex {
		loaded, v, err := s.indexVersion(ctx, req.Repository, req.App, req.Version)
		if err != nil {
			return dto.AppImportPreview{}, err
		}
		if compose, err = indexCompose(loaded, req.App, v, s.platform); err != nil {
			return dto.AppImportPreview{}, err
		}
		changelog = &dto.AppText{EN: v.Changelog.EN, ZH: v.Changelog.ZH}
	}
	spec, problems := lintApp([]byte(compose))
	if len(problems) > 0 {
		out.Problems = problemsDTO(problems)
		return out, nil
	}
	if err := s.platformAllows(spec); err != nil {
		return dto.AppImportPreview{}, err
	}
	out.Valid = true
	out.App = dto.AppPreviewApp{Name: spec.Name, Title: text(spec.Title), Description: text(spec.Description),
		Version: spec.Version, Requires: spec.Requires.Platform, Changelog: changelog}
	installed, err := s.store.AppByName(spec.Name)
	switch {
	case errors.Is(err, approw.ErrNotFound):
		out.Changes.New = true
		installed = approw.App{}
	case err != nil:
		return dto.AppImportPreview{}, err
	}
	out.Capabilities = capabilitiesDTO(spec, installed.Granted)
	for _, c := range spec.RiskyCapabilities() {
		if !installed.Granted(c) {
			out.Changes.CapabilitiesAdded = append(out.Changes.CapabilitiesAdded, c)
		}
	}
	if out.Changes.New {
		return out, nil
	}
	if installed.Source == approw.SourceBuiltin && !byIndex {
		return out, builtinApp(spec.Name)
	}
	out.Changes.Version = s.versionChange(installed, spec)
	digest := contentDigest(compose)
	out.Changes.Unchanged = installed.Digest == digest
	instances, err := s.store.AppInstancesOfApp(spec.Name)
	if err != nil {
		return dto.AppImportPreview{}, err
	}
	for _, inst := range instances {
		if req.Instance != "" && inst.ID != req.Instance {
			continue
		}
		runs := installed.Digest
		if inst.VersionID != installed.VersionID {
			if v, err := s.store.AppVersionByID(inst.VersionID); err == nil {
				runs = v.Digest
			}
		}
		effect := dto.AppImportInstanceEffect{ID: inst.ID, Name: inst.Name, Effect: effectNone, Lacks: []string{}}
		switch {
		case spec.Data != nil && inst.StorageID == 0:
			effect.Effect, effect.Lacks = effectBlocked, []string{lackStorage}
		case runs != digest && spec.Resident() != nil:
			effect.Effect = effectRestart
		}
		out.Changes.Instances = append(out.Changes.Instances, effect)
	}
	if req.Instance != "" {
		if len(out.Changes.Instances) == 0 {
			return dto.AppImportPreview{}, instanceNotFound(req.Instance)
		}
		out.Changes.Unchanged = out.Changes.Instances[0].Effect == effectNone
	}
	sort.Slice(out.Changes.Instances, func(i, j int) bool { return out.Changes.Instances[i].Name < out.Changes.Instances[j].Name })
	return out, nil
}

// What an import does to an instance (dto.AppImportInstanceEffect.Effect).
const (
	effectRestart = "restart"
	effectNone    = "none"
	effectBlocked = "blocked"
)

// SetGrants changes what an installed, imported app is granted without
// uploading its file again: the import of the stored file with these
// grants, through the same checks (a grant the file does not declare, a
// risky one left out) and the same rules (a changed grant set gives every
// instance a new generation; an unchanged one changes nothing). A built-in
// app is granted what it declares by the platform (APP_BUILTIN).
func (s *Service) SetGrants(ctx context.Context, name string, grants []string) (dto.AppImportResult, []dto.AppProblem, error) {
	app, err := s.store.AppByName(name)
	if errors.Is(err, approw.ErrNotFound) {
		return dto.AppImportResult{}, nil, notInstalled(name)
	}
	if err != nil {
		return dto.AppImportResult{}, nil, err
	}
	if app.Source == approw.SourceBuiltin {
		return dto.AppImportResult{}, nil, builtinApp(name)
	}
	if grants == nil {
		grants = []string{}
	}
	return s.install(ctx, installRequest{compose: app.Compose, grants: grants, origin: app.Origin, repository: app.Repository,
		byIndex: app.Origin == approw.OriginIndex})
}
