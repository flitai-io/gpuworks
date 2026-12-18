//go:build !linux || !dqlite

package cluster

import "context"

func migrateSingleDatabaseAddress(context.Context, string, uint64, string, *HelperAccount) (string, func(), error) {
	return "", nil, ErrUnavailable
}
