package apps

import (
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Why a node or a card cannot take a run of a job for its cards' sake
// (dto.AppJobNodeOption.Reason, dto.AppJobCard.Reason).
const (
	jobNodeVendor = "vendor"
	jobNodeMemory = "memory"
)

// cardIneligible says why a job cannot use card ("" when it can): the
// vendors it runs on, the memory it needs (x-gpuworks.job.gpus). The claim
// checks the same (store.cardUsable) inside its transaction.
func cardIneligible(req appspec.GPURequest, card approw.NodeCard) string {
	switch {
	case !req.AcceptsVendor(card.Vendor):
		return jobNodeVendor
	case req.MinMemoryGiB > 0 && card.MemoryBytes < req.MinMemoryBytes():
		return jobNodeMemory
	}
	return ""
}

// jobCardOptions are a node's idle cards as the form offers them, each
// eligible for the job or not, and why the node cannot take a run for its
// cards' sake ("" when it can): too few eligible idle cards, because none is
// of a vendor the job runs on (vendor), because too few have its memory
// (memory), or else (cards).
func jobCardOptions(req appspec.GPURequest, cards []approw.NodeCard) ([]dto.AppJobCard, string) {
	out := []dto.AppJobCard{}
	eligible, ofVendor := 0, 0
	for _, c := range cards {
		if c.Busy != "" {
			continue
		}
		reason := cardIneligible(req, c)
		if reason != jobNodeVendor {
			ofVendor++
		}
		if reason == "" {
			eligible++
		}
		out = append(out, dto.AppJobCard{Index: c.Index, Name: c.Name, MemoryBytes: c.MemoryBytes, Eligible: reason == "", Reason: reason})
	}
	switch {
	case eligible >= req.Min:
		return out, ""
	case len(req.Vendors) > 0 && ofVendor == 0 && len(out) > 0:
		return out, jobNodeVendor
	case req.MinMemoryGiB > 0 && ofVendor > eligible:
		return out, jobNodeMemory
	}
	return out, jobNodeCards
}
