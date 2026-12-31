package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// injectBeforeWrite registers a one-shot GORM callback right before gorm:create
// or gorm:update on targetTable to simulate a concurrent writer committing a
// colliding row after the store method's in-transaction precheck passed.
func injectBeforeWrite(t *testing.T, db *gorm.DB, update bool, targetTable string, inject func(tx *gorm.DB) error) {
	t.Helper()
	const cbName = "test_unique_race_inject"
	fired := false
	fn := func(tx *gorm.DB) {
		if fired || tx.Statement.Table != targetTable {
			return
		}
		fired = true
		if err := inject(tx.Session(&gorm.Session{NewDB: true})); err != nil {
			_ = tx.AddError(err)
		}
	}
	if update {
		if err := db.Callback().Update().Before("gorm:update").Register(cbName, fn); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Callback().Update().Remove(cbName) })
		return
	}
	if err := db.Callback().Create().Before("gorm:create").Register(cbName, fn); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Create().Remove(cbName) })
}

func TestCreateKubeClusterMapsDuplicateNameInStore(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.CreateKubeCluster(KubeCluster{Name: "prod", ServerURL: "https://gw.example:8800"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateKubeCluster(KubeCluster{Name: "prod", ServerURL: "https://gw.example:8800"}); !errors.Is(err, ErrKubeClusterNameTaken) {
		t.Fatalf("CreateKubeCluster duplicate = %v, want ErrKubeClusterNameTaken", err)
	}
	if _, err := st.CreateKubeClusterAudited(context.Background(), SystemAudit(AuditSourceSeed, "tests.prepare"), KubeCluster{Name: "prod", ServerURL: "https://gw.example:8800"}); !errors.Is(err, ErrKubeClusterNameTaken) {
		t.Fatalf("CreateKubeClusterAudited duplicate = %v, want ErrKubeClusterNameTaken", err)
	}
}

func TestCreateKubeClusterMapsConcurrentUniqueRace(t *testing.T) {
	st := newTestStore(t)
	injectBeforeWrite(t, st.DB(), false, "kube_clusters", func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO kube_clusters (uuid, name, token, token_hash) VALUES ('u-race', 'raced-kube', 'tok', 'hash-race')`).Error
	})
	if _, err := st.CreateKubeCluster(KubeCluster{Name: "raced-kube", ServerURL: "https://gw.example:8800"}); !errors.Is(err, ErrKubeClusterNameTaken) {
		t.Fatalf("CreateKubeCluster race = %v, want ErrKubeClusterNameTaken", err)
	}
}

func TestSyncGroupAndIdentityWriteErrorsMapGormDuplicatedKey(t *testing.T) {
	var pullErr *PullSettingError
	if err := syncGroupWriteError(gorm.ErrDuplicatedKey); !errors.As(err, &pullErr) || pullErr.Field != "name" || pullErr.Reason != "name_duplicate" {
		t.Fatalf("syncGroupWriteError(ErrDuplicatedKey) = %v, want name_duplicate", err)
	}
	if err := identityWriteError(gorm.ErrDuplicatedKey); !errors.Is(err, ErrIdentityTaken) {
		t.Fatalf("identityWriteError(ErrDuplicatedKey) = %v, want ErrIdentityTaken", err)
	}
}

func TestPutSourceCredentialMissingIDTakesPrecedenceOverDuplicateHost(t *testing.T) {
	st := newTestStore(t)
	box, err := auth.NewSecretbox("source-cred-test-key")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
	if _, err := st.PutSourceCredential(0, "harbor.corp.example", "ci", "s3cret"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutSourceCredential(99999, "harbor.corp.example", "ci2", "s3cret2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PutSourceCredential missing id with taken host = %v, want ErrNotFound", err)
	}
	if _, err := st.PutSourceCredentialAudited(context.Background(), SystemAudit(AuditSourceSeed, "tests.prepare"), 99999, "harbor.corp.example", "ci2", "s3cret2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PutSourceCredentialAudited missing id with taken host = %v, want ErrNotFound", err)
	}
}

func TestPutSourceCredentialMapsConcurrentUniqueRace(t *testing.T) {
	st := newTestStore(t)
	box, err := auth.NewSecretbox("source-cred-race-key")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
	injectBeforeWrite(t, st.DB(), false, "source_credentials", func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO source_credentials (host, username, secret_cipher) VALUES ('race.corp.example', 'u', 'c')`).Error
	})
	_, err = st.PutSourceCredential(0, "race.corp.example", "ci", "s3cret")
	var pullErr *PullSettingError
	if !errors.As(err, &pullErr) || pullErr.Field != "host" {
		t.Fatalf("PutSourceCredential race = %v, want host PullSettingError", err)
	}
}

