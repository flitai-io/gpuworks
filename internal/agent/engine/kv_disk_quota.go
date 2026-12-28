// kv_disk_quota.go is the belt to the sweeper's braces. The sweeper only
// reacts, once every half minute; an XFS project quota refuses the write that
// would exceed the limit in the first place. It is strictly a bonus - the
// conditions for it are rare enough that the sweeper has to be correct on its
// own - so every unmet precondition is one log line and nothing else.

package engine

import (
	"errors"
	"io"
	"log/slog"

	"gpuworks.ai/gpuworks/internal/agent/xfsquota"
)

// xfsSuperMagic identifies an XFS filesystem in statfs(2).
const xfsSuperMagic = xfsquota.SuperMagic

// The four facts the quota depends on, each replaceable in a test: what
// filesystem the directory is on, what the kernel says is mounted where, where
// the tool is, and what running it does. Nil reads the host (xfsquota.Tool).
var (
	kvDiskFilesystemType func(string) (int64, error)
	kvDiskMountTable     func() (io.ReadCloser, error)
	kvDiskQuotaBinary    func() (string, error)
	kvDiskRunQuota       func(string, []string) (string, error)
)

// applyKVDiskProjectQuota asks XFS to enforce limit on dir as a project quota,
// using the deployment id as the project id.
func applyKVDiskProjectQuota(log *slog.Logger, dir string, deploymentID uint, limit int64) {
	tool := xfsquota.Tool{FilesystemType: kvDiskFilesystemType, MountTable: kvDiskMountTable, Binary: kvDiskQuotaBinary, Run: kvDiskRunQuota}
	if err := tool.Apply(dir, uint32(deploymentID), limit); err != nil {
		reason := err.Error()
		if errors.Is(err, xfsquota.ErrRefused) {
			reason = "xfs_quota was refused"
		}
		log.Info("KV disk tier: no XFS project quota; the sweeper enforces the limit", "dir", dir, "reason", reason, "err", err)
		return
	}
	log.Info("KV disk tier: XFS project quota applied", "dir", dir, "project", deploymentID, "limit_bytes", limit)
}
