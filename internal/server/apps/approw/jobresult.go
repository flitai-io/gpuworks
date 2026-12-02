package approw

import (
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// JobRankResult is what one rank of a run reported of its result file
// (docs/reference/app-format.md "Result file"), as the server took it:
// the file when it was valid (Result), or why it was refused (Problem).
// Consistent says the file's verdict agrees with the rank's exit code
// (appspec.VerdictConsistent); the exit code stays the run's verdict
// either way. A listing's summary carries the verdict and headline only.
type JobRankResult struct {
	Rank       int
	NodeID     uint
	Result     *appspec.JobResult
	Consistent bool
	Problem    *appspec.ResultProblem
	CreatedAt  time.Time
}

// ResultFor returns the result of rank, if it reported one.
func (r JobRun) ResultFor(rank int) (JobRankResult, bool) {
	for _, res := range r.Results {
		if res.Rank == rank {
			return res, true
		}
	}
	return JobRankResult{}, false
}

// NodeGPUCheck is one check a run reported about a card of a node: the
// node read model of results.
type NodeGPUCheck struct {
	RunID      string
	InstanceID string
	App        string
	Job        string
	GPUIndex   int
	RecordedAt time.Time
	Check      appspec.ResultCheck
}
