//go:build linux && dqlite

package store

import (
	"errors"
	"fmt"
	"testing"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// TestUniqueConstraintHelpersMapOnlyDqlite2067 verifies that the shared
// isUniqueConstraint helper and all domain write-error mappers match strictly
// dqlite's extended SQLITE_CONSTRAINT_UNIQUE (2067) and NEVER match generic 19
// or non-unique constraints (PRIMARY KEY 1555, NOT NULL 1299, CHECK 275,
// FOREIGN KEY 787).
func TestUniqueConstraintHelpersMapOnlyDqlite2067(t *testing.T) {
	uniqueErrs := []error{
		dqlitedriver.Error{Code: sqliteConstraintUnique, Message: "UNIQUE constraint failed"},
		fmt.Errorf("insert row: %w", dqlitedriver.Error{Code: sqliteConstraintUnique, Message: "UNIQUE constraint failed"}),
	}
	nonUniqueCases := []struct {
		name string
		err  error
	}{
		{"generic_constraint_19", dqlitedriver.Error{Code: 19, Message: "constraint failed"}},
		{"primary_key_1555", dqlitedriver.Error{Code: 1555, Message: "UNIQUE constraint failed: id"}},
		{"not_null_1299", dqlitedriver.Error{Code: 1299, Message: "NOT NULL constraint failed"}},
		{"check_275", dqlitedriver.Error{Code: 275, Message: "CHECK constraint failed"}},
		{"foreign_key_787", dqlitedriver.Error{Code: 787, Message: "FOREIGN KEY constraint failed"}},
		{"corrupt_11", dqlitedriver.Error{Code: 11, Message: "database disk image is malformed"}},
	}

	for _, err := range uniqueErrs {
		if !isUniqueConstraint(err) {
			t.Fatalf("isUniqueConstraint(%v) = false, want true", err)
		}
		if got := identityWriteError(err); !errors.Is(got, ErrIdentityTaken) {
			t.Fatalf("identityWriteError(%v) = %v, want ErrIdentityTaken", err, got)
		}
		var pullErr *PullSettingError
		if got := syncGroupWriteError(err); !errors.As(got, &pullErr) || pullErr.Reason != "name_duplicate" {
			t.Fatalf("syncGroupWriteError(%v) = %v, want name_duplicate", err, got)
		}
		if got := kubeClusterWriteError(err); !errors.Is(got, ErrKubeClusterNameTaken) {
			t.Fatalf("kubeClusterWriteError(%v) = %v, want ErrKubeClusterNameTaken", err, got)
		}
		var hostErr *PullSettingError
		if got := sourceCredentialWriteError("ghcr.io", err); !errors.As(got, &hostErr) || hostErr.Field != "host" {
			t.Fatalf("sourceCredentialWriteError(%v) = %v, want host PullSettingError", err, got)
		}
		if got := sharedDirWriteError(err); !errors.Is(got, ccrow.ErrNameTaken) {
			t.Fatalf("sharedDirWriteError(%v) = %v, want ccrow.ErrNameTaken", err, got)
		}
		if got := storageWriteError("s1", err); !errors.Is(got, ErrStorageNameTaken) {
			t.Fatalf("storageWriteError(%v) = %v, want ErrStorageNameTaken", err, got)
		}
		if got := priorityClassWriteError(err); !errors.Is(got, ErrPriorityClassExists) {
			t.Fatalf("priorityClassWriteError(%v) = %v, want ErrPriorityClassExists", err, got)
		}
		if got := slurmClusterWriteError(err); !errors.Is(got, ErrSlurmClusterNameTaken) {
			t.Fatalf("slurmClusterWriteError(%v) = %v, want ErrSlurmClusterNameTaken", err, got)
		}
		if got := tenantWriteError(err); !errors.Is(got, ErrTenantSlugTaken) {
			t.Fatalf("tenantWriteError(%v) = %v, want ErrTenantSlugTaken", err, got)
		}
		if got := computeContainerVolumeWriteError(err); !errors.Is(got, ccrow.ErrNameTaken) {
			t.Fatalf("computeContainerVolumeWriteError(%v) = %v, want ccrow.ErrNameTaken", err, got)
		}
		if got := sshKeyWriteError(err); !errors.Is(got, sshkeys.ErrTaken) {
			t.Fatalf("sshKeyWriteError(%v) = %v, want sshkeys.ErrTaken", err, got)
		}
		var pe *messages.ProductError
		if got := clusterAdmissionMemberIDWriteError("42", err); !errors.As(got, &pe) || pe.Code() != messages.ErrorClusterAdmissionMemberIDInUse {
			t.Fatalf("clusterAdmissionMemberIDWriteError(%v) = %v, want %s", err, got, messages.ErrorClusterAdmissionMemberIDInUse)
		}
	}

	for _, tc := range nonUniqueCases {
		t.Run(tc.name, func(t *testing.T) {
			if isUniqueConstraint(tc.err) {
				t.Fatalf("isUniqueConstraint(%v) = true, want false", tc.err)
			}
			for _, check := range []struct {
				label string
				got   error
			}{
				{"identityWriteError", identityWriteError(tc.err)},
				{"syncGroupWriteError", syncGroupWriteError(tc.err)},
				{"kubeClusterWriteError", kubeClusterWriteError(tc.err)},
				{"sourceCredentialWriteError", sourceCredentialWriteError("ghcr.io", tc.err)},
				{"sharedDirWriteError", sharedDirWriteError(tc.err)},
				{"storageWriteError", storageWriteError("s1", tc.err)},
				{"priorityClassWriteError", priorityClassWriteError(tc.err)},
				{"slurmClusterWriteError", slurmClusterWriteError(tc.err)},
				{"tenantWriteError", tenantWriteError(tc.err)},
				{"computeContainerVolumeWriteError", computeContainerVolumeWriteError(tc.err)},
				{"sshKeyWriteError", sshKeyWriteError(tc.err)},
				{"clusterAdmissionMemberIDWriteError", clusterAdmissionMemberIDWriteError("42", tc.err)},
			} {
				if !errors.Is(check.got, tc.err) {
					t.Errorf("%s(%v) = %v, want original error", check.label, tc.err, check.got)
				}
			}
		})
	}
}
