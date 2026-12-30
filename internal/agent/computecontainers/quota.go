package computecontainers

import (
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/xfsquota"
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
