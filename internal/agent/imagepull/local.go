package imagepull

import (
	"context"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// FirstLocal returns the first of refs the runtime holds. A failed check
// proves nothing about absence, so the first error is returned alongside
// found=false for the caller to log and treat as absent.
func FirstLocal(ctx context.Context, driver runtime.Driver, refs []string) (ref string, found bool, err error) {
	var firstErr error
	for _, ref := range refs {
		present, err := driver.ImageExists(ctx, ref)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if present {
			return ref, true, nil
		}
	}
	return "", false, firstErr
}
