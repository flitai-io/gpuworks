package store

import "time"

// AppJobRun is one run of an app's job (approw.JobRun): which instance's
// data it ran against, where, how it ended. Its parameters and its cards are
// rows of their own (AppJobRunParam, AppJobRunCard).
type AppJobRun struct {
	ID string `gorm:"primaryKey;size:24;index:idx_app_job_runs_instance,priority:3;index:idx_app_job_runs_node,priority:2"` // "jobrun-" + 12 hex
	// InstanceID with CreatedAt and ID: an instance's runs newest first, and
	// its retention, without a sort (idx_app_job_runs_instance).
	InstanceID string `gorm:"size:16;not null;index:idx_app_job_runs_instance,priority:1"`
	App        string `gorm:"size:40;not null"`
	Job        string `gorm:"size:40;not null"`
	// State is proto.AppJob*; the index serves the sweep of runs that have
	// not ended, a few rows among the kept ones.
	State string `gorm:"size:16;not null;index"`
	// ExitCode is the container's exit code; NULL until it exited.
	ExitCode *int
	// Code is a failure's stable code (proto.ErrorAppJob* or an app code),
	// Message its English detail. The failure's parameters are the typed
	// columns ExitCode and NodeID.
	Code    string `gorm:"size:64;not null;default:''"`
	Message string `gorm:"size:512;not null;default:''"`
	// NodeID with ID: the node's runs (its desired state) by index.
	NodeID   uint `gorm:"not null;index:idx_app_job_runs_node,priority:1"`
	GPUCount int  `gorm:"column:gpu_count;not null;default:0"`
	// Image is the image the run was created with and ContentDigest the
	// sha256 (hex) of the app's compose file then; with the parameters they
	// say what ran.
	Image         string    `gorm:"size:512;not null;default:''"`
	ContentDigest string    `gorm:"size:64;not null;default:''"`
	CreatedAt     time.Time `gorm:"index:idx_app_job_runs_instance,priority:2"`
	StartedAt     *time.Time
	FinishedAt    *time.Time
	UpdatedAt     time.Time
}

// AppJobRunParam is one parameter value a run was given.
type AppJobRunParam struct {
	RunID string `gorm:"primaryKey;size:24"`
	Name  string `gorm:"primaryKey;size:64"`
	Value string `gorm:"size:1024;not null;default:''"`
}

// AppJobRunCard is one card a run was given. Held while the run has not
// ended: a held card is one no other run and no instance may take, which the
// partial unique index on (node_id, gpu_index) WHERE held enforces in the
// database, so two runs racing for a card cannot both commit. An ended run
// keeps its rows, not held, as the record of where it ran.
type AppJobRunCard struct {
	RunID    string `gorm:"primaryKey;size:24"`
	GPUIndex int    `gorm:"column:gpu_index;primaryKey;autoIncrement:false"`
	NodeID   uint   `gorm:"not null"`
	// Ident is the card's hardware identity (accelerator.CardIdent), "" when
	// the node reports none.
	Ident string `gorm:"size:128;not null;default:''"`
	Held  bool   `gorm:"not null;default:false"`
}