func TestSaveComputeContainerSharedDirMissingIDTakesPrecedenceOverDuplicateName(t *testing.T) {
	st := newTestStore(t)
	storage, err := st.CreateStorage(&Storage{Name: "shared-s", Type: proto.StorageLocal, Path: "/tmp/shared-s", Enabled: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	site := st.AuditedComputeContainers(SystemAudit(AuditSourceSeed, "tests.prepare"))
	if _, err := site.SaveComputeContainerSharedDir(ccrow.SharedDir{Name: "datasets", StorageID: storage.ID, Rel: "datasets"}); err != nil {
		t.Fatal(err)
	}
	if _, err := site.SaveComputeContainerSharedDir(ccrow.SharedDir{ID: 99999, Name: "datasets", StorageID: storage.ID, Rel: "other"}); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("SaveComputeContainerSharedDir missing id with taken name = %v, want ccrow.ErrNotFound", err)
	}
}

func TestSaveComputeContainerSharedDirMapsConcurrentUniqueRace(t *testing.T) {
	st := newTestStore(t)
	storage, err := st.CreateStorage(&Storage{Name: "shared-race", Type: proto.StorageLocal, Path: "/tmp/shared-race", Enabled: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	injectBeforeWrite(t, st.DB(), false, "compute_container_shared_dirs", func(tx *gorm.DB) error {
		return tx.Exec(`INSERT INTO compute_container_shared_dirs (name, storage_id, rel, read_only) VALUES ('raced-dir', ?, 'r', 0)`, storage.ID).Error
	})
	site := st.AuditedComputeContainers(SystemAudit(AuditSourceSeed, "tests.prepare"))
	if _, err := site.SaveComputeContainerSharedDir(ccrow.SharedDir{Name: "raced-dir", StorageID: storage.ID, Rel: "r"}); !errors.Is(err, ccrow.ErrNameTaken) {
		t.Fatalf("SaveComputeContainerSharedDir race = %v, want ccrow.ErrNameTaken", err)
	}
}

func TestRemainingUniqueIndexWritesMapSQLiteUniqueConstraint(t *testing.T) {
	audit := SystemAudit(AuditSourceSeed, "tests.prepare")

	t.Run("Storage create and update", func(t *testing.T) {
		st := newTestStore(t)
		injectBeforeWrite(t, st.DB(), false, "storages", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO storages (name, type, path, enabled) VALUES ('raced-st', 'local', '/tmp/x', 1)`).Error
		})
		if _, err := st.CreateStorage(&Storage{Name: "raced-st", Type: proto.StorageLocal, Path: "/tmp/y", Enabled: true}, nil); !errors.Is(err, ErrStorageNameTaken) {
			t.Fatalf("CreateStorage race = %v, want ErrStorageNameTaken", err)
		}
		st2 := newTestStore(t)
		injectBeforeWrite(t, st2.DB(), false, "storages", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO storages (name, type, path, enabled) VALUES ('raced-st-a', 'local', '/tmp/x', 1)`).Error
		})
		if _, err := st2.CreateStorageAudited(context.Background(), audit, &Storage{Name: "raced-st-a", Type: proto.StorageLocal, Path: "/tmp/y", Enabled: true}, nil); !errors.Is(err, ErrStorageNameTaken) {
			t.Fatalf("CreateStorageAudited race = %v, want ErrStorageNameTaken", err)
		}
		row, err := st2.CreateStorage(&Storage{Name: "orig-st", Type: proto.StorageLocal, Path: "/tmp/orig", Enabled: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		rename := "raced-rename"
		injectBeforeWrite(t, st2.DB(), true, "storages", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO storages (name, type, path, enabled) VALUES ('raced-rename', 'local', '/tmp/r', 1)`).Error
		})
		if _, err := st2.UpdateStorage(row.ID, StoragePatch{Name: &rename}); !errors.Is(err, ErrStorageNameTaken) {
			t.Fatalf("UpdateStorage race = %v, want ErrStorageNameTaken", err)
		}
	})

	t.Run("PriorityClass create", func(t *testing.T) {
		st := newTestStore(t)
		injectBeforeWrite(t, st.DB(), false, "priority_classes", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO priority_classes (name, display_name, description, value, builtin, is_default) VALUES ('raced-pc', 'R', '', 50, 0, 0)`).Error
		})
		if err := st.CreatePriorityClass(audit, &PriorityClass{Name: "raced-pc", Value: 50}); !errors.Is(err, ErrPriorityClassExists) {
			t.Fatalf("CreatePriorityClass race = %v, want ErrPriorityClassExists", err)
		}
	})

	t.Run("SlurmCluster create and update", func(t *testing.T) {
		st := newTestStore(t)
		injectBeforeWrite(t, st.DB(), false, "slurm_clusters", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO slurm_clusters (uuid, name, token, token_hash) VALUES ('su-1', 'raced-slurm', 't1', 'h1')`).Error
		})
		if _, err := st.CreateSlurmCluster(SlurmCluster{Name: "raced-slurm"}); !errors.Is(err, ErrSlurmClusterNameTaken) {
			t.Fatalf("CreateSlurmCluster race = %v, want ErrSlurmClusterNameTaken", err)
		}
		st2 := newTestStore(t)
		injectBeforeWrite(t, st2.DB(), false, "slurm_clusters", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO slurm_clusters (uuid, name, token, token_hash) VALUES ('su-2', 'raced-slurm-a', 't2', 'h2')`).Error
		})
		if _, err := st2.CreateSlurmClusterAudited(context.Background(), audit, SlurmCluster{Name: "raced-slurm-a"}); !errors.Is(err, ErrSlurmClusterNameTaken) {
			t.Fatalf("CreateSlurmClusterAudited race = %v, want ErrSlurmClusterNameTaken", err)
		}
		c, err := st2.CreateSlurmCluster(SlurmCluster{Name: "orig-slurm"})
		if err != nil {
			t.Fatal(err)
		}
		injectBeforeWrite(t, st2.DB(), true, "slurm_clusters", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO slurm_clusters (uuid, name, token, token_hash) VALUES ('su-3', 'raced-slurm-u', 't3', 'h3')`).Error
		})
		c.Name = "raced-slurm-u"
		if _, err := st2.UpdateSlurmCluster(*c); !errors.Is(err, ErrSlurmClusterNameTaken) {
			t.Fatalf("UpdateSlurmCluster race = %v, want ErrSlurmClusterNameTaken", err)
		}
	})

	t.Run("Tenant create", func(t *testing.T) {
		st := newTestStore(t)
		injectBeforeWrite(t, st.DB(), false, "tenants", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO tenants (slug, name, created_at) VALUES ('raced-t', 'Raced', ?)`, time.Now().UTC()).Error
		})
		_, err := st.CreateTenant(context.Background(), audit, NewTenant{Slug: "raced-t", Name: "Raced"}, func() *TenantLimit { return nil })
		if !errors.Is(err, ErrTenantSlugTaken) {
			t.Fatalf("CreateTenant race = %v, want ErrTenantSlugTaken", err)
		}
	})

	t.Run("ComputeContainer create name and volume conflict", func(t *testing.T) {
		st := newTestStore(t)
		u, err := st.InTenant(DefaultTenantID).CreateLocalUser(audit, "cc-user", "CC", "")
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		insertCC := `INSERT INTO compute_containers (id, tenant_id, user_id, name, node_id, template, desired, state, code, message, generation, binding, start_seq, created, image, volume_id, ssh_user, web_password_hash, cpu_millis, memory_bytes, shm_bytes, want_vendor, want_model, want_count, want_node_id, wait_node_id, created_at, updated_at, snapshot_seq, snapshot_name, snapshot_state, snapshot_code, snapshot_message, snapshot_size_bytes) VALUES (?, 1, ?, ?, 0, 'base', 'running', 'pending', '', '', 1, 1, 1, 0, 'img', ?, 'root', '', 0, 0, 0, '', '', 0, 0, 0, ?, ?, 0, '', '', '', '', 0)`
		injectBeforeWrite(t, st.DB(), false, "compute_containers", func(tx *gorm.DB) error {
			return tx.Exec(insertCC, "cc-000000000001", u.ID, "raced-cc", "", now, now).Error
		})
		ts := st.AuditedComputeContainers(audit).InTenant(DefaultTenantID)
		wait := now
		_, err = ts.CreateComputeContainer(ccrow.ComputeContainer{UserID: u.ID, Name: "raced-cc", Template: "base", Image: "img", SSHUser: "root"}, nil, ccrow.Claim{Wait: &wait})
		if !errors.Is(err, ccrow.ErrNameTaken) {
			t.Fatalf("CreateComputeContainer name race = %v, want ccrow.ErrNameTaken", err)
		}

		// Volume conflict race must map to ccrow.ErrVolumeInUse, not ErrNameTaken.
		st2 := newTestStore(t)
		u2, err := st2.InTenant(DefaultTenantID).CreateLocalUser(audit, "cc-user-2", "CC2", "")
		if err != nil {
			t.Fatal(err)
		}
		storage2, err := st2.CreateStorage(&Storage{Name: "cc-vol-st-2", Type: proto.StorageLocal, Path: "/tmp/cc-vol-st-2", Enabled: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ts2 := st2.AuditedComputeContainers(audit).InTenant(DefaultTenantID)
		vol2, err := ts2.CreateComputeContainerVolume(ccrow.Volume{UserID: u2.ID, Name: "shared-v2", StorageID: storage2.ID, LimitBytes: 1024}, 0)
		if err != nil {
			t.Fatal(err)
		}
		injectBeforeWrite(t, st2.DB(), false, "compute_containers", func(tx *gorm.DB) error {
			return tx.Exec(insertCC, "cc-000000000002", u2.ID, "other-cc", vol2.ID, now, now).Error
		})
		_, err = ts2.CreateComputeContainer(ccrow.ComputeContainer{UserID: u2.ID, Name: "raced-vol-cc", Template: "base", Image: "img", SSHUser: "root", VolumeID: vol2.ID}, nil, ccrow.Claim{Wait: &wait})
		if !errors.Is(err, ccrow.ErrVolumeInUse) {
			t.Fatalf("CreateComputeContainer volume race = %v, want ccrow.ErrVolumeInUse", err)
		}
	})

	t.Run("ComputeContainerVolume create", func(t *testing.T) {
		st := newTestStore(t)
		u, err := st.InTenant(DefaultTenantID).CreateLocalUser(audit, "vol-user", "Vol", "")
		if err != nil {
			t.Fatal(err)
		}
		storage, err := st.CreateStorage(&Storage{Name: "vol-st", Type: proto.StorageLocal, Path: "/tmp/vol-st", Enabled: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		injectBeforeWrite(t, st.DB(), false, "compute_container_volumes", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO compute_container_volumes (id, tenant_id, user_id, name, storage_id, node_id, limit_bytes, created_at, enforced, state) VALUES ('vol-000000000001', 1, ?, 'raced-vol', ?, 0, 1024, ?, 0, 'active')`, u.ID, storage.ID, time.Now().UTC()).Error
		})
		ts := st.AuditedComputeContainers(audit).InTenant(DefaultTenantID)
		_, err = ts.CreateComputeContainerVolume(ccrow.Volume{UserID: u.ID, Name: "raced-vol", StorageID: storage.ID, LimitBytes: 1024}, 0)
		if !errors.Is(err, ccrow.ErrNameTaken) {
			t.Fatalf("CreateComputeContainerVolume race = %v, want ccrow.ErrNameTaken", err)
		}
	})

	t.Run("UserSSHKey add", func(t *testing.T) {
		st := newTestStore(t)
		u, err := st.InTenant(DefaultTenantID).CreateLocalUser(audit, "ssh-user", "SSH", "")
		if err != nil {
			t.Fatal(err)
		}
		injectBeforeWrite(t, st.DB(), false, "user_ssh_keys", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO user_ssh_keys (tenant_id, user_id, name, public_key, fingerprint, created_at) VALUES (1, ?, 'other', 'ssh-ed25519 AAAA', 'SHA256:raced', ?)`, u.ID, time.Now().UTC()).Error
		})
		ts := st.AuditedComputeContainers(audit).InTenant(DefaultTenantID)
		_, err = ts.AddSSHKey(sshkeys.Key{UserID: u.ID, Name: "k1", PublicKey: "ssh-ed25519 AAAA", Fingerprint: "SHA256:raced"})
		if !errors.Is(err, sshkeys.ErrTaken) {
			t.Fatalf("AddSSHKey race = %v, want sshkeys.ErrTaken", err)
		}
	})

	t.Run("ClusterAdmission bind member ID", func(t *testing.T) {
		st := newTestStore(t)
		const (
			clusterID = "0123456789abcdef0123456789abcdef"
			fpA       = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			fpB       = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		)
		now := time.Now().UTC()
		if err := st.DB().Create(&ClusterIdentity{ID: 1, ClusterID: clusterID, CAFingerprint: fpA, Protocol: 1, CreatedAt: now}).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&ClusterAdmission{KeyFingerprint: fpA, InvitationHash: "inv-a", Address: "10.0.0.1:9000", AdmittedAt: now}).Error; err != nil {
			t.Fatal(err)
		}
		injectBeforeWrite(t, st.DB(), true, "cluster_admissions", func(tx *gorm.DB) error {
			return tx.Exec(`INSERT INTO cluster_admissions (key_fingerprint, invitation_hash, address, enrollment_origin, admitted_at, material_grant_sequence, member_id) VALUES (?, 'inv-b', '10.0.0.2:9000', '', ?, 0, 42)`, fpB, now).Error
		})
		err := st.SetClusterAdmissionMemberID(context.Background(), clusterID, fpA, 42, nil)
		var pe *messages.ProductError
		if !errors.As(err, &pe) || pe.Code() != messages.ErrorClusterAdmissionMemberIDInUse {
			t.Fatalf("SetClusterAdmissionMemberID race = %v, want %s", err, messages.ErrorClusterAdmissionMemberIDInUse)
		}
	})

	t.Run("ModelFile path write error maps GORM ErrDuplicatedKey", func(t *testing.T) {
		st := newTestStore(t)
		storage, err := st.CreateStorage(&Storage{Name: "mf-st", Type: proto.StorageNFS, Export: "10.0.0.1:/models", Path: "/mnt/models", Enabled: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		m1, err := st.UpsertModel(&Model{Source: "huggingface", SourceID: "org/a", Revision: "main", Name: "a"})
		if err != nil {
			t.Fatal(err)
		}
		m2, err := st.UpsertModel(&Model{Source: "huggingface", SourceID: "org/b", Revision: "main", Name: "b"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Create(&ModelFile{ModelID: m1.ID, StorageID: storage.ID, NodeID: 0, Path: "/mnt/models/shared", State: proto.MFPending}).Error; err != nil {
			t.Fatal(err)
		}
		got := modelFilePathWriteError(st.DB(), FileRef{ModelID: m2.ID, StorageID: storage.ID, NodeID: 0}, "/mnt/models/shared", fmt.Errorf("wrap: %w", gorm.ErrDuplicatedKey))
		var occupied *ModelFilePathOccupiedError
		if !errors.As(got, &occupied) || occupied.ModelID != m1.ID {
			t.Fatalf("modelFilePathWriteError(ErrDuplicatedKey) = %v, want *ModelFilePathOccupiedError(ModelID=%d)", got, m1.ID)
		}
	})
}
