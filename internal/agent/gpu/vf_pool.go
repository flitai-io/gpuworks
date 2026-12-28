package gpu

import (
	"context"

	"gpuworks.ai/gpuworks/internal/proto"
)

// VFPoolManager is an optional host capability. A successful change includes
// confirmation by a fresh inventory, never just a successful sysfs write.
type VFPoolManager interface {
	VFPoolSupported(driver string) bool
	ChangeVFPool(context.Context, proto.VFPoolChange, func(string) bool) (proto.VFPoolResult, error)
}
