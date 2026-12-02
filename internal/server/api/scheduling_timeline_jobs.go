package api

import (
	"sort"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Job runs on the residency timeline: a card a job run of an app held is
// occupied for that time, like a card an inference instance held. Their
// segments are listed raw (state job_run), never folded into a card's
// summary, the newest jobRunSegmentsPerCard of them per card; the
// deployments' figures do not count them.

// TimelineStateJobRun is the state of a segment a job run held.
const TimelineStateJobRun = "job_run"

// jobRunSegmentsPerCard bounds the job-run segments one card lists.
const jobRunSegmentsPerCard = 50

// addJobRunSegments appends the segments of the job runs that held the
// cards in [from, to] to the lanes already filled.
func addJobRunSegments(cards map[uint]map[int]*timelineCard, runs []store.JobRunResidency, from, to time.Time) {
	perCard := map[*timelineCard][]dto.TimelineSegment{}
	for _, run := range runs {
		start := run.From
		if start.Before(from) {
			start = from
		}
		end := to
		if run.To != nil && run.To.Before(to) {
			end = *run.To
		}
		if !end.After(start) {
			continue
		}
		ref := &dto.TimelineJobRun{ID: run.RunID, App: run.App, Job: run.Job, Title: run.App + " / " + run.Job, Link: "/tasks/job-runs/" + run.RunID}
		for _, index := range run.GPUs {
			card := cards[run.NodeID][index]
			if card == nil {
				continue
			}
			perCard[card] = append(perCard[card], dto.TimelineSegment{
				Instance: run.InstanceName, State: TimelineStateJobRun, From: start.UTC(), To: end.UTC(), JobRun: ref,
			})
		}
	}
	for card, segs := range perCard {
		sort.SliceStable(segs, func(i, j int) bool { return segs[i].From.After(segs[j].From) })
		if len(segs) > jobRunSegmentsPerCard {
			segs = segs[:jobRunSegmentsPerCard]
		}
		merged := append(append([]dto.TimelineSegment{}, card.out.Segments...), segs...)
		sort.SliceStable(merged, func(i, j int) bool { return merged[i].From.Before(merged[j].From) })
		card.out.Segments = merged
	}
}

// withoutJobRunRefs is a timeline whose job-run segments do not name their
// runs, for a user who is not an administrator (apps are administrators'):
// the cards still show as held. The cached answer is not changed.
func withoutJobRunRefs(in dto.SchedulingTimeline) dto.SchedulingTimeline {
	out := in
	out.Nodes = make([]dto.TimelineNode, len(in.Nodes))
	for i, node := range in.Nodes {
		out.Nodes[i] = node
		out.Nodes[i].GPUs = make([]dto.TimelineGPU, len(node.GPUs))
		for j, gpu := range node.GPUs {
			out.Nodes[i].GPUs[j] = gpu
			has := false
			for _, seg := range gpu.Segments {
				if seg.JobRun != nil {
					has = true
					break
				}
			}
			if !has {
				continue
			}
			segs := make([]dto.TimelineSegment, len(gpu.Segments))
			for k, seg := range gpu.Segments {
				seg.JobRun, seg.Instance = nil, segInstance(seg)
				segs[k] = seg
			}
			out.Nodes[i].GPUs[j].Segments = segs
		}
	}
	return out
}

func segInstance(seg dto.TimelineSegment) string {
	if seg.State == TimelineStateJobRun {
		return ""
	}
	return seg.Instance
}
