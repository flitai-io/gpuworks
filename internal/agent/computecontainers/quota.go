package computecontainers

import (
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/xfsquota"
	"gpuworks.ai/gpuworks/internal/proto"
)

// quotaProjectBase keeps compute containers' XFS project ids apart from the KV disk
// tier's, which are deployment ids counting up from 1.
const quotaProjectBase = 1 << 30

// quotaTimeout bounds one xfs_quota call: setting a project walks the volume.
const quotaTimeout = 2 * time.Minute

func hostQuota() Quota { return xfsquota.Tool{Timeout: quotaTimeout} }

// projectID is the XFS project of a compute container's data volume.
func projectID(id string) uint32 {
	n, _ := strconv.ParseUint(id[len(id)-12:], 16, 64)
	return uint32(quotaProjectBase + n%quotaProjectBase)
}

// applyQuota holds the data volume to its limit where the filesystem can,
// once per change of limit.
func (w *worker) applyQuota(spec proto.ComputeContainer) {
	for _, mount := range spec.Mounts {
		if !mount.Volume {
			continue
		}
		if w.quotaApplied != nil && *w.quotaApplied == mount.LimitBytes {
			return
		}
		if w.quotaApplied == nil && mount.LimitBytes <= 0 {
			return
		}
		dir, err := w.m.storageDir(mount, false, unknownUser)
		if err != nil {
			return // not there yet: the next step tries again
		}
		limit := max(mount.LimitBytes, 0)
		err = w.m.cfg.Quota.Apply(dir, projectID(w.id), limit)
		w.quotaApplied, w.quota = &limit, err == nil && limit > 0
		if err != nil {
			w.m.log.Info("compute container volume has no project quota", "compute_container", w.id, "dir", dir, "reason", err)
		}
		return
	}
}
