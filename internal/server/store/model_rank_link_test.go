package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// The API has registered one directory. The deployment service supplies
// its inspected ModelFile plus the template's per-rank candidates.
func rankSourceFixture(t *testing.T) (*storageFixture, *Model, *ModelFile) {
	t.Helper()
	f := newStorageFixture(t)
	root, file, err := f.st.RegisterLocalModel(&Model{Source: "local", SourceID: "org/split", Name: "split", Revision: "local", WeightBytes: 30}, FileRef{StorageID: f.local.ID, NodeID: f.n1.ID}, "/models/split", 30, false)
	if err != nil {
		t.Fatal(err)
	}
	return f, root, file
}

func rankTemplateSpec(root *Model, files ...ModelFile) TemplateDeploymentSpec {
	var ranks []*Model
	for i, bytes := range []int64{20, 10} {
		ranks = append(ranks, &Model{Source: root.Source, SourceID: root.SourceID, Revision: root.Revision, Name: root.Name, ArtifactSubfolder: fmt.Sprintf("rank%d", i), WeightBytes: bytes})
	}
	return TemplateDeploymentSpec{PrimaryModel: ranks[0],
		LocalRanks: &LocalRankPlan{Root: root, Files: files, Models: ranks},
		BindSnapshot: func() (string, error) {
			return fmt.Sprintf(`{"rank_weights":[{"rank":0,"store_model_id":%d},{"rank":1,"store_model_id":%d}]}`, ranks[0].ID, ranks[1].ID), nil
		}}
}

func createRankDeployment(st *Store, name string, spec TemplateDeploymentSpec) (*Deployment, error) {
	d := &Deployment{Name: name, ServedName: name}
	return st.fixtureTenant(d).CreateDeploymentFromTemplate(testAudit(), d, nil, spec)
}

func requireLocalRankCount(t *testing.T, st *Store, root *Model, n int) []Model {
	t.Helper()
	models, err := st.LocalRankModels(root.ID)
	if err != nil || len(models) != n {
		t.Fatalf("derived models=%d, want %d: %v", len(models), n, err)
	}
	all, err := st.ListModels(root.SourceID)
	if err != nil || len(all) != n+1 {
		t.Fatalf("stored models=%d, want %d: %v", len(all), n+1, err)
	}
	visible, err := st.VisibleModels(root.SourceID)
	if err != nil || len(visible) != 1 || visible[0].ID != root.ID {
		t.Fatalf("visible models=%v: %v", visible, err)
	}
	return models
}

func TestLocalRankLinksAreTransactionalAndIdempotent(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	spec := rankTemplateSpec(root, *file)
	injected := errors.New("fail after artifact registration")
	spec.BindSnapshot = func() (string, error) { return "", injected }
	if _, err := createRankDeployment(f.st, "rejected", spec); !errors.Is(err, injected) {
		t.Fatalf("failed create: %v", err)
	}
	requireLocalRankCount(t, f.st, root, 0)
	var links int64
	if err := f.st.DB().Model(&LocalRankLink{}).Count(&links).Error; err != nil || links != 0 {
		t.Fatalf("links after rollback=%d: %v", links, err)
	}
	a, err := createRankDeployment(f.st, "first", rankTemplateSpec(root, *file))
	if err != nil {
		t.Fatal(err)
	}
	b, err := createRankDeployment(f.st, "second", rankTemplateSpec(root, *file))
	if err != nil || a.ModelID != b.ModelID || a.ModelID == root.ID {
		t.Fatalf("repeated deployment: %v", err)
	}
	ranks := requireLocalRankCount(t, f.st, root, 2)
	candidates, err := f.st.ModelArtifactsBySourceIDs(root.SourceID)
	if err != nil || len(candidates) != 1 || candidates[0].ID != root.ID {
		t.Fatalf("template choices: %v %v", candidates, err)
	}
	for _, m := range ranks {
		id, err := f.st.LocalRankRootID(m.ID)
		if err != nil || id != root.ID {
			t.Fatalf("rank owner=%d: %v", id, err)
		}
		if _, err := f.st.GetVisibleModel(m.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("exposed internal model: %v", err)
		}
		if _, err := f.st.FindModelArtifact(m.SourceID, m.Source, m.Revision, m.ArtifactSubfolder); !errors.Is(err, ErrNotFound) {
			t.Fatalf("exposed internal artifact: %v", err)
		}
		if _, err := f.st.FindModelArtifactAnyRevision(m.SourceID, m.Source, m.ArtifactSubfolder, 0); !errors.Is(err, ErrNotFound) {
			t.Fatalf("exposed unpinned artifact: %v", err)
		}
		files, err := f.st.ModelFilesForModel(m.ID)
		if err != nil || len(files) != 1 || files[0].Path != filepath.Join(file.Path, m.ArtifactSubfolder) || !files[0].Ready() || files[0].SizeBytes != m.WeightBytes {
			t.Fatalf("rank %d files: %+v %v", m.ID, files, err)
		}
	}
	counters, _, _, err := f.st.ModelPresenceFacts([]uint{root.ID, ranks[0].ID, ranks[1].ID})
	if err != nil || len(counters) != 1 || len(counters[root.ID]) != 1 {
		t.Fatalf("presence: %v %v", counters, err)
	}
	usage, _, err := f.st.NodeDiskUsage()
	if err != nil || usage[f.n1.ID] != file.Downloaded {
		t.Fatalf("source bytes counted twice: %v %v", usage, err)
	}
}

