package apps

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"sync"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Built-in apps are the compose files this server binary ships (the
// top-level apps/ tree). The server that owns the store seeds them at start
// (SeedBuiltin); every server knows which names it ships (ShipBuiltin), so
// that a built-in app a newer binary no longer ships, kept for its
// instances, can be deleted once they are gone.

// shippedApps is the names of the built-in apps this binary ships. Until it
// is told (known false), every built-in app counts as shipped.
type shippedApps struct {
	mu    sync.Mutex
	known bool
	names map[string]bool
}

func (s *shippedApps) set(names map[string]bool) {
	s.mu.Lock()
	s.known, s.names = true, names
	s.mu.Unlock()
}

// ships reports whether this binary ships the built-in app name.
func (s *shippedApps) ships(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.known || s.names[name]
}

// builtinFile is one shipped compose file, parsed.
type builtinFile struct {
	file string
	raw  []byte
	spec *appspec.Spec
}

// readBuiltin reads every <dir>/compose.yaml of fsys in name order: the
// files that parse, and why each other one was skipped.
func readBuiltin(fsys fs.FS) ([]builtinFile, []error, error) {
	files, err := fs.Glob(fsys, path.Join("*", appspec.ComposeFile))
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(files)
	var out []builtinFile
	var skipped []error
	for _, file := range files {
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			skipped = append(skipped, fmt.Errorf("%s: %w", file, err))
			continue
		}
		spec, problems := appspec.Parse(raw)
		if len(problems) > 0 {
			skipped = append(skipped, fmt.Errorf("%s: %w", file, unresolved(problems)))
			continue
		}
		out = append(out, builtinFile{file: file, raw: raw, spec: spec})
	}
	return out, skipped, nil
}

// ShipBuiltin records which built-in apps this binary ships without
// installing them: a server that does not seed (it does not own its store)
// still answers which built-in apps can be deleted.
func (s *Service) ShipBuiltin(fsys fs.FS) error {
	files, _, err := readBuiltin(fsys)
	if err != nil {
		return err
	}
	names := map[string]bool{}
	for _, f := range files {
		names[f.spec.Name] = true
	}
	s.shipped.set(names)
	return nil
}

// removable reports whether an installed app can be deleted at all: an
// imported one, or a built-in one this binary no longer ships. Its
// instances are another matter (APP_IN_USE).
func (s *Service) removable(app approw.App) bool {
	return app.Source != approw.SourceBuiltin || !s.shipped.ships(app.Name)
}
