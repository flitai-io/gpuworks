package store

import "gorm.io/gorm"

// addPDGPUReservations creates the pd_gpu_reservations table and indexes
// (migration 357, ADR 0159). Raw frozen DDL so future struct changes never
// retroactively mutate this migration.
func addPDGPUReservations(db *gorm.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS pd_gpu_reservations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			deployment_id INTEGER NOT NULL,
			role TEXT NOT NULL,
			node_id INTEGER NOT NULL,
			gpu_index INTEGER NOT NULL,
			expires_at DATETIME NOT NULL,
			freed_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_pd_gpu_res_card ON pd_gpu_reservations(node_id, gpu_index)`,
		`CREATE INDEX IF NOT EXISTS idx_pd_gpu_res_dep_role ON pd_gpu_reservations(deployment_id, role)`,
		`CREATE INDEX IF NOT EXISTS idx_pd_gpu_res_expires ON pd_gpu_reservations(expires_at)`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
