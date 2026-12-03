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
	// ChangeJobRunRanks: every rank's node needs the run's body again (the
	// ranks may start, or a rank failed and the others are to stop).
	ChangeJobRunRanks = "job_ranks"
)

// Retention of an instance's runs: creating a run deletes, in the same
// transaction, the finished runs beyond the newest MaxFinishedJobRuns,
// whole groups at a time (a group straddling the limit is kept whole, and
// a group with a run that has not ended is never deleted), oldest first,
// and keeps at most MaxJobRunsPerInstance runs whatever their groups.
const (
	MaxFinishedJobRuns    = 200
	MaxJobRunsPerInstance = 2000
)

// How a run was created (JobRun.CreatedVia).
const (
	CreatedViaConsole = "console" // the management API: the console, a tool
	CreatedViaApp     = "app"     // the instance's own app, through the platform API
)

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
	// Ranks are the run's ranks in rank order, one per node (one for a
	// single-node run): NodeID, GPUCount, Cards and GPUIndexes above are
	// rank 0's. MasterPort is the port held on rank 0's node for the
	// ranks' rendezvous while the run has not ended (0 for a single-node
	// run). FailedRank is the rank whose failure failed the run (Code,
	// Message and ExitCode are that rank's), nil when none failed.
	Ranks      []JobRank
	MasterPort int
	FailedRank *int
	// CreatedVia is how it was created (CreatedVia*); CreatedBy the account
	// that asked (0: none known: an app that forwarded no user). Group is
	// the run group it was created in ("" for none).
	CreatedVia string
	CreatedBy  uint
	Group      string
	// Results are the result files its ranks wrote, in rank order; read
	// only where asked for (a run's own read, a listing's summary).
	Results []JobRankResult
	// WaitDeadline is when a run created with a wait gives up waiting (nil
	// for one created without); it waits while its State is waiting, since
	// CreatedAt. CancelGraceSeconds is its job's grace between SIGTERM and
	// SIGKILL when it was created.
	WaitDeadline       *time.Time
	CancelGraceSeconds int
}

// Waiting reports whether the run waits for its cards.
func (r JobRun) Waiting() bool { return r.State == proto.AppJobWaiting }

// MultiNode reports whether the run spans several nodes.
func (r JobRun) MultiNode() bool { return len(r.Ranks) > 1 }

// RankOn returns the run's rank on node, if it has one there.
func (r JobRun) RankOn(nodeID uint) (JobRank, bool) {
	for _, rank := range r.Ranks {
		if rank.NodeID == nodeID {
			return rank, true
		}
	}
	return JobRank{}, false
}

// NodeIDs are the nodes of the run's ranks, in rank order.
func (r JobRun) NodeIDs() []uint {
	out := make([]uint, 0, len(r.Ranks))
	for _, rank := range r.Ranks {
		out = append(out, rank.NodeID)
	}
	if len(out) == 0 && r.NodeID != 0 {
		out = append(out, r.NodeID)
	}
	return out
}

// JobRank is one rank of a run: the node it runs on, the cards it was
// given (Cards while they are held), and its own course as its node
// reported it (or as the server ended it).
type JobRank struct {
	Rank       int
	NodeID     uint
	State      string
	ExitCode   *int
	Code       string
	Message    string
	GPUIndexes []int
	Cards      []JobCard
	StartedAt  *time.Time
	FinishedAt *time.Time
	// Rule is how a waiting rank picks its cards (nil: it names them, as
	// GPUIndexes). EndpointPort is the run's node-local endpoint on the
	// rank's node (0: none). Progress is the latest its job wrote, nil
	// while none; Models the models its model parameters named.
	Rule         *CardRule
	EndpointPort int
	Progress     *JobProgress
	Models       []JobModel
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
	// CreatedVia, CreatedBy and Group are JobRun's.
	CreatedVia    string
	CreatedBy     uint
	Group         string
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
	// Ranks, when there are more than one, are the run's nodes and cards in
	// rank order; NodeID and Cards are then ignored. MasterPort is the port
	// held on rank 0's node for the rendezvous.
	Ranks      []NewJobRank
	MasterPort int
	// WaitDeadline, when set, lets the run wait for its cards until then:
	// cards that are busy (or too few idle) store it waiting, holding
	// nothing (no cards, ports or models), instead of refusing it.
	WaitDeadline *time.Time
	// CancelGraceSeconds is the job's declared cancel grace.
	CancelGraceSeconds int
}

