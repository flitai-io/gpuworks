package approw

import (
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// Waiting runs (ADR 0153): a run created with a wait whose cards are not
// available is stored waiting, holding nothing; the server claims for the
// waiting runs, oldest first, whenever cards may have been freed. A card is
// queued for a run when an earlier waiting run wants it: one that names it,
// or one that picks by rule on its node (a rule wants every card of the
// node). A queued card is busy (CardBusyQueued) to every later claim, a run
// created without a wait included, so a later run never takes cards an
// earlier waiting run wants; runs that want other cards are not held up.

// Caps on waiting runs: per instance and on the whole platform. Past them a
// run that would wait is refused (*WaitLimitError).
const (
	MaxWaitingRunsPerInstance = 32
	MaxWaitingRuns            = 1000
)

// Bounds of a wait (dto.AppJobRunWait.TimeoutSeconds).
const (
	MinWaitSeconds = 1
	MaxWaitSeconds = 86400
	// DefaultWaitSeconds is the wait a run form starts with.
	DefaultWaitSeconds = 3600
)

// CardBusyQueued: an earlier waiting run wants the card.
const CardBusyQueued = "queued"

// Scopes of a WaitLimitError.
const (
	WaitScopeInstance = "instance"
	WaitScopePlatform = "platform"
)

// WaitLimitError refuses a run that would wait past a cap: Scope says which
// (WaitScope*), Limit the cap.
type WaitLimitError struct {
	Scope string
	Limit int
}

func (e *WaitLimitError) Error() string { return "too many waiting job runs (" + e.Scope + ")" }

// ErrNotWaiting: the run is no longer waiting (claimed, canceled, ended).
var ErrNotWaiting = errors.New("the job run is not waiting")

// JobModel is the model one model parameter of a rank names: the model,
// its name then, the host directory its node reads and the revision of its
// files there ("" when unknown).
type JobModel struct {
	Param    string
	ModelID  uint
	Name     string
	HostPath string
	Revision string
}

// JobProgress is a rank's latest progress, as the job wrote it, and when
// the server took it.
type JobProgress struct {
	appspec.JobProgress
	UpdatedAt time.Time
}

// ModelPresence says whether a model's files are readable on a node, and
// where: Ready with the host path and revision, or why not (Reason, the
// model store's location reason).
type ModelPresence struct {
	ModelID  uint
	Name     string
	Ready    bool
	HostPath string
	Revision string
	Reason   string
}

// Model is what apps need of a platform model: a job's model parameter
// picks one, and an app registers its own.
type Model struct {
	ID            uint
	Name          string
	SourceID      string
	AppInstanceID string
	AppJobRunID   string
	CreatedAt     time.Time
}

// ModelInUseError refuses deleting a model deployments name.
type ModelInUseError struct {
	Deployments int
}

func (e *ModelInUseError) Error() string { return "the model is named by deployments" }
