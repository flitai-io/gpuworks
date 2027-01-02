package store

import (
	"errors"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The controller has copied a non-primary shard to its assigned node, but
// has not written an instance or its file reads yet.
func waitingRankPeer(t *testing.T, f *storageFixture, root *Model, source *ModelFile) (*Deployment, *ModelFile) {
	t.Helper()
	spec := rankTemplateSpec(root, *source)
	d := &Deployment{Name: "waiting", ServedName: "waiting", NodeID: f.n1.ID, NodeIDs: fmt.Sprintf("[%d,%d]", f.n1.ID, f.n2.ID), State: DeployActive}
	dep, err := f.st.fixtureTenant(d).CreateDeploymentFromTemplate(testAudit(), d, nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := f.st.UpsertModelFile(&ModelFile{ModelID: spec.LocalRanks.Models[1].ID, StorageID: f.local.ID, NodeID: f.n2.ID, Path: "/models/other", SizeBytes: 10, Downloaded: 10, State: proto.MFPresent, Acquisition: proto.ModelAcquirePeer})
	if err != nil {
		t.Fatal(err)
	}
	return dep, peer
}

func TestLocalRankPeerEvictionBeforeInstance(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	dep, peer := waitingRankPeer(t, f, root, source)
	ref := modelFileRef(peer)
	if err := f.st.CheckModelFileEviction(ref); !errors.Is(err, ErrReferenced) {
		t.Errorf("preflight: %v", err)
	}
	if _, err := f.st.EvictConfirmedModelFile(ref, peer); !errors.Is(err, ErrReferenced) {
		t.Fatalf("confirmation: %v", err)
	}
	if err := f.st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.EvictConfirmedModelFile(ref, peer); err != nil {
		t.Fatalf("after deleting deployment: %v", err)
	}
}

func TestLocalRankImportProtectsOwnedModels(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	spec := rankTemplateSpec(root, *source)
	if _, err := createRankDeployment(f.st, "active", spec); err != nil {
		t.Fatal(err)
	}
	rank := spec.LocalRanks.Models[1]
	incoming := *rank
	incoming.ID, incoming.Name, incoming.WeightBytes = 0, "changed", 52
	for _, tc := range []struct {
		name  string
		id    uint
		model *Model
		want  error
	}{
		{"hidden ID", rank.ID, nil, ErrNotFound},
		{"hidden identity", 0, &incoming, ErrStateChanged},
		{"ordinary", f.model.ID, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, _, err := f.st.ImportStorageModelAudited(t.Context(), testAudit(), f.nfs.ID, StorageImportWrite{RelPath: fmt.Sprintf("other-%d", tc.id), SizeBytes: 52, Revision: "local", ExistingModelID: tc.id, NewModel: tc.model})
			if !errors.Is(err, tc.want) || (err == nil && id != tc.id) {
				t.Fatalf("import ID=%d error=%v, want %v", id, err, tc.want)
			}
		})
	}
	files, err := f.st.ModelFilesForModel(rank.ID)
	if err != nil || len(files) != 1 || files[0].StorageID != source.StorageID {
		t.Fatalf("unexpected import: %+v %v", files, err)
	}
	got, err := f.st.GetModel(rank.ID)
	if err != nil || got.Name != rank.Name || got.WeightBytes != rank.WeightBytes {
		t.Fatalf("changed rank: %+v %v", got, err)
	}
}

func TestLocalRankDirectWritesProtectOwnedModels(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	dep, err := createRankDeployment(f.st, "active", rankTemplateSpec(root, *source))
	if err != nil {
		t.Fatal(err)
	}
	rank, err := f.st.GetModel(dep.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetModelInferenceConfig(rank.ID, "changed", "text"); !errors.Is(err, ErrNotFound) {
		t.Errorf("set by ID: %v", err)
	}
	if _, err := f.st.SetModelInferenceConfigAudited(t.Context(), testAudit(), rank.ID, rank.Operations, rank.InputModalities); !errors.Is(err, ErrNotFound) {
		t.Errorf("audited set: %v", err)
	}
	incoming := *rank
	incoming.ID, incoming.Name = 0, "changed"
	if _, err := f.st.UpsertModel(&incoming); !errors.Is(err, ErrStateChanged) {
		t.Errorf("upsert: %v", err)
	}
	incoming.ID = 0
	if _, err := f.st.RegisterModelAudited(t.Context(), testAudit(), &incoming); !errors.Is(err, ErrStateChanged) {
		t.Errorf("register: %v", err)
	}
	if _, err := f.st.SetModelInferenceConfig(root.ID, "inherited", "text"); err != nil {
		t.Fatal(err)
	}
	got, err := f.st.GetModel(rank.ID)
	if err != nil || got.Name != rank.Name || got.Operations != "inherited" {
		t.Fatalf("inherited config: %+v %v", got, err)
	}
}

func TestLocalRankReservationHeldUntilCommit(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	spec := rankTemplateSpec(root, *source)
	bind := spec.BindSnapshot
	spec.BindSnapshot = func() (string, error) {
		release, err := f.st.ReserveModelFileDeletion(modelFileRef(source))
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrCacheDeletionPending) {
			t.Errorf("deletion during bind: %v", err)
		}
		return bind()
	}
	if _, err := createRankDeployment(f.st, "active", spec); err != nil {
		t.Fatal(err)
	}
	release, err := f.st.ReserveModelFileDeletion(modelFileRef(source))
	if err != nil {
		t.Fatalf("reservation leaked: %v", err)
	}
	release()
}

func TestLocalRankDeletionChecksPeerOnAnotherNode(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		for _, path := range []string{"node", "model", "storage"} {
			t.Run(fmt.Sprintf("%s/persisted=%t", path, persisted), func(t *testing.T) {
				f, root, source := rankSourceFixture(t)
				dep, peer := waitingRankPeer(t, f, root, source)
				if err := f.st.DeleteDeployment(dep.ID); err != nil {
					t.Fatal(err)
				}
				if persisted {
					if err := f.st.DB().Model(peer).Update("state", proto.MFDeleting).Error; err != nil {
						t.Fatal(err)
					}
				} else {
					release, err := f.st.ReserveModelFileDeletion(modelFileRef(peer))
					if err != nil {
						t.Fatal(err)
					}
					defer release()
				}
				var err error
				switch path {
				case "node":
					other, e := f.st.RegisterNode("other", HashToken("t3"), "other")
					if e != nil {
						t.Fatal(e)
					}
					results, e := f.st.DeleteNodes([]string{f.n1.UUID, other.UUID})
					if e != nil || len(results) != 2 || results[1].Err != nil {
						t.Fatalf("unrelated node: %+v %v", results, e)
					}
					err = results[0].Err
				case "model":
					_, err = f.st.DeleteModelAudited(t.Context(), testAudit(), root.ID, false, PlatformProcess)
				case "storage":
					err = f.st.DeleteStorage(f.nfs.ID, root.ID)
				}
				if !errors.Is(err, ErrCacheDeletionPending) {
					t.Errorf("deletion error: %v", err)
				}
				if _, err := f.st.ModelFileByID(peer.ID); err != nil {
					t.Errorf("lost reserved copy: %v", err)
				}
			})
		}
	}
}

