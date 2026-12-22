package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestModelDirectoryRegistrationOwnership(t *testing.T) {
	for _, entrance := range []string{"local", "path", "import"} {
		for _, tc := range []struct {
			name, owner, requested string
			refused                bool
		}{
			{"parent", "Qwen/8B", "Qwen", true},
			{"child", "Qwen", "Qwen/8B", true},
			{"same", "Qwen/8B", "Qwen/8B", true},
			{"cleaned parent", "Qwen/8B", "Qwen/unused/..", true},
			{"sibling", "Qwen/8B", "Qwen/14B", false},
			{"name prefix", "Qwen/8B", "Qwen2", false},
			{"reserved", "Qwen/8B", ".gpuworks", true},
			{"reserved child", "Qwen/8B", ".gpuworks/control-planes", true},
			{"reserved name prefix", "Qwen/8B", ".gpuworks-model", false},
		} {
			t.Run(entrance+"/"+tc.name, func(t *testing.T) {
				f := newStorageFixture(t)
				ref := FileRef{StorageID: f.local.ID, NodeID: f.n1.ID}
				owner, requested := filepath.Join(f.local.Path, tc.owner), filepath.Join(f.local.Path, tc.requested)
				if entrance == "import" {
					ref.StorageID, ref.NodeID, owner, requested = f.nfs.ID, 0, tc.owner, tc.requested
				}
				if _, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: ref.StorageID, NodeID: ref.NodeID, Path: owner, State: proto.MFPresent}); err != nil {
					t.Fatal(err)
				}
				other, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "other", Revision: "local", Meta: "keep"})
				if err != nil {
					t.Fatal(err)
				}
				ref.ModelID = other.ID
				switch entrance {
				case "local":
					_, _, err = f.st.RegisterLocalModel(&Model{Source: "local", SourceID: "other", Revision: "local", Meta: "changed"}, ref, requested, 1)
				case "path":
					_, err = f.st.RegisterModelFile(ref, requested, 1)
				case "import":
					_, err = f.st.UpsertModelFile(&ModelFile{ModelID: other.ID, StorageID: ref.StorageID, Path: requested, State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
				}
				if (err != nil) != tc.refused {
					t.Fatalf("refused=%t want %t: %v", err != nil, tc.refused, err)
				}
				if tc.refused {
					if _, err := f.st.ModelFileAt(ref); !errors.Is(err, ErrNotFound) {
						t.Fatal("refused registration wrote a file row")
					}
					if got, err := f.st.GetModel(other.ID); err != nil || got.Meta != "keep" {
						t.Fatal("refused registration changed model metadata")
					}
				}
			})
		}
	}
}

func TestModelDirectoryEvictionProtectsLegacyOverlap(t *testing.T) {
	for _, local := range []bool{false, true} {
		name := "shared"
		if local {
			name = "local"
		}
		t.Run(name, func(t *testing.T) {
			f := newStorageFixture(t)
			other, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "parent"})
			if err != nil {
				t.Fatal(err)
			}
			ref := FileRef{ModelID: other.ID, StorageID: f.nfs.ID}
			parent, child := "Qwen", "Qwen/8B"
			if local {
				ref.StorageID, ref.NodeID = f.local.ID, f.n1.ID
				parent, child = filepath.Join(f.local.Path, parent), filepath.Join(f.local.Path, child)
			}
			// Existing releases can already have overlapping rows. Seed them
			// directly so registration validation cannot hide deletion defects.
			rows := []ModelFile{
				{ModelID: other.ID, StorageID: ref.StorageID, NodeID: ref.NodeID, Path: parent, State: proto.MFPresent},
				{ModelID: f.model.ID, StorageID: ref.StorageID, NodeID: ref.NodeID, Path: child, State: proto.MFPresent},
			}
			if err := f.st.db.Create(&rows).Error; err != nil {
				t.Fatal(err)
			}
			for _, check := range []func() error{
				func() error { return f.st.CheckModelFileEviction(ref) },
				func() error { return f.st.CheckModelFilesInStorage(other.ID, ref.StorageID) },
			} {
				var occupied *ModelFilePathOccupiedError
				if err := check(); !errors.As(err, &occupied) || occupied.ModelID != f.model.ID {
					t.Fatalf("overlapping deletion was not refused: %v", err)
				}
			}
			if err := f.st.CheckModelFileRowEviction(rows[0].ID); err != nil {
				t.Fatalf("record-only withdrawal blocked: %v", err)
			}
			if err := f.st.DeleteModelFileRow(rows[0].ID); err != nil {
				t.Fatal(err)
			}
			if err := f.st.CheckModelFileRowEviction(rows[1].ID); err != nil {
				t.Fatalf("independent child cannot be deleted: %v", err)
			}
		})
	}
}

