// Package build holds the catalogs distributed with the P800 OAM field build.
package build

import "embed"

// OAM contains the same site profiles that the field kit can export for older installations.
// The Flash profiles depend on site-local images outside the official runner channel.
//
//go:embed inference-templates/kunlun-dsv41/catalog
//go:embed inference-templates/kunlun-oam-qwen06/catalog inference-templates/kunlun-oam-flash-256k/catalog inference-templates/kunlun-oam-docker-vf/catalog
var OAM embed.FS
