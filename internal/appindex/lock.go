package appindex

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
)

// Lock pins the apps the server embeds (apps.lock at the repository root):
// where they come from, the serial of that index, and each app's version
// with the digest of its compose file. The embedded index is generated from
// it (make apps-snapshot) and a test holds the two together, so the build
// stays hermetic: it never fetches anything.
type Lock struct {
	// Index is where the apps come from: the apps repository's release
	// index URL, or the path of a local checkout it was built from.
	Index string `json:"index"`
	// Source is the apps repository's commit the snapshot was taken from,
	// when known.
	Source string `json:"source,omitempty"`
	Serial uint64 `json:"serial"`
	// Apps are sorted by name.
	Apps []LockedApp `json:"apps"`
}

// LockedApp is one embedded app's pinned version.
type LockedApp struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	ComposeSHA256 string `json:"compose_sha256"`
}

// ParseLock decodes apps.lock, refusing unknown fields.
func ParseLock(data []byte) (*Lock, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var l Lock
	if err := dec.Decode(&l); err != nil {
		return nil, fail(CodeInvalid, "apps.lock does not read: "+err.Error(), "detail", err.Error())
	}
	for i, a := range l.Apps {
		if i > 0 && strings.Compare(l.Apps[i-1].Name, a.Name) >= 0 {
			return nil, fail(CodeAppOrder, "apps.lock: apps are not sorted by name at "+a.Name, "app", a.Name)
		}
		if a.ComposeSHA256 != "" && !ValidSHA256(a.ComposeSHA256) {
			return nil, fail(CodeInvalid, "apps.lock: "+a.Name+": compose_sha256 is not 64 lower-case hex digits", "detail", "compose_sha256")
		}
	}
	return &l, nil
}

// Names are the locked apps' names.
func (l *Lock) Names() []string {
	out := make([]string, 0, len(l.Apps))
	for _, a := range l.Apps {
		out = append(out, a.Name)
	}
	return out
}

// MarshalLock writes a lock as make apps-snapshot writes it.
func MarshalLock(l *Lock) ([]byte, error) {
	out, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Pin is the snapshot of the locked apps out of the index files of a
// repository: for each locked app the version the lock names (its newest
// version when the lock names none, to pin it the first time), checked
// against the lock's digest when it has one. It returns the snapshot's
// files (one version per app, index.json rewritten with the index's
// serial) and the lock as it now stands.
func Pin(files fs.FS, l *Lock, known []string) (MemFS, *Lock, error) {
	x, err := ParseFiles(files, known)
	if err != nil {
		return nil, nil, err
	}
	snap := &Index{Format: Format, Serial: x.Serial, GeneratedAt: x.GeneratedAt, Apps: []App{}}
	out := MemFS{}
	pinned := &Lock{Index: l.Index, Source: l.Source, Serial: x.Serial, Apps: []LockedApp{}}
	for _, want := range l.Apps {
		app, ok := x.Find(want.Name)
		if !ok {
			return nil, nil, fail(CodeFileMissing, "the index has no app "+want.Name, "path", want.Name)
		}
		v := &app.Versions[0]
		if want.Version != "" {
			if v, ok = app.Find(want.Version); !ok {
				return nil, nil, fail(CodeVersionInvalid, "the index has no "+want.Name+" "+want.Version, "app", want.Name, "version", want.Version)
			}
		}
		if want.ComposeSHA256 != "" && want.Version == v.Version && want.ComposeSHA256 != v.Compose.SHA256 {
			return nil, nil, fail(CodeChecksum, want.Name+" "+v.Version+": the index's compose file is not the one apps.lock pins",
				"path", v.Compose.Path, "want", want.ComposeSHA256, "got", v.Compose.SHA256)
		}
		one := *app
		one.Versions = []Version{*v}
		snap.Apps = append(snap.Apps, one)
		if err := copyIndexFiles(files, &Index{Apps: []App{one}}, out); err != nil {
			return nil, nil, err
		}
		pinned.Apps = append(pinned.Apps, LockedApp{Name: app.Name, Version: v.Version, ComposeSHA256: v.Compose.SHA256})
	}
	slices.SortFunc(snap.Apps, func(a, b App) int { return strings.Compare(a.Name, b.Name) })
	data, err := Marshal(snap)
	if err != nil {
		return nil, nil, err
	}
	out[FileName] = data
	return out, pinned, nil
}

// CheckSnapshot holds an embedded snapshot to its lock: the index verifies
// and lists exactly the locked apps, each at its locked version and digest,
// with the lock's serial.
func CheckSnapshot(files fs.FS, l *Lock, known []string) (*Index, error) {
	x, err := ParseFiles(files, known)
	if err != nil {
		return nil, err
	}
	if x.Serial != l.Serial {
		return nil, fail(CodeInvalid, "the snapshot's serial is not apps.lock's", "detail", "serial")
	}
	if len(x.Apps) != len(l.Apps) {
		return nil, fail(CodeInvalid, "the snapshot does not list exactly the apps apps.lock pins", "detail", "apps")
	}
	for i, a := range x.Apps {
		want := l.Apps[i]
		if a.Name != want.Name || len(a.Versions) != 1 || a.Versions[0].Version != want.Version || a.Versions[0].Compose.SHA256 != want.ComposeSHA256 {
			return nil, fail(CodeInvalid, "the snapshot's "+a.Name+" is not the version apps.lock pins", "detail", a.Name)
		}
	}
	return x, nil
}
