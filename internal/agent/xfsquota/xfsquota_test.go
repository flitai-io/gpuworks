package xfsquota

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// /proc/self/mounts escapes a space in a path; the mount point handed to
// xfs_quota has to be the real one.
func TestMountPointDecodesEscapedPaths(t *testing.T) {
	table := "/dev/sdb /srv/my\\040data xfs rw,prjquota 0 0\n"
	point, ok := MountPoint(strings.NewReader(table), "/srv/my data/kv")
	if !ok || point != "/srv/my data" {
		t.Fatalf("MountPoint() = %q, %v", point, ok)
	}
}

func TestApplyFailures(t *testing.T) {
	ran := 0
	tool := Tool{
		FilesystemType: func(string) (int64, error) { return SuperMagic, nil },
		MountTable: func() (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("/dev/sdb /srv xfs rw,prjquota 0 0\n")), nil
		},
		Binary: func() (string, error) { return "xfs_quota", nil },
		Run:    func(string, []string) (string, error) { ran++; return "denied", errors.New("exit status 1") },
	}
	if err := tool.Apply("/srv/a", 7, 1); !errors.Is(err, ErrRefused) {
		t.Fatalf("refusal = %v", err)
	}
	// A blank in the path would split xfs_quota's command: never run.
	if err := tool.Apply("/srv/a b", 7, 1); err == nil || ran != 1 {
		t.Fatalf("path with a blank: err %v, %d runs", err, ran)
	}
}