func TestModelDirectoryOwnershipUsesNodePaths(t *testing.T) {
	f := newStorageFixture(t)
	other, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "other"})
	if err != nil {
		t.Fatal(err)
	}
	// A pending relative path and an absolute registration name the same
	// directory beneath the actual root reported by the node.
	f.report(t, f.n1, proto.StorageStatus{ID: f.local.ID, State: proto.StorageStateReady, Path: "/reported/models"})
	if _, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID, Path: "Qwen/8B", State: proto.MFPending}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ref  FileRef
		path string
		fail bool
	}{
		{"reported root", FileRef{other.ID, f.local.ID, f.n1.ID}, "/reported/models/Qwen", true},
		{"another storage on same node", FileRef{other.ID, f.cache.ID, f.n1.ID}, "/reported/models/Qwen", true},
		{"other node", FileRef{other.ID, f.local.ID, f.n2.ID}, "/reported/models/Qwen", false},
		{"other directory", FileRef{other.ID, f.local.ID, f.n1.ID}, "/elsewhere/Qwen", false},
		{"retry own row", FileRef{f.model.ID, f.local.ID, f.n1.ID}, "/reported/models/Qwen/8B", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.st.CheckModelDirectory(tc.ref, tc.path); (err != nil) != tc.fail {
				t.Fatalf("refused=%t want %t: %v", err != nil, tc.fail, err)
			}
		})
	}
}

func TestModelTransfersRejectOverlappingDirectories(t *testing.T) {
	for _, operation := range []string{"download", "peer", "copy", "auto", "shared download"} {
		for _, relation := range []string{"parent", "child", "sibling", "other storage"} {
			t.Run(operation+"/"+relation, func(t *testing.T) {
				f := newStorageFixture(t)
				ownerModel, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "owner"})
				if err != nil {
					t.Fatal(err)
				}
				ref := FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}
				requested := ModelArtifactPath(f.model)
				if operation == "shared download" {
					ref.StorageID, ref.NodeID = f.nfs.ID, 0
					requested = SharedModelRelPath(f.model)
				}
				ownerPath := filepath.Dir(requested)
				if relation == "child" {
					ownerPath = filepath.Join(requested, "weights")
				}
				if relation == "sibling" {
					ownerPath = requested + "-sibling"
				}
				ownerRef := FileRef{ModelID: ownerModel.ID, StorageID: ref.StorageID, NodeID: ref.NodeID}
				if ref.NodeID != 0 {
					ownerPath = filepath.Join(f.local.Path, ownerPath)
				}
				if relation == "other storage" {
					ownerRef.StorageID = f.cache.ID
				}
				owner, err := f.st.RegisterModelFile(ownerRef, ownerPath, 13)
				if err != nil {
					t.Fatal(err)
				}
				sub := f.st.Bus.Subscribe(8, "modelfile")
				defer sub.Close()
				var row *ModelFile
				switch operation {
				case "download":
					row, err = f.st.PrepareModelDownload(ref, requested)
				case "peer":
					row, err = f.st.PrepareModelPeerSync(ref, requested)
				case "copy":
					row, err = f.st.PrepareModelCopy(ref, requested)
				case "auto":
					row, err = f.st.EnsureModelAcquisition(ref, requested, 99)
				case "shared download":
					row, err = f.st.PrepareSharedModelDownload(ref, requested, f.n1.ID, 0, nil)
				}
				refused := relation != "sibling" && !(relation == "other storage" && ref.NodeID == 0)
				if refused {
					var occupied *ModelFilePathOccupiedError
					if row != nil || !errors.As(err, &occupied) || occupied.ModelID != ownerModel.ID || occupied.ConflictingStorageID != ownerRef.StorageID || occupied.ConflictingPath != ownerPath {
						t.Fatalf("overlap accepted: row=%+v err=%v", row, err)
					}
					if _, err := f.st.ModelFileAt(ref); !errors.Is(err, ErrNotFound) {
						t.Fatal("refused transfer wrote a row")
					}
					select {
					case <-sub.C():
						t.Fatal("refused transfer published an event")
					default:
					}
				} else {
					if err != nil || row.Path != requested {
						t.Fatalf("independent transfer: row=%+v err=%v", row, err)
					}
					if err := f.st.CheckModelFileEviction(ref); err != nil {
						t.Fatalf("transfer cannot be deleted: %v", err)
					}
					if err := f.st.CheckModelFileRowEviction(row.ID); err != nil {
						t.Fatalf("cache cannot be evicted: %v", err)
					}
				}
				if got, err := f.st.ModelFileByID(owner.ID); err != nil || !reflect.DeepEqual(got, owner) {
					t.Fatalf("owner changed: %+v err=%v", got, err)
				}
				if err := f.st.CheckModelFileEviction(ownerRef); err != nil {
					t.Fatalf("owner cannot be deleted: %v", err)
				}
			})
		}
	}
}