func TestLocalRankSourceAbsenceRetainsLinks(t *testing.T) {
	for _, acq := range []string{proto.ModelAcquireRegistered, proto.ModelAcquirePeer, proto.ModelAcquireCopy} {
		t.Run(acq, func(t *testing.T) {
			f, root, source := rankSourceFixture(t)
			if acq != proto.ModelAcquireRegistered {
				var err error
				source, err = f.st.UpsertModelFile(&ModelFile{ModelID: root.ID, StorageID: f.local.ID, NodeID: f.n2.ID, Path: "/models/other", SizeBytes: 30, Downloaded: 30, State: proto.MFPresent, Acquisition: acq})
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := createRankDeployment(f.st, "active", rankTemplateSpec(root, *source)); err != nil {
				t.Fatal(err)
			}
			if err := f.st.UpdateModelFileStatus(source.NodeID, proto.ModelFileStatus{Key: ModelFileKey(source.ID), State: proto.MFAbsent, Acquisition: acq, Path: source.Path}); err != nil {
				t.Fatal(err)
			}
			got, err := f.st.ModelFileByID(source.ID)
			if err != nil || got.State != proto.MFAbsent || got.Path != source.Path {
				t.Fatalf("source: %+v %v", got, err)
			}
			if _, err := f.st.PrepareModelPeerSync(modelFileRef(source), "replacement"); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("replace absent source: %v", err)
			}
			requireLocalRankCount(t, f.st, root, 2)
			for _, size := range []int64{source.SizeBytes + 1, source.SizeBytes} {
				if err := f.st.UpdateModelFileStatus(source.NodeID, proto.ModelFileStatus{Key: ModelFileKey(source.ID), State: proto.MFPresent, Acquisition: acq, Path: source.Path, BytesTotal: size}); err != nil {
					t.Fatal(err)
				}
				got, err := f.st.ModelFileByID(source.ID)
				if err != nil || got.SizeBytes != source.SizeBytes || got.Ready() != (size == source.SizeBytes) {
					t.Fatalf("reconnect at size %d: %+v %v", size, got, err)
				}
			}
		})
	}
}

