package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/server/imagecatalog/pullref"
)

func runVerifyTemplateImages() int {
	images, err := builtinTemplateImages()
	if err != nil {
		fatal(err)
	}
	report := verifyTemplateImages(context.Background(), images, newVerifier(nil, nil))
	for _, problem := range report.Problems {
		fmt.Fprintln(os.Stderr, "FAIL", problem)
	}
	fmt.Printf("checked %d template image references, %d problems\n", report.Refs, len(report.Problems))
	if len(report.Problems) != 0 {
		return 1
	}
	return 0
}

// Template sources may include third-party images outside the release manifest.
// Resolve them anonymously without pulling any layer data.
func verifyTemplateImages(ctx context.Context, images [][]string, v *verifier) verifyReport {
	seen := map[string]bool{}
	var refs []string
	for _, sources := range images {
		for _, ref := range sources {
			key := pullref.RefKey(ref)
			if key != "" && !seen[key] {
				seen[key] = true
				refs = append(refs, ref)
			}
		}
	}
	slices.Sort(refs)
	problems := make([]string, len(refs))
	var wg sync.WaitGroup
	for i, ref := range refs {
		wg.Go(func() {
			host, repo, reference, err := splitRef(ref)
			if err == nil {
				var digest string
				digest, err = v.resolve(ctx, host, repo, reference)
				if err == nil && strings.Contains(ref, "@") && digest != reference {
					err = fmt.Errorf("registry returned digest %q instead of %q", digest, reference)
				}
			}
			if err != nil {
				problems[i] = fmt.Sprintf("%s: %v", ref, err)
			}
		})
	}
	wg.Wait()
	return verifyReport{Refs: len(refs), Problems: slices.DeleteFunc(problems, func(s string) bool { return s == "" })}
}