// NewJobRank is one rank of a new run: its node and the cards it claims,
// named (Cards) or by a rule resolved inside the claiming transaction
// (Rule). Cards the job cannot use are refused or left out: those of
// another vendor than Vendors (empty: any) and those with less memory than
// MinMemoryBytes. EndpointPort is the port of the run's node-local
// endpoint held on the rank's node (0: none); Models the models its model
// parameters name, resolved on its node.
type NewJobRank struct {
	NodeID         uint
	Cards          []JobCard
	Rule           *CardRule
	Vendors        []string
	MinMemoryBytes int64
	EndpointPort   int
	Models         []JobModel
}

// Card rules (CardRule.Kind).
const (
	// CardRuleAllIdle: every idle card of the node the job can use, at
	// least Min.
	CardRuleAllIdle = "all_idle"
	// CardRuleCount: the Count lowest-index idle cards the job can use.
	CardRuleCount = "count"
)

// CardRule picks a rank's cards from its node's idle ones when the run is
// claimed. Equalize (all_idle only) trims every rank of the run to the
// smallest rank's count, lowest indexes kept; without it ranks that resolve
// to different counts are refused (*RankCardsMismatchError).
type CardRule struct {
	Kind     string
	Count    int
	Min      int
	Equalize bool
}

// JobRunFilter narrows job runs. A page of the cluster's runs (GET
// /api/v1/app-job-runs) reads every field: each list left empty keeps every
// value; Group keeps one run group ("" any); NodeID keeps the runs with a
// rank on that node; Before is the last run of the previous page; Limit the
// rows to read. An instance's runs (its own paging) read Group and States
// only.
type JobRunFilter struct {
	Apps      []string
	Instances []string
	Jobs      []string
	States    []string
	Group     string
	NodeID    uint
	Before    string
	Limit     int
	// FullResults reads each run's result files whole, checks included
	// (include=result), instead of the verdict and headline alone.
	FullResults bool
}

// JobRunCreated is a created run and the finished runs its creation
// deleted (the instance's retention), each with its node.
type JobRunCreated struct {
	Run    JobRun
	Pruned []PrunedJobRun
}

// PrunedJobRun is a deleted run's ID and the nodes of its ranks, whose
// containers go. NodeID is rank 0's.
type PrunedJobRun struct {
	ID      string
	NodeID  uint
	NodeIDs []uint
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
	Vendor      string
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
	// Rank is the rank that asked for the card, NodeID its node.
	Rank   int
	NodeID uint
}

func (e *CardClaimError) Error() string { return "card is not idle: " + e.Reason }

// Why a named card cannot be claimed besides being busy.
const (
	CardMissing = "missing" // the node has no such card
	CardVendor  = "vendor"  // its vendor is not one the job runs on
	CardMemory  = "memory"  // it has less memory than the job needs
)

// CardsShortError says a rank's rule found fewer usable idle cards on its
// node than it needs.
type CardsShortError struct {
	Rank   int
	NodeID uint
	Want   int
	Idle   int
}

func (e *CardsShortError) Error() string { return "too few idle cards" }

// RankCardsMismatchError says a rank's cards, as resolved, are not as many
// as rank 0's.
type RankCardsMismatchError struct {
	Rank  int
	Given int
	Want  int
}

func (e *RankCardsMismatchError) Error() string { return "ranks hold different numbers of cards" }

// JobRunGroup summarizes the runs of one group of an instance: how many are
// in each state and when the first and the last were created and the last
// one finished (nil while none has).
type JobRunGroup struct {
	Name         string
	Counts       map[string]int
	FirstCreated time.Time
	LastCreated  time.Time
	LastFinished *time.Time
	// Verdicts counts the group's ended runs by their result's verdict
	// (appspec.Verdict*); a run that reported no result is not counted.
	Verdicts map[string]int
	// RunIDs are the IDs of the group's runs, oldest first: a waiter on the
	// group tells its runs' changes on the bus from other runs' by them.
	RunIDs []string
}

// Errors of the job run store methods; errors.Is tells them apart.
var (
	// ErrJobRunActive: the run has not ended (a delete of an active run).
	ErrJobRunActive = errors.New("the job run has not ended")
	// ErrInstanceHasActiveRuns: the instance has runs that have not ended.
	ErrInstanceHasActiveRuns = errors.New("the app instance has active job runs")
	// ErrMasterPortTaken: another run that has not ended holds the master
	// port on that node.
	ErrMasterPortTaken = errors.New("the master port is held by another job run")
)
