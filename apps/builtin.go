// Package apps holds the first-party apps: each directory is one app, its
// compose.yaml and the code of its image, which runs without the platform
// (see each app's README.md). This package is only the compose files the
// server ships as built-in apps; the server seeds them at start. It imports
// nothing from the platform, and the platform imports nothing else from
// this tree.
package apps

import (
	"embed"
	"io/fs"
)

// builtin is the compose file of every app the server ships. Adding an app
// is one more <name>/compose.yaml here.
//
//go:embed gpu-burn/compose.yaml
//go:embed comm-test/compose.yaml
//go:embed evalscope/compose.yaml
var builtin embed.FS

// Builtin is the apps the server ships, one <name>/compose.yaml each.
func Builtin() fs.FS { return builtin }
