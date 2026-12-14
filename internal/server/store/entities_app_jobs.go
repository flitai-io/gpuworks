package store

import "time"

// AppJobRun is one run of an app's job (approw.JobRun): which instance's
// data it ran against, where, how it ended. Its parameters, its ranks (one
// per node) and its cards are rows of their own (AppJobRunParam,
// AppJobRunRank, AppJobRunCard).
//
// Ownership: platform.
type AppJobRun struct {
	ID string `gorm:"primaryKey;size:24;index:idx_app_job_runs_instance,priority:3;index:idx_app_job_runs_node,priority:2;index:idx_app_job_runs_group,priority:4"` // "jobrun-" + 12 hex
	// InstanceID with CreatedAt and ID: an instance's runs newest first, and
	// its retention, without a sort (idx_app_job_runs_instance).
	InstanceID string `gorm:"size:16;not null;index:idx_app_job_runs_instance,priority:1;index:idx_app_job_runs_group,priority:1"`
	App        string `gorm:"size:40;not null"`
	Job        string `gorm:"size:40;not null"`
	// State is proto.AppJob*, the run's as a whole (its ranks' states are
	// their own rows'); the index serves the sweep of runs that have not
	// ended, a few rows among the kept ones.
	State string `gorm:"size:16;not null;index"`
	// ExitCode is the exit code of the rank whose failure failed the run,
	// else rank 0's; NULL until it exited.
	ExitCode *int
	// Code is a failure's stable code (proto.ErrorAppJob* or an app code),
	// Message its English detail: the failure of rank FailedRank. The
	// failure's parameters are the typed columns ExitCode, FailedRank and
	// that rank's node.
	Code    string `gorm:"size:64;not null;default:''"`
	Message string `gorm:"size:512;not null;default:''"`
	// NodeID is rank 0's node and GPUCount the cards each rank holds. With
	// ID, NodeID also indexes rank 0's runs (idx_app_job_runs_node); a
	// node's desired state reads its ranks (idx_app_job_run_ranks_node).
	NodeID   uint `gorm:"not null;index:idx_app_job_runs_node,priority:1"`
	GPUCount int  `gorm:"column:gpu_count;not null;default:0"`
	// MasterPort is the port of rank 0's node the ranks of a multi-node run
	// meet at (MASTER_PORT), 0 for a single-node run. It is held while the
	// run has not ended: the partial unique index gives a port of a node to
	// one such run at a time, and an ended run's port is free again.
	MasterPort int `gorm:"not null;default:0"`
	// FailedRank is the rank whose failure failed the run (the first to
	// fail); NULL while none has.
	FailedRank *int
	// CreatedVia is how the run was created (approw.CreatedVia*) and
	// CreatedBy the account that asked (users.id; 0 when none is known: an
	// app that forwarded no user's identity).
	CreatedVia string `gorm:"size:16;not null;default:'console'"`
	CreatedBy  uint   `gorm:"not null;default:0"`
	// GroupName is the run group the run was created in ("" for none);
	// with InstanceID, CreatedAt and ID it lists one group of an instance
	// newest first without a sort (idx_app_job_runs_group).
	GroupName string `gorm:"size:63;not null;default:'';index:idx_app_job_runs_group,priority:2"`
	// Image is the image the run was created with and ContentDigest the
	// sha256 (hex) of the app's compose file then; with the parameters they
	// say what ran.
	Image         string    `gorm:"size:512;not null;default:''"`
	ContentDigest string    `gorm:"size:64;not null;default:''"`
	CreatedAt     time.Time `gorm:"index:idx_app_job_runs_instance,priority:2;index:idx_app_job_runs_group,priority:3"`
	// StartedAt is when every rank was first seen running; FinishedAt when
	// the last rank ended.
	StartedAt  *time.Time
	FinishedAt *time.Time
	UpdatedAt  time.Time
	// WaitDeadline is when a run created with a wait gives up waiting for
	// its cards (proto.ErrorAppJobWaitTimeout); NULL for a run created
	// without one. A run waits while its state is waiting, since its
	// CreatedAt; the partial index idx_app_job_runs_waiting lists the
	// waiting runs oldest first.
	WaitDeadline *time.Time
	// CancelGraceSeconds is the grace between SIGTERM and SIGKILL its job
	// declared when the run was created (the app may be imported again).
	CancelGraceSeconds int `gorm:"not null;default:30"`
}

// AppJobRunParam is one parameter value a run was given.
//
// Ownership: platform.
type AppJobRunParam struct {
	RunID string `gorm:"primaryKey;size:24"`
	Name  string `gorm:"primaryKey;size:64"`
	Value string `gorm:"size:1024;not null;default:''"`
}

