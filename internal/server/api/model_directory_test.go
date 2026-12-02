package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestRegistrationDirectoryOwnership(t *testing.T) {
	for _, entrance := range []string{"local", "path", "storage"} {
		for _, tc := range []struct{ name, path, code string }{
			{"parent", "Qwen", messages.ErrorModelFilePathOccupied},
			{"child", "Qwen/8B/submodel", messages.ErrorModelFilePathOccupied},
			{"reserved", ".gpuworks/control-planes", messages.ErrorModelDirectoryReserved},
		} {
			t.Run(entrance+"/"+tc.name, func(t *testing.T) {
				r := newSaveToRig(t)
				r.nfsState(t, proto.StorageStateReady, true)
				owner, err := r.st.UpsertModel(&store.Model{Source: "local", SourceID: "owner"})
				if err != nil {
					t.Fatal(err)
				}
				ref := store.FileRef{ModelID: owner.ID, StorageID: r.st.DefaultLocalStorageID(), NodeID: r.node.ID}
				ownerPath, requested := "/models/Qwen/8B", "/models/"+tc.path
				if entrance == "storage" {
					ref.StorageID, ref.NodeID, ownerPath, requested = r.nfs.ID, 0, "Qwen/8B", tc.path
				}
				if _, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: ref.ModelID, StorageID: ref.StorageID, NodeID: ref.NodeID, Path: ownerPath, State: proto.MFPresent}); err != nil {
					t.Fatal(err)
				}
				r.h.d.CallNode = func(_ context.Context, _, method string, params any) (json.RawMessage, error) {
					if method != proto.RPCRegisterPath {
						t.Fatalf("unexpected RPC %s", method)
					}
					return json.RawMessage(fmt.Sprintf(`{"path":%q,"size_bytes":10,"metadata":{"entries":[{"path":".","format":"transformers"}],"config_raw":"{\"model_type\":\"qwen3\"}"}}`, params.(map[string]any)["path"].(string))), nil
				}
				before, _ := r.st.ListModels()
				body := fmt.Sprintf(`{"node_uuid":%q,"path":%q}`, r.node.UUID, requested)
				id := r.model.ID
				if entrance == "storage" {
					body, id = fmt.Sprintf(`{"items":[{"rel_path":%q}]}`, requested), r.nfs.ID
				}
				req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
				req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(id)}))
				w := httptest.NewRecorder()
				switch entrance {
				case "local":
					r.h.registerLocalModel(w, req)
				case "path":
					r.h.registerModelPath(w, req)
				case "storage":
					r.h.importStorageModels(w, req)
				}
				status := http.StatusConflict
				if entrance == "storage" {
					status = http.StatusOK // Batch failures live in failed[].
				}
				if w.Code != status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
					t.Fatalf("refusal = %d %s", w.Code, w.Body.String())
				}
				after, _ := r.st.ListModels()
				if len(after) != len(before) {
					t.Fatal("refused registration left a model row")
				}
				files, _ := r.st.ModelFilesForModel(r.model.ID)
				if len(files) != 0 {
					t.Fatal("refused registration wrote a file row")
				}
			})
		}
	}
}

