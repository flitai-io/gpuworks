package store

import "gorm.io/gorm"

// addAppWorkspaces creates the workspaces of ADR 0153: app_workspaces with
// their argument, environment, label, mount and port rows, the storage
// paths administrators grant apps' workspaces, and the holder of a card
// claim (app_job_run_cards.holder), so job runs and workspaces hold cards
// through one table and one partial unique index. Every existing claim row
// is a job run's. The partial indexes list the waiting workspaces in queue
// order and the running ones with a lifetime, hold a node's host port for
// one workspace port and an entry port for one workspace port. It runs
// again on the shape it made without changing it.
func addAppWorkspaces(db *gorm.DB) error {
	if db.Migrator().HasTable("app_job_run_cards") && !db.Migrator().HasColumn(&AppJobRunCard{}, "Holder") {
		if err := db.Migrator().AddColumn(&AppJobRunCard{}, "Holder"); err != nil {
			return err
		}
	}
	if err := db.AutoMigrate(&AppWorkspace{}, &AppWorkspaceArg{}, &AppWorkspaceEnv{}, &AppWorkspaceLabel{},
		&AppWorkspaceMount{}, &AppWorkspacePort{}, &AppStorageMountGrant{}); err != nil {
		return err
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_app_workspaces_waiting ON app_workspaces(wait_since, id) WHERE state = 'waiting'`,
		`CREATE INDEX IF NOT EXISTS idx_app_workspaces_waiting_node ON app_workspaces(node_id, id) WHERE state = 'waiting'`,
		`CREATE INDEX IF NOT EXISTS idx_app_workspaces_lifetime ON app_workspaces(started_at) WHERE state = 'running' AND max_lifetime_seconds > 0`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_workspace_ports_host ON app_workspace_ports(node_id, host_port) WHERE host_port > 0`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_app_workspace_ports_entry ON app_workspace_ports(entry_port) WHERE entry_port > 0`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