func TestLocalRankTransferBlocksOnlyItsRegistration(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	dep, peer := waitingRankPeer(t, f, root, source)
	if err := f.st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetModelFileState(peer.ID, proto.MFPending, ""); err != nil {
		t.Fatal(err)
	}
	_, err := f.st.DeleteModelAudited(t.Context(), testAudit(), root.ID, false, PlatformProcess)
	if !errors.Is(err, ErrStateChanged) || modelDeletionAuditCode(err) != "MODEL_TRANSFER_ACTIVE" {
		t.Fatalf("single deletion: %v", err)
	}
	// A refused item must not make every other item retry its deletion
	// individually. Compare only the deletion work, excluding fixture setup.
	large := []uint{root.ID}
	for i := range 19 {
		m, err := f.st.UpsertModel(&Model{Source: "local", SourceID: fmt.Sprintf("org/extra-%d", i), Revision: "local", Name: "extra"})
		if err != nil {
			t.Fatal(err)
		}
		large = append(large, m.ID)
	}
	deletes := 0
	if err := f.st.DB().Callback().Delete().After("gorm:delete").Register("test:rank-batch", func(*gorm.DB) { deletes++ }); err != nil {
		t.Fatal(err)
	}
	run := func(ids []uint) int {
		t.Helper()
		deletes = 0
		out, err := f.st.DeleteModelsAudited(t.Context(), testAudit(), ids, false, PlatformProcess)
		if err != nil || len(out) != len(ids) {
			t.Fatalf("batch deletion: %+v %v", out, err)
		}
		for _, result := range out {
			if result.ID == root.ID {
				if modelDeletionAuditCode(result.Err) != "MODEL_TRANSFER_ACTIVE" {
					t.Fatalf("busy registration: %+v", result)
				}
			} else if result.Err != nil {
				t.Fatalf("unrelated registration: %+v", result)
			}
		}
		return deletes
	}
	few, many := run([]uint{root.ID, f.model.ID}), run(large)
	if few == 0 || many != few {
		t.Fatalf("delete statements for 2 and 20 models: %d and %d", few, many)
	}
	if _, err := f.st.GetModel(f.model.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unrelated model: %v", err)
	}
	if _, err := f.st.ModelFileByID(peer.ID); err != nil {
		t.Fatal(err)
	}
	requireLocalRankCount(t, f.st, root, 2)
}

