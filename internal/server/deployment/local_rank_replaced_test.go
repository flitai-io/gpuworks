package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A directory replaced in place keeps its path, so nothing but the create's
// inspection sees the new contents. Its old ranks must not block every later
// create, nor be dropped while a deployment reads them.
func TestLocalRankDirectoryReplacedInPlace(t *testing.T) {
	commit := func(c string) string { return strings.Repeat(c, 40) }
	for _, tc := range []struct {
		name          string
		before, after string
		grow          int64
	}{
		{"another commit", commit("a"), commit("b"), 0},
		{"marker appears", "", commit("b"), 0},
		{"marker disappears", commit("a"), "", 0},
		{"another shard size", commit("a"), commit("a"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, req := localRankRequest(t)
			st := s.d.Store
			in := localRankInspection()
			in.RankDirectories = in.RankDirectories[:1]
			in.RankRevision = tc.before
			s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) { return json.Marshal(in) }
			ranks := func() []store.Model {
				t.Helper()
				rows, err := st.LocalRankModels(req.ModelID)
				if err != nil || len(rows) != 1 {
					t.Fatalf("bound ranks: %+v, %v", rows, err)
				}
				return rows
			}
			first, err := s.Create(t.Context(), testCaller, req)
			if err != nil {
				t.Fatal(err)
			}
			old := ranks()[0]

			in.RankRevision = tc.after
			in.RankDirectories[0].SizeBytes += tc.grow
			req.Name, req.ServedName = "second", "second"
			_, err = s.Create(t.Context(), testCaller, req)
			if KindOf(err) != KindConflict || !containsProductCode(err, messages.ErrorLocalRankSourceChanged) || ProductMessage(err).Params["model_id"] != req.ModelID {
				t.Fatalf("replaced a directory in use: %v", err)
			}
			if got := ranks()[0]; got.ID != old.ID || got.WeightBytes != old.WeightBytes {
				t.Fatalf("the refusal changed the ranks in use: %+v", got)
			}

			if err := st.DeleteDeployment(first.ID); err != nil {
				t.Fatal(err)
			}
			second, err := s.Create(t.Context(), testCaller, req)
			if err != nil {
				t.Fatalf("the old ranks still block the create: %v", err)
			}
			if got := ranks()[0]; got.ID == old.ID || got.ID != second.ModelID || got.WeightBytes != old.WeightBytes+tc.grow {
				t.Fatalf("second deployment %d reads %+v, first read %+v", second.ModelID, got, old)
			}

			// Unchanged contents keep the copies already made.
			req.Name, req.ServedName = "third", "third"
			if third, err := s.Create(t.Context(), testCaller, req); err != nil || third.ModelID != second.ModelID {
				t.Fatalf("unchanged directory: %+v, %v", third, err)
			}
			if root, err := st.GetModel(req.ModelID); err != nil || root.ID != req.ModelID {
				t.Fatalf("lost the registration: %v", err)
			}
		})
	}
}

func TestLocalRankEvaluateAndCreateRefuseSharedSaveTo(t *testing.T) {
	s, req := localRankRequest(t)
	st := s.d.Store
	s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
		in := localRankInspection()
		in.RankDirectories = in.RankDirectories[:1]
		return json.Marshal(in)
	}
	shared := store.Storage{Name: "shared", Type: proto.StorageNFS, AllNodes: true, Enabled: true}
	if err := st.DB().Create(&shared).Error; err != nil {
		t.Fatal(err)
	}
	req.ModelSource = &dto.ModelSource{StorageID: shared.ID}
	resp, err := s.EvaluateAs(t.Context(), testCaller, dto.EvaluateRequest{DeployRequest: req})
	if err != nil || len(resp.Errors) != 1 || resp.Errors[0].Code != messages.ErrorStorageTypeInvalid {
		t.Errorf("evaluation: %v, %+v", err, resp.Errors)
	}
	if _, err := s.Create(t.Context(), testCaller, req); !containsProductCode(err, messages.ErrorStorageTypeInvalid) || errors.Is(err, store.ErrStateChanged) {
		t.Errorf("creation: %v", err)
	}
	checkNoRankWrites(t, st, 1)
}
