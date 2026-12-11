// Package appsnapshot is the app index embedded in the server (ADR 0151):
// one version of each built-in app, generated from the apps repository by
// `make apps-snapshot` and pinned by apps.lock at the repository root. The
// files below index/ are generated and committed, so a build never fetches
// anything; a test holds them to the lock. index/apps.lock is the lock's
// copy, which says which apps are preinstalled: the server preinstalls
// those at start, offers the others ("preinstall": false) only, and lists
// the index as the repository builtin.
package appsnapshot

import (
	"embed"
	"io/fs"
)

//go:embed all:index
var files embed.FS

// FS is the embedded index: index.json and the compose file of each
// version it lists.
func FS() fs.FS {
	sub, err := fs.Sub(files, "index")
	if err != nil {
		panic(err) // the directory is embedded above
	}
	return sub
}