func TestDeletingOverlappingModelDirectoriesDoesNotCallAgent(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint(shared), func(t *testing.T) {
			r := newSaveToRig(t)
			r.nfsState(t, proto.StorageStateReady, true)
			child, err := r.st.UpsertModel(&store.Model{Source: "local", SourceID: "child"})
			if err != nil {
				t.Fatal(err)
			}
			storageID, nodeID, parentPath := r.st.DefaultLocalStorageID(), r.node.ID, "/models/Qwen"
			if shared {
				storageID, nodeID, parentPath = r.nfs.ID, 0, "Qwen"
			}
			// These unclassified rows stand for records from before ownership
			// validation; imported writes must not create new overlaps.
			for id, path := range map[uint]string{r.model.ID: parentPath, child.ID: parentPath + "/8B"} {
				if _, err := r.st.UpsertModelFile(&store.ModelFile{ModelID: id, StorageID: storageID, NodeID: nodeID, Path: path, State: proto.MFPresent}); err != nil {
					t.Fatal(err)
				}
			}
			r.h.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				t.Fatal("unsafe deletion reached the agent")
				return nil, nil
			}
			req := httptest.NewRequest(http.MethodDelete, "/?force=true", nil)
			req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID), "uuid": r.node.UUID, "storage_id": fmt.Sprint(storageID)}))
			w := httptest.NewRecorder()
			if shared {
				r.h.deleteModelInStorage(w, req)
			} else {
				r.h.evictModelNode(w, req)
			}
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"MODEL_FILE_PATH_OCCUPIED"`) {
				t.Fatalf("delete = %d %s", w.Code, w.Body.String())
			}
			var body struct {
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"storage_id": float64(storageID), "path": parentPath, "model_id": float64(child.ID), "conflicting_storage_id": float64(storageID), "conflicting_path": parentPath + "/8B"}
			if !reflect.DeepEqual(body.Params, want) || strings.Contains(w.Body.String(), "Choose another storage") {
				t.Fatalf("misleading overlap details: %s", w.Body.String())
			}
			for _, id := range []uint{r.model.ID, child.ID} {
				files, err := r.st.ModelFilesForModel(id)
				if err != nil || len(files) != 1 {
					t.Fatal("refused deletion changed file records")
				}
			}
		})
	}
}

func TestDownloadRejectsRegisteredParentDirectory(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint(shared), func(t *testing.T) {
			r := newSaveToRig(t)
			r.nfsState(t, proto.StorageStateReady, true)
			local, err := r.st.StorageByID(r.st.DefaultLocalStorageID())
			if err != nil {
				t.Fatal(err)
			}
			owner, err := r.st.UpsertModel(&store.Model{Source: "local", SourceID: "parent"})
			if err != nil {
				t.Fatal(err)
			}
			ref := store.FileRef{ModelID: owner.ID, StorageID: local.ID, NodeID: r.node.ID}
			requested := store.ModelArtifactPath(r.model)
			ownerPath := filepath.Join(local.Path, filepath.Dir(requested))
			body := fmt.Sprintf(`{"node_uuid":%q}`, r.node.UUID)
			if shared {
				ref.StorageID, ref.NodeID = r.nfs.ID, 0
				requested = store.SharedModelRelPath(r.model)
				ownerPath = filepath.Dir(requested)
				body = fmt.Sprintf(`{"storage_id":%d}`, r.nfs.ID)
			}
			if _, err := r.st.RegisterModelFile(ref, ownerPath, 1); err != nil {
				t.Fatal(err)
			}
			r.h.d.NodeSync = nodeSyncCallbacks{full: func(string) error { t.Error("refused download dispatched a task"); return nil }}
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			req = req.WithContext(chiRouteContext(req.Context(), map[string]string{"id": fmt.Sprint(r.model.ID)}))
			w := httptest.NewRecorder()
			r.h.downloadModel(w, req)
			var response struct {
				Code   string         `json:"code"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"path": requested, "storage_id": float64(ref.StorageID), "model_id": float64(owner.ID), "conflicting_storage_id": float64(ref.StorageID), "conflicting_path": ownerPath}
			if w.Code != http.StatusConflict || response.Code != "MODEL_FILE_PATH_OCCUPIED" || !reflect.DeepEqual(response.Params, want) {
				t.Fatalf("download: %d %s", w.Code, w.Body.String())
			}
			if err := r.st.CheckModelFileEviction(ref); err != nil {
				t.Fatalf("owner cannot be deleted: %v", err)
			}
			ref.ModelID = r.model.ID
			if _, err := r.st.ModelFileAt(ref); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("refused download created a row")
			}
		})
	}
}
