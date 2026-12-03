package store

import "gorm.io/gorm"

// addAppWorkspaceSSHUser records the user a workspace's ssh command logs in
// as (app_workspaces.ssh_user), which its create request may name. Every
// existing workspace logs in as root, as its command did before. It runs
// again on the shape it made without changing it.
func addAppWorkspaceSSHUser(db *gorm.DB) error {
	if !db.Migrator().HasTable(&AppWorkspace{}) || db.Migrator().HasColumn(&AppWorkspace{}, "SSHUser") {
		return nil
	}
	return db.Migrator().AddColumn(&AppWorkspace{}, "SSHUser")
}
