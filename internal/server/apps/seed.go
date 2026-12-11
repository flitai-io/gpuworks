package apps

import (
	"context"
	"errors"
	"fmt"

	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Built-in apps (ADR 0151) are preinstalled from the index embedded in the
// server binary: one version of each app the platform release ships, pinned
// by apps.lock. The server that owns the store seeds them at start
// (SeedBuiltin); every server reads the embedded index (SetEmbedded) to
// list it as the repository builtin.

// SeedBuiltin preinstalls the embedded index's apps as built-in apps,
// granted every risky capability they declare. An app is installed when it
// is not, unless the embedded apps.lock marks it "preinstall": false: such
// an app is only offered in the repository builtin, on a fresh server and
// on an upgrade alike, and once an administrator installs it from there it
// is a built-in app like the others. One already built-in is raised to the embedded version when that
// version changed since the last start (a platform upgrade), unless an
// administrator already moved it to a higher version; a start with the
// same embedded version leaves it at whatever version the administrator
// chose. An app an administrator uninstalled is not installed again, and an
// app of the same name an administrator imported is left alone. A built-in
// app the embedded index no longer lists is uninstalled unless it still has
// instances: it is kept for them and can be deleted like any app once they
// are gone. The error lists what was skipped.
func (s *Service) SeedBuiltin(ctx context.Context) error {
	embedded := s.embeddedIndex()
	if embedded == nil {
		return errors.New("no embedded app index")
	}
	builtins, err := s.store.AppBuiltins()
	if err != nil {
		return err
	}
	var skipped []error
	shipped := map[string]bool{}
	for _, a := range embedded.Index.Apps {
		shipped[a.Name] = true
		if err := s.seedOne(ctx, embedded.Files, a, builtins[a.Name], s.embeddedPreinstalled(a.Name)); err != nil {
			skipped = append(skipped, fmt.Errorf("built-in app %s: %w", a.Name, err))
		}
	}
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
			s.log.Info("built-in app no longer shipped is kept for its instances", "app", app.Name)
		case err != nil:
			skipped = append(skipped, fmt.Errorf("uninstall built-in app %s: %w", app.Name, err))
		}
	}
	return errors.Join(skipped...)
}

// seedOne preinstalls or raises one embedded app (SeedBuiltin); one not
// preinstalled is only raised, when it is installed as a built-in app.
func (s *Service) seedOne(ctx context.Context, files appindex.MemFS, a appindex.App, seen approw.Builtin, preinstall bool) error {
	if seen.Removed {
		return nil
	}
	v := a.Versions[0]
	existing, err := s.store.AppByName(a.Name)
	found := err == nil
	if err != nil && !errors.Is(err, approw.ErrNotFound) {
		return err
	}
	if !preinstall && (!found || existing.Source != approw.SourceBuiltin) {
		return nil
	}
	if found {
		switch {
		case existing.Source != approw.SourceBuiltin:
			return errors.New("an app of that name was imported by an administrator; it is left alone")
		case seen.SeededDigest == v.Compose.SHA256:
			return nil
		case existing.Digest == v.Compose.SHA256 || versionKind(existing.Version, v.Version) == versionDowngrade:
			return s.store.SetAppBuiltinSeeded(a.Name, v.Version, v.Compose.SHA256)
		}
	}
	compose, err := indexCompose(&apprepo.Loaded{Files: files}, a.Name, v, s.platform)
	if err != nil {
		return err
	}
	_, problems, err := s.install(ctx, installRequest{compose: compose, autoGrant: true, origin: approw.OriginBuiltin,
		source: approw.SourceBuiltin, byIndex: true, actor: "platform"})
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("the compose file has %s; the first: %s %s", problemCount(len(problems)), problems[0].Code, problems[0].Message)
	}
	return s.store.SetAppBuiltinSeeded(a.Name, v.Version, v.Compose.SHA256)
}
