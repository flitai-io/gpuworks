package approw

import (
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// StateJobsOnly is the state of an instance whose app has no resident
// service: it runs no container and is the data location its jobs run
// against. No node reports it; the server sets it.
const StateJobsOnly = "jobs_only"

// JobRunKey is the bus key (on Topic) of a job run's change.
func JobRunKey(id string) string { return "jobrun:" + id }

// Change reasons of a job run on Topic (key JobRunKey).
const (
	ChangeJobRunCreated  = "job_created"  // a run was created: send it to its node
	ChangeJobRunCanceled = "job_canceled" // a cancel was asked for: send it again
	ChangeJobRunDeleted  = "job_deleted"  // a run was deleted: its node removes the container
	ChangeJobRunStatus   = "job_status"   // what its node reported, or a state the server set
)

// MaxFinishedJobRuns is how many finished runs an instance keeps: creating
// a run deletes the older ones, with their parameters, in the same
// transaction.
const MaxFinishedJobRuns = 200

// JobRun is one run of a job: what it ran, where, on which cards, and how it
// ended. ExitCode is nil until the container exited. Code is a failure's
// stable code (proto.ErrorAppJob* or an app code), Message its English
// detail.
type JobRun struct {
	ID         string
	InstanceID string
	App        string
	Job        string
	State      string
	ExitCode   *int
	Code       string
	Message    string
	NodeID     uint
	// GPUCount is how many cards were asked for; Cards are the ones held
	// (the claim), empty once the run has ended.
	GPUCount int
	Cards    []JobCard
	// GPUIndexes are the cards the run was given, kept after the claim is
	// released (what ran where).
	GPUIndexes []int
	// Image is the image it was created with, ContentDigest the sha256 of
	// the app's compose file then: with Params, what ran.
	Image         string
	ContentDigest string
	Params        []JobParam
	CreatedAt     time.Time
	StartedAt     *time.Time
	FinishedAt    *time.Time
	UpdatedAt     time.Time
}

// JobParam is one parameter value a run was given.
type JobParam struct {
	Name  string
	Value string
}

// JobCard is one card of a node a run holds.
type JobCard struct {
	Index int
	Ident string
}

// NewJobRun is what the server decided for a new run.
type NewJobRun struct {
	ID            string
	InstanceID    string
	App           string
	Job           string
	NodeID        uint
	GPUCount      int
	Cards         []JobCard
	Image         string
	ContentDigest string
	Params        []JobParam
}

// JobRunCreated is a created run and the finished runs its creation
// deleted (the instance's retention), each with its node.
type JobRunCreated struct {
	Run    JobRun
	Pruned []PrunedJobRun
}

// PrunedJobRun is a deleted run's ID and node, whose container goes.
type PrunedJobRun struct {
	ID     string
	NodeID uint
}

// JobRunReport is one run's observed state from the node that sent it.
type JobRunReport struct {
	NodeID uint
	Status proto.AppJobRunStatus
}

// NodeCard is one card of a node as job placement sees it: Idle when a
// job may take it now; otherwise Busy says why not (one of the CardBusy*
// reasons).
type NodeCard struct {
	Index       int
	Ident       string
	Name        string
	MemoryBytes int64
	Busy        string
}

// Why a card is not idle (NodeCard.Busy), in the order they are checked.
const (
	// CardBusyUnusable: the card cannot take work (not this node's,
	// unhealthy, stopped by an operator or held by a card holder).
	CardBusyUnusable = "unusable"
	// CardBusyForeign: a process outside the platform uses it.
	CardBusyForeign = "foreign"
	// CardBusyInstance: an instance holds a claim on it, awake or asleep.
	CardBusyInstance = "instance"
	// CardBusyJob: another job run holds it.
	CardBusyJob = "job"
)

// CardClaimError says which card a claim found busy and why.
type CardClaimError struct {
	Index  int
	Reason string // a CardBusy* reason, or "missing" for no such card
}

func (e *CardClaimError) Error() string { return "card is not idle: " + e.Reason }

// Errors of the job run store methods; errors.Is tells them apart.
var (
	// ErrJobRunActive: the run has not ended (a delete of an active run).
	ErrJobRunActive = errors.New("the job run has not ended")
	// ErrInstanceHasActiveRuns: the instance has runs that have not ended.
	ErrInstanceHasActiveRuns = errors.New("the app instance has active job runs")
)
