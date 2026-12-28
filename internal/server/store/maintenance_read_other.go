//go:build !linux || !dqlite

package store

import "context"

func openReplicatedMaintenanceRead(_ context.Context, path string, _ OpenOptions) (*Store, error) {
	return nil, &ReplicatedDatabaseError{Path: path}
}