func TestLocalRankLinksDoNotAdoptExistingArtifacts(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	spec := rankTemplateSpec(root, *file)
	prior, err := f.st.UpsertModel(spec.LocalRanks.Models[1])
	if err != nil {
		t.Fatal(err)
	}
	var existing *ModelRegisteredError
	if _, err := createRankDeployment(f.st, "conflict", rankTemplateSpec(root, *file)); !errors.Is(err, ErrStateChanged) || !errors.As(err, &existing) || existing.Model.ID != prior.ID {
		t.Fatalf("independent registration conflict: %v", err)
	}
	if _, err := f.st.GetVisibleModel(prior.ID); err != nil {
		t.Fatal(err)
	}
	if id, err := f.st.LocalRankRootID(prior.ID); err != nil || id != 0 {
		t.Fatalf("unexpected owner: %d %v", id, err)
	}
	ranks, err := f.st.LocalRankModels(root.ID)
	if err != nil || len(ranks) != 0 {
		t.Fatalf("partial ranks: %v %v", ranks, err)
	}
}

func TestLocalRankLinksRefuseStaleSource(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	for name, change := range map[string]func(*ModelFile){
		"size":  func(x *ModelFile) { x.SizeBytes++ },
		"node":  func(x *ModelFile) { x.NodeID = f.n2.ID },
		"path":  func(x *ModelFile) { x.Path += "-changed" },
		"state": func(x *ModelFile) { x.State = proto.MFDeleting },
	} {
		t.Run(name, func(t *testing.T) {
			stale := *file
			change(&stale)
			if _, err := createRankDeployment(f.st, "stale", rankTemplateSpec(root, stale)); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("stale copy accepted: %v", err)
			}
			requireLocalRankCount(t, f.st, root, 0)
		})
	}
	release, err := f.st.ReserveModelFileDeletion(modelFileRef(file))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := createRankDeployment(f.st, "deleting", rankTemplateSpec(root, *file)); !errors.Is(err, ErrCacheDeletionPending) {
		t.Fatalf("accepted copy being removed: %v", err)
	}
	requireLocalRankCount(t, f.st, root, 0)
}