func TestModelTransferOverlapPreservesRetry(t *testing.T) {
	for _, operation := range []string{"download", "peer", "copy", "shared download"} {
		t.Run(operation, func(t *testing.T) {
			f := newStorageFixture(t)
			other, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "parent"})
			if err != nil {
				t.Fatal(err)
			}
			ref := FileRef{ModelID: f.model.ID, StorageID: f.local.ID, NodeID: f.n1.ID}
			if operation == "shared download" {
				ref.StorageID, ref.NodeID = f.nfs.ID, 0
			}
			before, err := f.st.UpsertModelFile(&ModelFile{ModelID: ref.ModelID, StorageID: ref.StorageID, NodeID: ref.NodeID,
				Path: "outside/old", State: proto.MFFailed, Downloaded: 7, TransferID: "previous", Message: "keep"})
			if err != nil {
				t.Fatal(err)
			}
			ownerPath := "occupied"
			if ref.NodeID != 0 {
				ownerPath = filepath.Join(f.local.Path, ownerPath)
			}
			if _, err := f.st.RegisterModelFile(FileRef{ModelID: other.ID, StorageID: ref.StorageID, NodeID: ref.NodeID}, ownerPath, 1); err != nil {
				t.Fatal(err)
			}
			sub := f.st.Bus.Subscribe(8, "modelfile")
			defer sub.Close()
			var row *ModelFile
			switch operation {
			case "download":
				row, err = f.st.PrepareModelDownload(ref, "occupied/new")
			case "peer":
				row, err = f.st.PrepareModelPeerSync(ref, "occupied/new")
			case "copy":
				row, err = f.st.PrepareModelCopy(ref, "occupied/new")
			case "shared download":
				row, err = f.st.PrepareSharedModelDownload(ref, "occupied/new", f.n1.ID, 0, before)
			}
			var occupied *ModelFilePathOccupiedError
			if row != nil || !errors.As(err, &occupied) {
				t.Fatalf("retry accepted overlap: %+v %v", row, err)
			}
			if got, err := f.st.ModelFileByID(before.ID); err != nil || !reflect.DeepEqual(got, before) {
				t.Fatalf("refused retry changed row: %+v %v", got, err)
			}
			select {
			case <-sub.C():
				t.Fatal("refused retry published an event")
			default:
			}
		})
	}
}

func TestModelDirectoryCacheRemovalAndUpsert(t *testing.T) {
	f := newStorageFixture(t)
	f.report(t, f.n1, proto.StorageStatus{ID: f.cache.ID, State: proto.StorageStateReady, CachePath: f.cache.CachePath})
	for _, file := range []*ModelFile{
		{ModelID: f.model.ID, StorageID: f.cache.ID, Path: "model", State: proto.MFPresent},
		{ModelID: f.model.ID, StorageID: f.cache.ID, NodeID: f.n1.ID, Path: f.cache.CachePath + "/model", State: proto.MFPresent},
	} {
		if _, err := f.st.UpsertModelFile(file); err != nil {
			t.Fatal(err)
		}
	}
	row, err := f.st.ModelFileAt(FileRef{f.model.ID, f.cache.ID, f.n1.ID})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.st.UpsertModel(&Model{Source: "local", SourceID: "other"})
	if err != nil {
		t.Fatal(err)
	}
	child := &ModelFile{ModelID: other.ID, StorageID: f.local.ID, NodeID: f.n1.ID, State: proto.MFPresent, Path: row.Path + "/nested"}
	var occupied *ModelFilePathOccupiedError
	if _, err := f.st.UpsertModelFile(child); !errors.As(err, &occupied) {
		t.Fatalf("unclassified write = %v", err)
	}
	if err := f.st.db.Create(child).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CacheEvictionFile(row.StorageID, row.NodeID, row.ID, row.Path); !errors.As(err, &occupied) {
		t.Fatalf("cache eviction = %v", err)
	}
	if _, err := f.st.BeginCacheDeletion(row); !errors.As(err, &occupied) {
		t.Fatalf("cache deletion = %v", err)
	}
	if err := f.st.db.Model(row).Updates(map[string]any{"state": proto.MFDeleting, "transfer_id": "pending"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.BeginCacheDeletion(row); !errors.As(err, &occupied) {
		t.Fatalf("resume deletion = %v", err)
	}
}

func TestModelDirectoryMissingRootOnAnotherStorage(t *testing.T) {
	f := newStorageFixture(t)
	if err := f.st.db.Create(&ModelFile{ModelID: f.model.ID, StorageID: f.cache.ID, NodeID: f.n1.ID, State: proto.MFPending, Path: "stale"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.st.db.Model(f.cache).Update("cache_path", "").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.st.CheckModelDirectory(FileRef{f.model.ID, f.local.ID, f.n1.ID}, "healthy"); err != nil {
		t.Fatal(err)
	}
}
