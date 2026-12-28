//go:build linux && dqlite

package store

import (
	"errors"
	"fmt"
	"testing"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"
)

func TestNetworkWriteErrorMapsDqliteUniqueConstraint(t *testing.T) {
	for _, err := range []error{
		dqlitedriver.Error{Code: sqliteConstraintUnique, Message: "UNIQUE constraint failed: networks.name"},
		fmt.Errorf("insert network: %w", dqlitedriver.Error{Code: sqliteConstraintUnique, Message: "UNIQUE constraint failed"}),
	} {
		if got := networkWriteError(err); !errors.Is(got, ErrNetworkNameTaken) {
			t.Fatalf("networkWriteError(%v) = %v, want ErrNetworkNameTaken", err, got)
		}
	}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"generic_constraint", dqlitedriver.Error{Code: 19, Message: "constraint failed"}},
		{"primary_key", dqlitedriver.Error{Code: 1555, Message: "UNIQUE constraint failed: networks.id"}},
		{"not_null", dqlitedriver.Error{Code: 1299, Message: "NOT NULL constraint failed"}},
		{"check", dqlitedriver.Error{Code: 275, Message: "CHECK constraint failed"}},
		{"foreign_key", dqlitedriver.Error{Code: 787, Message: "FOREIGN KEY constraint failed"}},
		{"corrupt", dqlitedriver.Error{Code: 11, Message: "database disk image is malformed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := networkWriteError(tc.err)
			if errors.Is(got, ErrNetworkNameTaken) || !errors.Is(got, tc.err) {
				t.Fatalf("networkWriteError(%v) = %v, want original error", tc.err, got)
			}
		})
	}
}