func TestLocalRankDeletionProtectsEveryDeploymentAndDropsOnlyOwnedRows(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	a, err := createRankDeployment(f.st, "first", rankTemplateSpec(root, *file))
	if err != nil {
		t.Fatal(err)
	}
	b, err := createRankDeployment(f.st, "second", rankTemplateSpec(root, *file))
	if err != nil {
		t.Fatal(err)
	}
	ranks := requireLocalRankCount(t, f.st, root, 2)
	if _, err := f.st.DeleteModel(ranks[1].ID, false, PlatformProcess); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted derived model: %v", err)
	}
	if _, err := f.st.DeleteModelAudited(t.Context(), testAudit(), root.ID, false, PlatformProcess); !errors.Is(err, ErrReferenced) {
		t.Fatalf("deleted referenced root: %v", err)
	}
	if err := f.st.DeleteDeployment(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DeleteModel(root.ID, false, PlatformProcess); !errors.Is(err, ErrReferenced) {
		t.Fatalf("second reference not protected: %v", err)
	}
	if err := f.st.CheckModelFileEviction(modelFileRef(file)); !errors.Is(err, ErrReferenced) {
		t.Fatalf("evicting source: %v", err)
	}
	if err := f.st.DeleteDeployment(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DeleteModelAudited(t.Context(), testAudit(), root.ID, false, PlatformProcess); err != nil {
		t.Fatal(err)
	}
	all, err := f.st.ListModels(root.SourceID)
	if err != nil || len(all) != 0 {
		t.Fatalf("models after deletion: %d %v", len(all), err)
	}
	if _, err := f.st.GetModel(f.model.ID); err != nil {
		t.Fatal("unrelated model removed")
	}
	for _, m := range ranks {
		fs, err := f.st.ModelFilesForModel(m.ID)
		if err != nil || len(fs) != 0 {
			t.Fatalf("rank files after deletion: %v %v", fs, err)
		}
		if id, err := f.st.LocalRankRootID(m.ID); err != nil || id != 0 {
			t.Fatalf("orphan link: %d %v", id, err)
		}
	}
}

func TestLocalRankSourceReregistrationAndCacheGeneration(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	a, err := createRankDeployment(f.st, "first", rankTemplateSpec(root, *file))
	if err != nil {
		t.Fatal(err)
	}
	refresh := func(path string) (*ModelFile, error) {
		m := *root
		_, row, err := f.st.RegisterLocalModelAudited(t.Context(), testAudit(), &m, modelFileRef(file), path, file.SizeBytes, true, false)
		return row, err
	}
	if _, err := refresh(file.Path); err != nil {
		t.Fatalf("idempotent registration: %v", err)
	}
	if _, err := refresh("/models/second"); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("replacing a mounted source: %v", err)
	}
	old := requireLocalRankCount(t, f.st, root, 2)[1]
	cache := func(model Model) string {
		t.Helper()
		r, err := f.st.PrepareModelPeerSync(FileRef{ModelID: model.ID, StorageID: file.StorageID, NodeID: f.n2.ID}, ModelArtifactPath(&model))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(r.Path, fmt.Sprintf("-model-%d", model.ID)) {
			t.Fatalf("cache path %q", r.Path)
		}
		if err := f.st.SetModelFileState(r.ID, proto.MFPresent, ""); err != nil {
			t.Fatal(err)
		}
		return r.Path
	}
	first := cache(old)
	if err := f.st.DeleteDeployment(a.ID); err != nil {
		t.Fatal(err)
	}
	replaced, err := refresh("/models/second")
	if err != nil {
		t.Fatal(err)
	}
	requireLocalRankCount(t, f.st, root, 0)
	if _, err := createRankDeployment(f.st, "next", rankTemplateSpec(root, *replaced)); err != nil {
		t.Fatal(err)
	}
	next := requireLocalRankCount(t, f.st, root, 2)[1]
	if first == cache(next) {
		t.Fatal("replacement reused stale rank cache")
	}
}

func TestLocalRankLinksMigrationKeepsExistingArtifactsVisible(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, "local-rank-links")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.AutoMigrate(&SchemaMigration{}, &Model{}); err != nil {
		t.Fatal(err)
	}
	m := Model{Source: "local", SourceID: "org/manual", ArtifactSubfolder: "rank0", Revision: "local"}
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	v := migrationByVersion(t, 356)
	if v.Name != "local_rank_links" {
		t.Fatalf("migration 356 is %q", v.Name)
	}
	checkMarker := func(want int64) {
		t.Helper()
		var count int64
		if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", v.Version, v.Name).Count(&count).Error; err != nil || count != want {
			t.Fatalf("migration marker count=%d, want %d: %v", count, want, err)
		}
	}
	failure := errors.New("fail after creating link table")
	err = applyMigration(db, migration{Version: v.Version, Name: v.Name, Apply: func(tx *gorm.DB) error {
		if err := v.Apply(tx); err != nil {
			return err
		}
		return failure
	}})
	if !errors.Is(err, failure) || db.Migrator().HasTable(&LocalRankLink{}) {
		t.Fatalf("rollback: %v", err)
	}
	checkMarker(0)
	for range 2 {
		if err := migrateDB(db, []migration{v}); err != nil {
			t.Fatal(err)
		}
		checkMarker(1)
	}
	var stillVisible Model
	if err := visibleModels(db).First(&stillVisible, m.ID).Error; err != nil || stillVisible.ArtifactSubfolder != "rank0" {
		t.Fatalf("existing model changed: %+v %v", stillVisible, err)
	}
}

