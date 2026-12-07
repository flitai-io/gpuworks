package main

import (
	"strings"
	"testing"
)

func TestTemplateOnlyReleaseRequiresAnOwnerAndMatchingDigests(t *testing.T) {
	digest := "sha256:" + strings.Repeat("1", 64)
	listed := false
	item := matrixItem{ID: "cuda13.0-h20-sglang0.5.23", Revision: "r2", Builder: "prebuilt", Artifact: "registry.example/runner@" + digest, TemplateOnly: "model/profile", Catalog: &listed}
	tag := item.ID + "-" + item.Revision
	owner := templateRunnerRef{item.TemplateOnly, tag, digest, true}
	mirror := templateRunnerRef{item.TemplateOnly, tag, digest, false}
	general := templateRunnerRef{"other/general", "cuda13.0-sglang0.5.21-r2", "", true}
	pins, err := runnerPins([]matrixItem{item}, []templateRunnerRef{owner, mirror, general})
	if err != nil || len(pins) != 1 || !pins[general.tag] {
		t.Fatalf("general catalog pins = %v, %v", pins, err)
	}
	for name, refs := range map[string][]templateRunnerRef{
		"unrelated mirror": {owner, {item.TemplateOnly, "", digest, false}},
		"missing primary":  {mirror},
		"other model":      {owner, {"other/spec", tag, digest, false}},
		"mutable mirror":   {owner, {item.TemplateOnly, tag, "", false}},
		"different digest": {owner, {item.TemplateOnly, tag, "sha256:" + strings.Repeat("2", 64), false}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := runnerPins([]matrixItem{item}, refs); err == nil {
				t.Fatal("accepted invalid template-only reference")
			}
		})
	}
	for name, alter := range map[string]func(*matrixItem){
		"recipe":          func(i *matrixItem) { i.Builder = "buildx" },
		"manual":          func(i *matrixItem) { i.ManualOnly = true },
		"catalog":         func(i *matrixItem) { listed := true; i.Catalog = &listed },
		"default catalog": func(i *matrixItem) { i.Catalog = nil },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := item
			alter(&invalid)
			if _, err := runnerPins([]matrixItem{invalid}, []templateRunnerRef{owner}); err == nil {
				t.Fatal("accepted conflicting release policy")
			}
		})
	}
	other := item
	other.TemplateOnly = ""
	if _, err := runnerPins([]matrixItem{other, item}, []templateRunnerRef{owner}); err == nil {
		t.Fatal("accepted a general and scoped release with the same tag")
	}

}