func TestLocalRankIncompleteBindingsRollBack(t *testing.T) {
	for _, name := range []string{"missing", "empty", "wrong IDs"} {
		t.Run(name, func(t *testing.T) {
			f, root, source := rankSourceFixture(t)
			spec := rankTemplateSpec(root, *source)
			switch name {
			case "missing":
				spec.BindSnapshot = nil
			case "empty":
				spec.BindSnapshot = func() (string, error) { return "{}", nil }
			case "wrong IDs":
				spec.BindSnapshot = func() (string, error) {
					return fmt.Sprintf("{\"rank_weights\":[{\"rank\":0,\"store_model_id\":%d},{\"rank\":1,\"store_model_id\":%d}]}", root.ID, root.ID), nil
				}
			}
			if _, err := createRankDeployment(f.st, name, spec); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("incomplete plan: %v", err)
			}
			requireLocalRankCount(t, f.st, root, 0)
			if _, err := createRankDeployment(f.st, "retry", rankTemplateSpec(root, *source)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalRankRevisionAndSizeStayBoundToSource(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	spec := rankTemplateSpec(root, *source)
	spec.LocalRanks.ObservedRevision = "abcdef0123456789abcdef0123456789abcdef01"
	if _, err := createRankDeployment(f.st, "first", spec); err != nil {
		t.Fatal(err)
	}
	next := rankTemplateSpec(root, *source)
	next.LocalRanks.ObservedRevision = "abcdef0123456789abcdef0123456789abcdef01"
	if _, err := createRankDeployment(f.st, "second", next); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RegisterModelPathAudited(t.Context(), testAudit(), root, modelFileRef(source), 0, source.Path, source.SizeBytes, ModelPathCompletion{PinRevision: next.LocalRanks.ObservedRevision}); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("revision pin: %v", err)
	}
	if err := f.st.UpdateModelFileStatus(source.NodeID, proto.ModelFileStatus{Key: ModelFileKey(source.ID), State: proto.MFPresent, Acquisition: source.Acquisition, Path: source.Path, BytesTotal: source.SizeBytes + 1}); err != nil {
		t.Fatal(err)
	}
	got, err := f.st.ModelFileByID(source.ID)
	if err != nil || got.Ready() || got.SizeBytes != source.SizeBytes {
		t.Fatalf("changed size accepted: %+v %v", got, err)
	}
	if _, _, err := f.st.RegisterLocalModel(root, modelFileRef(source), source.Path, source.SizeBytes+1, false); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("replaced active directory: %v", err)
	}
}

func TestLocalRankSourceIsProtectedAcrossTenants(t *testing.T) {
	f := newStorageFixture(t)
	storage, err := f.st.CreateStorage(&Storage{Name: "source", Type: proto.StorageLocal, Enabled: true, AllNodes: true, Path: "/opt/weights"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	root, source, err := f.st.RegisterLocalModel(&Model{Source: "local", SourceID: "org/tenant", Name: "shared registration", Revision: "local", WeightBytes: 30}, FileRef{StorageID: storage.ID, NodeID: f.n1.ID}, "/opt/weights/split", 30, false)
	if err != nil {
		t.Fatal(err)
	}
	other := secondTenant(t, f.st)
	by := SystemAudit(AuditSourceSeed, "tests.prepare")
	user, _, err := other.CreateExternalUser(by, "operator", "acme", "corp:10")
	if err != nil {
		t.Fatal(err)
	}
	// The source node is not a participant. Only the derived files link
	// the other tenant's deployment to this storage and source node.
	d := &Deployment{TenantID: 2, OwnerAccountID: user.ID, Name: "private", ServedName: "private", NodeID: f.n2.ID, State: DeployActive}
	dep, err := other.CreateDeploymentFromTemplate(by, d, nil, rankTemplateSpec(root, *source))
	if err != nil {
		t.Fatal(err)
	}
	var used *ModelFileReferencedError
	if err := f.st.CheckModelFileEviction(modelFileRef(source)); !errors.As(err, &used) || len(used.DeploymentIDs) != 1 || used.Tenants[dep.ID] != dep.TenantID {
		t.Fatalf("eviction: %+v %v", used, err)
	}
	_, modelErr := f.st.DeleteModel(root.ID, true, defaultTenantMember)
	_, nodeErr := f.st.DeleteNodeAndDeployments(f.n1.UUID, true, defaultTenantMember)
	storageErr := f.st.DeleteStorage(storage.ID)
	for code, err := range map[string]error{messages.ErrorModelInUse: modelErr, messages.ErrorNodeInUse: nodeErr, messages.ErrorStorageInUse: storageErr} {
		refusal := inUseOf(t, err, code)
		if tenants := referrerTenants(refusal); len(tenants) != 1 || tenants[0] != dep.TenantID {
			t.Errorf("%s: referrers=%v", code, tenants)
		}
	}
	assertDeploymentsKept(t, f.st, dep)
	requireLocalRankCount(t, f.st, root, 2)
}
