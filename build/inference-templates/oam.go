// Package fieldtemplates holds the catalogs distributed with the P800 OAM field build.
package fieldtemplates

import "embed"

// OAM contains the same site profiles that the field kit can export for older installations.
// The Flash profiles depend on site-local images outside the official runner channel.
//
//go:embed kunlun-oam-qwen06/catalog kunlun-oam-flash-256k/catalog kunlun-oam-docker-vf/catalog
var OAM embed.FS