func TestLocalRankSourcesRemainReadOnlyAfterAgentReports(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	dep, err := createRankDeployment(f.st, "first", rankTemplateSpec(root, *file))
	if err != nil {
		t.Fatal(err)
	}
	ref := FileRef{ModelID: dep.ModelID, StorageID: file.StorageID, NodeID: file.NodeID}
	source, err := f.st.ModelFileAt(ref)
	if err != nil {
		t.Fatal(err)
	}
	report := func(state, path string, size int64) {
		t.Helper()
		st := proto.ModelFileStatus{Key: ModelFileKey(source.ID), Acquisition: proto.ModelAcquireRegistered, State: state, Path: path, BytesDone: size, BytesTotal: size}
		if err := f.st.UpdateModelFileStatus(source.NodeID, st); err != nil {
			t.Fatal(err)
		}
	}
	report(proto.MFPresent, source.Path, source.SizeBytes)
	report(proto.MFPresent, "/other/path", 500)
	report(proto.MFAbsent, source.Path, 0)
	if row, err := f.st.ModelFileAt(ref); err != nil || row.State != proto.MFAbsent {
		t.Fatalf("missing source state: %v %v", row, err)
	}
	if err := f.st.BeginModelSync(ref, f.n2.ID, "transfer", 200); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("started transfer onto a registered rank: %v", err)
	}
	if err := f.st.SetModelSyncDownloadRequiredCode(ref, "", "retry", proto.ErrorPeerTransferFailed); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DeleteModelFileRow(source.ID); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("removed linked source row: %v", err)
	}
	report(proto.MFPresent, source.Path, source.SizeBytes)
	if row, err := f.st.ModelFileAt(ref); err != nil || row.State != proto.MFRegistered || row.Path != source.Path || row.SizeBytes != source.SizeBytes || row.Downloaded != 0 {
		t.Fatalf("restored source: %+v %v", row, err)
	}
	if _, err := createRankDeployment(f.st, "reused", rankTemplateSpec(root, *file)); err != nil {
		t.Fatal(err)
	}
}

func TestLocalRankMultipleSourceNodesAndStorageProtected(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	m := *root
	_, second, err := f.st.RegisterLocalModel(&m, FileRef{StorageID: f.local.ID, NodeID: f.n2.ID}, "/other/split", file.SizeBytes, false)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createRankDeployment(f.st, "first", rankTemplateSpec(root, *file, *second))
	if err != nil {
		t.Fatal(err)
	}
	for _, rank := range requireLocalRankCount(t, f.st, root, 2) {
		files, err := f.st.ModelFilesForModel(rank.ID)
		if err != nil || len(files) != 2 || files[1].Path != filepath.Join(second.Path, rank.ArtifactSubfolder) {
			t.Fatalf("rank sources: %v %v", files, err)
		}
	}
	for _, nodeID := range []uint{f.n1.ID, f.n2.ID} {
		refs, err := f.st.NodeDeploymentReferences(nodeID)
		if err != nil || len(refs) != 1 || refs[0].ID != dep.ID {
			t.Fatalf("node %d references: %v %v", nodeID, refs, err)
		}
	}
	users, err := f.st.StorageUsers(f.local.ID, nil)
	if err != nil || len(users.DeploymentIDs) != 1 || users.DeploymentIDs[0] != dep.ID {
		t.Fatalf("storage users: %v %v", users, err)
	}
	if err := f.st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.EvictModelFile(modelFileRef(second)); err != nil {
		t.Fatal(err)
	}
	requireLocalRankCount(t, f.st, root, 0)
	if _, err := f.st.ModelFileAt(modelFileRef(file)); err != nil {
		t.Fatal("unrelated source removed")
	}
}

