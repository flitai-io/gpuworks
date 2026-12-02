package store

import "time"

// The result files of job runs (docs/reference/app-format.md "Result
// file", appspec.JobResult), one per rank that wrote one, in typed rows:
// the result itself, its checks, and each check's parameters and metrics.
// They are deleted with their run and kept as long as it is.

// AppJobRunResult is what one rank of a run reported of its result file:
// the verdict and the headline when the file was valid, or why it was
// refused (Problem, a appspec.Result* reason, and ProblemPath, the field at
// fault).
//
// Ownership: platform.
type AppJobRunResult struct {
	RunID    string `gorm:"primaryKey;size:24"`
	NodeRank int    `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	NodeID   uint   `gorm:"not null"`
	// Verdict is appspec.Verdict*, "" when the file was refused.
	Verdict string `gorm:"size:8;not null;default:''"`
	// Consistent: the verdict agrees with the rank's exit code
	// (appspec.VerdictConsistent).
	Consistent bool `gorm:"not null;default:true"`
	// The headline: shown when HeadlineValue is not NULL.
	HeadlineLabelEN string   `gorm:"column:headline_label_en;size:256;not null;default:''"`
	HeadlineLabelZH string   `gorm:"column:headline_label_zh;size:256;not null;default:''"`
	HeadlineValue   *float64 `gorm:"column:headline_value"`
	HeadlineUnit    string   `gorm:"size:256;not null;default:''"`
	Problem         string   `gorm:"size:16;not null;default:''"`
	ProblemPath     string   `gorm:"size:256;not null;default:''"`
	CreatedAt       time.Time
}

// AppJobRunCheck is one check of a rank's result file, in the file's order
// (Seq). NodeID with CreatedAt serves the node read model: the latest
// checks about each card of a node (idx_app_job_run_checks_node).
//
// Ownership: platform.
type AppJobRunCheck struct {
	RunID    string `gorm:"primaryKey;size:24"`
	NodeRank int    `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	Seq      int    `gorm:"primaryKey;autoIncrement:false"`
	NodeID   uint   `gorm:"not null;index:idx_app_job_run_checks_node,priority:1"`
	CheckID  string `gorm:"size:256;not null"`
	// Status is one of the five proto.Check* values.
	Status string `gorm:"size:8;not null"`
	// EntityKind is appspec.Entity* ("" when the check names none);
	// GPUIndex the host device index of a card, NULL when it names none.
	EntityKind string    `gorm:"size:8;not null;default:''"`
	GPUIndex   *int      `gorm:"column:gpu_index"`
	Code       string    `gorm:"size:256;not null;default:''"`
	TitleEN    string    `gorm:"column:title_en;size:256;not null;default:''"`
	TitleZH    string    `gorm:"column:title_zh;size:256;not null;default:''"`
	CreatedAt  time.Time `gorm:"index:idx_app_job_run_checks_node,priority:2"`
}

// Kinds of an AppJobRunCheckValue.
const (
	checkValueParam  = "param"
	checkValueMetric = "metric"
)

// AppJobRunCheckValue is one parameter of a check's code (Kind param: Name
// and Text) or one of its metrics (Kind metric: Name, Number and Unit), in
// the file's order within its kind (Seq).
//
// Ownership: platform.
type AppJobRunCheckValue struct {
	RunID    string   `gorm:"primaryKey;size:24"`
	NodeRank int      `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	CheckSeq int      `gorm:"primaryKey;autoIncrement:false"`
	Kind     string   `gorm:"primaryKey;size:8"`
	Seq      int      `gorm:"primaryKey;autoIncrement:false"`
	Name     string   `gorm:"size:256;not null"`
	Text     string   `gorm:"size:256;not null;default:''"`
	Number   *float64 `gorm:"column:number"`
	Unit     string   `gorm:"size:256;not null;default:''"`
}
