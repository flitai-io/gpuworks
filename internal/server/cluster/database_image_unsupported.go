//go:build !linux || !dqlite

package cluster

import "context"

// ReadSingleDatabaseImage requires the native Linux dqlite implementation.
func ReadSingleDatabaseImage(context.Context, string, string) ([]byte, error) {
	return nil, ErrUnavailable
}
