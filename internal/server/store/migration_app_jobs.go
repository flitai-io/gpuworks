package store

import (
	"time"

	"gorm.io/gorm"
)

// addAppJobRuns creates app_job_runs, the runs of apps' jobs, with their
// parameters and cards, in the shape they had before runs had ranks
// (appJobRunV260, appJobRunCardV260; migration 322 brings them to today's).
// All three are new, so nothing is backfilled. A card is held by one run at
// a time: a partial unique index, created explicitly so the schema does not
// depend on how the ORM renders one; it also serves the ledger's read of a
// node's held cards.
func addAppJobRuns(db *gorm.DB) error {
	if err := db.AutoMigrate(&appJobRunV260{}, &AppJobRunParam{}, &appJobRunCardV260{}); err != nil {
		return err
	}
	return db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_job_run_cards_held ON app_job_run_cards(node_id, gpu_index) WHERE held`).Error
}

// appJobRunV260 is app_job_runs as migration 321 created it.
type appJobRunV260 struct {
	ID            string `gorm:"primaryKey;size:24;index:idx_app_job_runs_instance,priority:3;index:idx_app_job_runs_node,priority:2"`
	InstanceID    string `gorm:"size:16;not null;index:idx_app_job_runs_instance,priority:1"`
	App           string `gorm:"size:40;not null"`
	Job           string `gorm:"size:40;not null"`
	State         string `gorm:"size:16;not null;index:idx_app_job_runs_state"`
	ExitCode      *int
	Code          string    `gorm:"size:64;not null;default:''"`
	Message       string    `gorm:"size:512;not null;default:''"`
	NodeID        uint      `gorm:"not null;index:idx_app_job_runs_node,priority:1"`
	GPUCount      int       `gorm:"column:gpu_count;not null;default:0"`
	Image         string    `gorm:"size:512;not null;default:''"`
	ContentDigest string    `gorm:"size:64;not null;default:''"`
	CreatedAt     time.Time `gorm:"index:idx_app_job_runs_instance,priority:2"`
	StartedAt     *time.Time
	FinishedAt    *time.Time
	UpdatedAt     time.Time
}

func (appJobRunV260) TableName() string { return "app_job_runs" }

// appJobRunCardV260 is app_job_run_cards as migration 321 created it: one
// node per run, so a card was named by its run and index alone.
type appJobRunCardV260 struct {
	RunID    string `gorm:"primaryKey;size:24"`
	GPUIndex int    `gorm:"column:gpu_index;primaryKey;autoIncrement:false"`
	NodeID   uint   `gorm:"not null"`
	Ident    string `gorm:"size:128;not null;default:''"`
	Held     bool   `gorm:"not null;default:false"`
}

func (appJobRunCardV260) TableName() string { return "app_job_run_cards" }

// appJobRunCardV261 is app_job_run_cards as migration 322 rebuilds it,
// under a name of its own until the old table is gone: the rank joins the
// primary key, since two ranks of one run hold cards of the same index on
// their own nodes.
type appJobRunCardV261 struct {
	RunID    string `gorm:"primaryKey;size:24"`
	NodeRank int    `gorm:"column:node_rank;primaryKey;autoIncrement:false;not null;default:0"`
	GPUIndex int    `gorm:"column:gpu_index;primaryKey;autoIncrement:false"`
	NodeID   uint   `gorm:"not null"`
	Ident    string `gorm:"size:128;not null;default:''"`
	Held     bool   `gorm:"not null;default:false"`
}

func (appJobRunCardV261) TableName() string { return "app_job_run_cards_v261" }

// appJobRunRankV261 is app_job_run_ranks as migration 322 created it;
// migration 329 adds the wait, endpoint and progress columns.
type appJobRunRankV261 struct {
	RunID      string `gorm:"primaryKey;size:24;index:idx_app_job_run_ranks_node,priority:2"`
	NodeRank   int    `gorm:"column:node_rank;primaryKey;autoIncrement:false"`
	NodeID     uint   `gorm:"not null;index:idx_app_job_run_ranks_node,priority:1"`
	State      string `gorm:"size:16;not null"`
	ExitCode   *int
	Code       string `gorm:"size:64;not null;default:''"`
	Message    string `gorm:"size:512;not null;default:''"`
	StartedAt  *time.Time
	FinishedAt *time.Time
	UpdatedAt  time.Time
}

func (appJobRunRankV261) TableName() string { return "app_job_run_ranks" }

// addAppJobRunRanks gives job runs ranks (ADR 0146): app_job_run_ranks, one
// row per node of a run; the rank in each card's key; the master port and
// the failed rank on the run, with the partial unique index that holds a
// master port of a node for one run that has not ended. Every existing run
// becomes rank 0 on its node, with the run's own course, and every card
// rank 0's. It runs again on the shape it made without changing it.
func addAppJobRunRanks(db *gorm.DB) error {
	if !db.Migrator().HasTable("app_job_runs") {
		return nil
	}
	for _, field := range []string{"MasterPort", "FailedRank"} {
		if !db.Migrator().HasColumn(&AppJobRun{}, field) {
			if err := db.Migrator().AddColumn(&AppJobRun{}, field); err != nil {
				return err
			}
		}
	}
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_job_runs_master_port ON app_job_runs(node_id, master_port) WHERE master_port > 0 AND finished_at IS NULL`).Error; err != nil {
		return err
	}
	if err := db.AutoMigrate(&appJobRunRankV261{}); err != nil {
		return err
	}
	if !db.Migrator().HasColumn("app_job_run_cards", "node_rank") {
		if err := db.AutoMigrate(&appJobRunCardV261{}); err != nil {
			return err
		}
		for _, stmt := range []string{
			`INSERT INTO app_job_run_cards_v261 (run_id, node_rank, gpu_index, node_id, ident, held)
				SELECT run_id, 0, gpu_index, node_id, ident, held FROM app_job_run_cards`,
			`DROP TABLE app_job_run_cards`,
			`ALTER TABLE app_job_run_cards_v261 RENAME TO app_job_run_cards`,
		} {
			if err := db.Exec(stmt).Error; err != nil {
				return err
			}
		}
	}
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_job_run_cards_held ON app_job_run_cards(node_id, gpu_index) WHERE held`).Error; err != nil {
		return err
	}
	return db.Exec(`INSERT INTO app_job_run_ranks (run_id, node_rank, node_id, state, exit_code, code, message, started_at, finished_at, updated_at)
		SELECT r.id, 0, r.node_id, r.state, r.exit_code, r.code, r.message, r.started_at, r.finished_at, r.updated_at
		FROM app_job_runs r
		WHERE NOT EXISTS (SELECT 1 FROM app_job_run_ranks k WHERE k.run_id = r.id)`).Error
}