// AppJobRunRank is one rank of a run: the container its node runs for it
// and how that container's course went, as the node reported it (or as the
// server ended it). A single-node run has rank 0 only. A node holds at most
// one rank of a run, so a node's report of a run names its rank.
//
// Ownership: platform.
type AppJobRunRank struct {
	RunID string `gorm:"primaryKey;size:24;index:idx_app_job_run_ranks_node,priority:2"`
	// NodeRank is the rank, 0 the master (NODE_RANK).
	NodeRank int `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	// NodeID with RunID: a node's ranks (its desired state) by index.
	NodeID uint `gorm:"not null;index:idx_app_job_run_ranks_node,priority:1"`
	// State is proto.AppJob* as the node reported it.
	State string `gorm:"size:16;not null"`
	// ExitCode is the container's; NULL until it exited. Code and Message
	// are the rank's failure (stable code, English detail).
	ExitCode   *int
	Code       string `gorm:"size:64;not null;default:''"`
	Message    string `gorm:"size:512;not null;default:''"`
	StartedAt  *time.Time
	FinishedAt *time.Time
	UpdatedAt  time.Time
	// Rule, RuleCount and RuleEqualize are how a waiting rank picks its
	// cards when its turn comes (approw.CardRule*; "" when it names them,
	// as rows of app_job_run_cards that are not held).
	Rule         string `gorm:"size:16;not null;default:''"`
	RuleCount    int    `gorm:"not null;default:0"`
	RuleEqualize bool   `gorm:"not null;default:false"`
	// EndpointPort is the port of the run's node-local endpoint on the
	// rank's node (0: none), held while the rank has not ended: the
	// partial unique index idx_app_job_run_ranks_endpoint gives a port of a
	// node to one such rank at a time.
	EndpointPort int `gorm:"not null;default:0"`
	// The latest progress the rank's job wrote (appspec.JobProgress; no
	// history): ProgressAt is when it was taken, NULL while it wrote none.
	// Its metrics are rows of app_job_run_progress_metrics.
	ProgressStep       *int64
	ProgressTotal      *int64
	ProgressETASeconds *int64 `gorm:"column:progress_eta_seconds"`
	ProgressMessageEN  string `gorm:"column:progress_message_en;size:128;not null;default:''"`
	ProgressMessageZH  string `gorm:"column:progress_message_zh;size:128;not null;default:''"`
	ProgressAt         *time.Time
}

// AppJobRunProgressMetric is one metric of a rank's latest progress, in
// the order the job wrote them (Seq).
//
// Ownership: platform.
type AppJobRunProgressMetric struct {
	RunID    string  `gorm:"primaryKey;size:24"`
	NodeRank int     `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	Seq      int     `gorm:"primaryKey;autoIncrement:false"`
	Name     string  `gorm:"size:128;not null"`
	Value    float64 `gorm:"not null"`
	Unit     string  `gorm:"size:128;not null;default:''"`
}

// AppJobRunModel is the model one model parameter of a run named, as the
// rank's node reads it: the model (ModelID; ModelName as it was then), the
// host directory resolved on that node and the revision of its files
// there ("" when the model store has none). The record of what ran: kept
// when the model is deleted.
//
// Ownership: platform.
type AppJobRunModel struct {
	RunID     string `gorm:"primaryKey;size:24"`
	NodeRank  int    `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	Param     string `gorm:"primaryKey;size:64"`
	ModelID   uint   `gorm:"not null;index"`
	ModelName string `gorm:"size:255;not null;default:''"`
	HostPath  string `gorm:"size:512;not null;default:''"`
	Revision  string `gorm:"size:64;not null;default:''"`
}

// AppJobRunCard is one card a rank of a run was given, or a workspace holds
// (Holder; ADR 0154). Held while the run has not ended (or the workspace
// runs): a held card is one no other holder and no instance may take,
// which the partial unique index on (node_id, gpu_index) WHERE held
// enforces in the database, so two runs racing for a card cannot both
// commit. An ended run keeps its rows, not held, as the record of where it
// ran.
//
// Ownership: platform.
type AppJobRunCard struct {
	RunID string `gorm:"primaryKey;size:24"`
	// NodeRank is the rank that holds the card.
	NodeRank int  `gorm:"column:node_rank;primaryKey;autoIncrement:false;not null;default:0"`
	GPUIndex int  `gorm:"column:gpu_index;primaryKey;autoIncrement:false"`
	NodeID   uint `gorm:"not null"`
	// Ident is the card's hardware identity (accelerator.CardIdent), "" when
	// the node reports none.
	Ident string `gorm:"size:128;not null;default:''"`
	Held  bool   `gorm:"not null;default:false"`
	// Holder is who holds the card (approw.Holder*): a job run, whose
	// rank NodeRank it is, or a workspace (RunID is then the workspace's
	// ID and NodeRank 0). One claim table for both, so the partial unique
	// index on held cards refuses a second holder of either kind.
	Holder string `gorm:"size:16;not null;default:'job_run'"`
}