func TestLocalRankBorrowedDirectoryCannotBeRegisteredOrEdited(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	f.report(t, f.n1, proto.StorageStatus{ID: f.local.ID, State: proto.StorageStateReady, Path: "/models"})
	if _, err := createRankDeployment(f.st, "first", rankTemplateSpec(root, *file)); err != nil {
		t.Fatal(err)
	}
	m := requireLocalRankCount(t, f.st, root, 2)[0]
	if _, _, err := f.st.SetModelSourceID(m.ID, "other/name"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("edited an internal model: %v", err)
	}
	if _, _, err := f.st.SetModelSourceIDAudited(t.Context(), testAudit(), root.ID, "other/name"); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("changed a linked source in use: %v", err)
	}
	if _, _, err := f.st.RegisterLocalModel(&m, FileRef{StorageID: f.local.ID, NodeID: f.n2.ID}, "/other/path", m.WeightBytes, false); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("registered an existing internal rank on a different node: %v", err)
	}
	if _, err := f.st.LocalModelAtNodePath(f.n1.ID, "/models/split/rank0"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("registration preview inherited a borrowed directory's identity: %v", err)
	}
	if m, err := f.st.LocalModelAtNodePath(f.n1.ID, file.Path); err != nil || m.ID != root.ID {
		t.Fatalf("registration preview lost the root identity: %v %v", m, err)
	}
	actions, err := f.st.LocalModelDirectoryActions(f.local.ID, f.n1.ID, []string{"split", "split/rank0", "other"})
	if err != nil || len(actions) != 2 || actions["split"].FileID != file.ID || actions["other"].RegisterPath != "/models/other" {
		t.Fatalf("directory actions: %v %v", actions, err)
	}
	stale := rankTemplateSpec(root, *file)
	stale.LocalRanks.Models[1].WeightBytes++
	if _, err := createRankDeployment(f.st, "stale", stale); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("accepted stale weight inspection: %v", err)
	}
}

func TestLocalRankObservedRevisionProtectsSameSizeCaches(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	create := func(name, commit string) (*Deployment, error) {
		spec := rankTemplateSpec(root, *file)
		spec.LocalRanks.ObservedRevision = commit
		return createRankDeployment(f.st, name, spec)
	}
	first, err := create("first", "commit1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create("different", "commit2"); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("accepted another revision with identical paths and sizes: %v", err)
	}
	if _, err := create("unmarked", ""); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("accepted lost revision marker: %v", err)
	}
	next, err := create("same", "commit1")
	if err != nil || next.ModelID != first.ModelID {
		t.Fatalf("unchanged source cannot reuse its cache: %v %v", next, err)
	}
	for _, rank := range requireLocalRankCount(t, f.st, root, 2) {
		if rank.Revision != root.Revision {
			t.Fatalf("inspection changed model identity: %q", rank.Revision)
		}
	}
}

func TestLocalRankStorageCountUsesCompleteRegistrations(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	count := func(want int) {
		t.Helper()
		if n, err := f.st.CountModelsInStorage(f.local.ID); err != nil || n != want {
			t.Fatalf("complete registrations = %d, want %d: %v", n, want, err)
		}
	}
	count(1)
	if _, err := createRankDeployment(f.st, "split", rankTemplateSpec(root, *file)); err != nil {
		t.Fatal(err)
	}
	count(1)
	rank := requireLocalRankCount(t, f.st, root, 2)[1]
	if _, err := f.st.UpsertModelFile(&ModelFile{ModelID: rank.ID, StorageID: f.local.ID, NodeID: f.n2.ID, State: proto.MFPresent, Acquisition: proto.ModelAcquirePeer, Path: "/cache/rank1", SizeBytes: rank.WeightBytes}); err != nil {
		t.Fatal(err)
	}
	count(1)
	// A separate, user-registered subfolder counts independently, once
	// even if more than one node holds it.
	manual, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "org/separate", Revision: "local", Name: "manual", ArtifactSubfolder: "rank0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []*Node{f.n1, f.n2} {
		if _, err := f.st.UpsertModelFile(&ModelFile{ModelID: manual.ID, StorageID: f.local.ID, NodeID: n.ID, Path: "/models/separate/rank0", State: proto.MFRegistered, Acquisition: proto.ModelAcquireRegistered}); err != nil {
			t.Fatal(err)
		}
		count(2)
	}
}

func TestLocalRankConcurrentInferenceEditRefusesStalePlan(t *testing.T) {
	f, root, file := rankSourceFixture(t)
	spec := rankTemplateSpec(root, *file)
	if _, err := f.st.SetModelInferenceConfig(root.ID, `[{"type":"openai.embeddings"}]`, `["text"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := createRankDeployment(f.st, "stale", spec); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("committed an outdated configuration: %v", err)
	}
	requireLocalRankCount(t, f.st, root, 0)
}
