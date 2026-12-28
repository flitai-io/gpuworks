package store

import "gorm.io/gorm"

// Migration 341 creates the tables of compute containers (ADR 0173). The DDL
// is frozen: a later shape change is its own migration.

var computeContainerSchema = []string{
	"CREATE TABLE IF NOT EXISTS `compute_containers` (`id` text NOT NULL,`tenant_id` integer NOT NULL,`user_id` integer NOT NULL,`name` text NOT NULL," +
		"`node_id` integer NOT NULL,`template` text NOT NULL,`desired` text NOT NULL,`state` text NOT NULL,`code` text NOT NULL,`message` text NOT NULL," +
		"`generation` integer NOT NULL,`binding` integer NOT NULL,`start_seq` integer NOT NULL,`created` numeric NOT NULL," +
		"`image` text NOT NULL,`volume_id` text NOT NULL,`ssh_user` text NOT NULL,`web_password_hash` text NOT NULL," +
		"`cpu_millis` integer NOT NULL,`memory_bytes` integer NOT NULL,`shm_bytes` integer NOT NULL," +
		"`want_vendor` text NOT NULL,`want_model` text NOT NULL,`want_count` integer NOT NULL,`want_node_id` integer NOT NULL," +
		"`wait_since` datetime,`wait_deadline` datetime,`wait_node_id` integer NOT NULL,`idle_since` datetime,`keep_until` datetime," +
		"`created_at` datetime NOT NULL,`updated_at` datetime NOT NULL,`started_at` datetime,`stopped_at` datetime," +
		"`snapshot_seq` integer NOT NULL,`snapshot_name` text NOT NULL,`snapshot_state` text NOT NULL,`snapshot_code` text NOT NULL," +
		"`snapshot_message` text NOT NULL,`snapshot_size_bytes` integer NOT NULL," +
		"PRIMARY KEY (`id`),CONSTRAINT `chk_compute_containers_tenant_id` CHECK (tenant_id > 0))",
	// An owner's names are unique; this also lists an owner's and a
	// tenant's compute containers.
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_compute_containers_owner_name` ON `compute_containers`(`tenant_id`,`user_id`,`name`)",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_tenant_created` ON `compute_containers`(`tenant_id`,`created_at`,`id`)",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_created` ON `compute_containers`(`created_at`,`id`)",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_node` ON `compute_containers`(`node_id`)",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_waiting` ON `compute_containers`(`wait_since`,`id`) WHERE state = 'waiting'",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_wait_node` ON `compute_containers`(`wait_node_id`) WHERE wait_node_id > 0",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_running` ON `compute_containers`(`idle_since`,`id`) WHERE state = 'running'",
	// One compute container mounts a volume.
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_compute_containers_volume` ON `compute_containers`(`volume_id`,`tenant_id`) WHERE volume_id <> ''",
	"CREATE INDEX IF NOT EXISTS `idx_compute_containers_image` ON `compute_containers`(`image`)",

	"CREATE TABLE IF NOT EXISTS `compute_container_args` (`compute_container_id` text NOT NULL,`list` text NOT NULL,`pos` integer NOT NULL,`value` text NOT NULL," +
		"PRIMARY KEY (`compute_container_id`,`list`,`pos`))",
	"CREATE TABLE IF NOT EXISTS `compute_container_envs` (`compute_container_id` text NOT NULL,`pos` integer NOT NULL,`name` text NOT NULL,`value` text NOT NULL," +
		"PRIMARY KEY (`compute_container_id`,`pos`))",
	"CREATE TABLE IF NOT EXISTS `compute_container_mounts` (`compute_container_id` text NOT NULL,`pos` integer NOT NULL,`kind` text NOT NULL,`ref_id` integer NOT NULL,`target` text NOT NULL," +
		"PRIMARY KEY (`compute_container_id`,`pos`))",
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_mounts_ref` ON `compute_container_mounts`(`kind`,`ref_id`)",
	"CREATE TABLE IF NOT EXISTS `compute_container_ports` (`compute_container_id` text NOT NULL,`port` integer NOT NULL,`pos` integer NOT NULL,`name` text NOT NULL," +
		"`protocol` text NOT NULL,`visibility` text NOT NULL,`entry_port` integer NOT NULL,PRIMARY KEY (`compute_container_id`,`port`))",
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_compute_container_ports_entry` ON `compute_container_ports`(`entry_port`) WHERE entry_port > 0",
	"CREATE TABLE IF NOT EXISTS `compute_container_bound_cards` (`compute_container_id` text NOT NULL,`gpu_index` integer NOT NULL,`ident` text NOT NULL," +
		"PRIMARY KEY (`compute_container_id`,`gpu_index`))",
	"CREATE TABLE IF NOT EXISTS `card_claims` (`compute_container_id` text NOT NULL,`gpu_index` integer NOT NULL,`held` numeric NOT NULL," +
		"`node_id` integer NOT NULL,`ident` text NOT NULL,PRIMARY KEY (`compute_container_id`,`gpu_index`,`held`))",
	// A card has one holder; also the fleet's and a node's read.
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_card_claims_held` ON `card_claims`(`node_id`,`gpu_index`) WHERE held",

	"CREATE TABLE IF NOT EXISTS `compute_container_volumes` (`id` text NOT NULL,`tenant_id` integer NOT NULL,`user_id` integer NOT NULL,`name` text NOT NULL," +
		"`storage_id` integer NOT NULL,`node_id` integer NOT NULL,`limit_bytes` integer NOT NULL,`created_at` datetime,`used_bytes` integer," +
		"`measured_at` datetime,`enforced` numeric NOT NULL,`state` text NOT NULL,`purge_at` datetime," +
		"PRIMARY KEY (`id`),CONSTRAINT `chk_compute_container_volumes_tenant_id` CHECK (tenant_id > 0))",
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_compute_container_volumes_owner_name` ON `compute_container_volumes`(`tenant_id`,`user_id`,`name`) WHERE state IN ('active','restoring')",
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_volumes_owner` ON `compute_container_volumes`(`tenant_id`,`user_id`)",
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_volumes_node` ON `compute_container_volumes`(`node_id`) WHERE node_id > 0",
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_volumes_storage` ON `compute_container_volumes`(`storage_id`)",
	// The few whose files are to be moved, and those in the trash by their time.
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_volumes_unsettled` ON `compute_container_volumes`(`state`,`purge_at`) WHERE state <> 'active'",

	"CREATE TABLE IF NOT EXISTS `compute_container_images` (`image_id` integer NOT NULL,`tenant_id` integer NOT NULL,`user_id` integer NOT NULL,`compute_container_id` text NOT NULL," +
		"`created_at` datetime NOT NULL,PRIMARY KEY (`image_id`),CONSTRAINT `chk_compute_container_images_tenant_id` CHECK (tenant_id > 0))",
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_images_owner` ON `compute_container_images`(`tenant_id`,`user_id`,`image_id`)",

	"CREATE TABLE IF NOT EXISTS `user_ssh_keys` (`id` integer,`tenant_id` integer NOT NULL,`user_id` integer NOT NULL,`name` text NOT NULL," +
		"`public_key` text NOT NULL,`fingerprint` text NOT NULL,`created_at` datetime," +
		"PRIMARY KEY (`id`),CONSTRAINT `chk_user_ssh_keys_tenant_id` CHECK (tenant_id > 0))",
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_user_ssh_keys_account` ON `user_ssh_keys`(`tenant_id`,`user_id`,`fingerprint`)",
	"CREATE INDEX IF NOT EXISTS `idx_user_ssh_keys_fingerprint` ON `user_ssh_keys`(`fingerprint`)",
	"CREATE INDEX IF NOT EXISTS `idx_user_ssh_keys_user` ON `user_ssh_keys`(`user_id`,`id`)",

	"CREATE TABLE IF NOT EXISTS `compute_container_shared_dirs` (`id` integer,`name` text NOT NULL,`storage_id` integer NOT NULL,`rel` text NOT NULL," +
		"`read_only` numeric NOT NULL,PRIMARY KEY (`id`))",
	"CREATE UNIQUE INDEX IF NOT EXISTS `idx_compute_container_shared_dirs_name` ON `compute_container_shared_dirs`(`name`)",
	"CREATE INDEX IF NOT EXISTS `idx_compute_container_shared_dirs_storage` ON `compute_container_shared_dirs`(`storage_id`)",

	"CREATE TABLE IF NOT EXISTS `user_compute_container_quotas` (`user_id` integer NOT NULL,`max_cards` integer NOT NULL,`max_compute_containers` integer NOT NULL," +
		"PRIMARY KEY (`user_id`))",
}

func addComputeContainers(db *gorm.DB) error {
	for _, statement := range computeContainerSchema {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return indexAdministrators(db)
}

// indexAdministrators serves the read of the administrators, whose keys reach
// every compute container. A database upgraded from a shape without accounts
// gets no index for them here: it has no administrators yet.
func indexAdministrators(db *gorm.DB) error {
	if !db.Migrator().HasTable("users") {
		return nil
	}
	return db.Exec("CREATE INDEX IF NOT EXISTS `idx_users_admins` ON `users`(`tenant_id`,`id`) WHERE role = 'admin'").Error
}
