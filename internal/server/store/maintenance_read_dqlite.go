//go:build linux && dqlite

package store

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

func openReplicatedMaintenanceRead(ctx context.Context, path string, o OpenOptions) (*Store, error) {
	st, err := openMaintenanceReplica(ctx, path, bus.New(), o, runtimeOpenRead)
	if err != nil {
		return nil, err
	}
	if err := enableReadOnlyAudit(st, o.Audit); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	return st, nil
}
