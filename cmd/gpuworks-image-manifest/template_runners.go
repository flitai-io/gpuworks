package main

import (
	"fmt"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
)

type templateRunnerRef struct {
	owner, tag, digest string
	primary            bool
}

var builtinRunnerRefs = sync.OnceValues(func() ([]templateRunnerRef, error) {
	catalog, err := seed.Catalog()
	if err != nil {
		return nil, err
	}
	repos := append([]string{DefaultRegistry, "docker.io/" + DefaultRegistry}, publishedRegistries...)
	var refs []templateRunnerRef
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			for i, ref := range append([]string{spec.Image}, spec.ImageSources...) {
				name, digest, _ := strings.Cut(ref, "@")
				var tag string
				for _, repo := range repos {
					if value, ok := strings.CutPrefix(name, repo+":"); ok {
						tag = value
						break
					}
				}
				refs = append(refs, templateRunnerRef{model.ModelID + "/" + spec.Name, tag, digest, i == 0})
			}
		}
	}
	return refs, nil
})

func catalogTemplatePins(items []matrixItem) (map[string]bool, error) {
	refs, err := builtinRunnerRefs()
	if err != nil {
		return nil, err
	}
	return runnerPins(items, refs)
}

// General releases referenced by a template must remain in the image catalog.
// A template-only prebuilt is distributed by the same matrix, but is offered
// by its owning template. Check its primary reference and every runner mirror.
func runnerPins(items []matrixItem, refs []templateRunnerRef) (map[string]bool, error) {
	scoped := map[string]matrixItem{}
	byOwner := map[string]string{}
	seen := map[string]bool{}
	for _, item := range items {
		tag := item.ID + "-" + item.Revision
		if seen[tag] && (item.TemplateOnly != "" || scoped[tag].TemplateOnly != "") {
			return nil, fmt.Errorf("%s: conflicting declarations for template-only release", tag)
		}
		seen[tag] = true
		if item.TemplateOnly == "" {
			continue
		}
		if item.Builder != "prebuilt" || item.Catalog == nil || *item.Catalog || item.ManualOnly {
			return nil, fmt.Errorf("%s: template_only requires builder: prebuilt and catalog: false, and is incompatible with manual_only", tag)
		}
		if other, exists := byOwner[item.TemplateOnly]; exists {
			return nil, fmt.Errorf("%s: both %s and %s claim this template", item.TemplateOnly, other, tag)
		}
		scoped[tag] = item
		byOwner[item.TemplateOnly] = tag
	}
	pins := map[string]bool{}
	primary := map[string]bool{}
	for _, ref := range refs {
		if want, ok := byOwner[ref.owner]; ok && ref.tag != want {
			return nil, fmt.Errorf("%s: every image source must name %s", ref.owner, want)
		}
		if ref.tag == "" {
			continue
		}
		item, ok := scoped[ref.tag]
		if !ok {
			pins[ref.tag] = true
			continue
		}
		_, digest, _ := strings.Cut(item.Artifact, "@")
		if ref.owner != item.TemplateOnly || ref.digest == "" || ref.digest != digest {
			return nil, fmt.Errorf("%s: %s must be pinned to artifact %s by %s", ref.owner, ref.tag, item.Artifact, item.TemplateOnly)
		}
		if ref.primary {
			primary[ref.tag] = true
		}
	}
	for tag, item := range scoped {
		if !primary[tag] {
			return nil, fmt.Errorf("%s: missing primary reference from %s", tag, item.TemplateOnly)
		}
	}
	return pins, nil
}
