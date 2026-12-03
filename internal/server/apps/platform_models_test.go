package apps

import (
	"context"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// fakeRegistrar registers what it is asked as a model row, recording the
// registration.
type fakeRegistrar struct {
	st  *store.Store
	got []ModelRegistration
	err error
}

func (f *fakeRegistrar) RegisterAppModel(_ context.Context, m ModelRegistration) (uint, error) {
	f.got = append(f.got, m)
	if f.err != nil {
		return 0, f.err
	}
	row := store.Model{Source: "local", SourceID: m.SourceID, Revision: "local", Name: m.Name}
	if err := f.st.DB().Create(&row).Error; err != nil {
		return 0, err
	}
	return row.ID, nil
}

// An app registers a directory of its own data, inside it, as a model: the
// node is asked for the directory below the data directory it must stay
// in, on the storage the data is on; the model records the instance and
// run; the instance lists and deletes its own models only.
func TestAnAppRegistersItsOutputAsAModel(t *testing.T) {
	r, inst, modelID := trainerRig(t)
	reg := &fakeRegistrar{st: r.st}
	r.svc.SetModels(reg)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "train", Params: map[string]string{"BASE": itoa(modelID)},
		NodeUUID: r.a.UUID, GPUIndexes: []int{0}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct{ path, reason string }{{"", "empty"}, {"/etc", "absolute"}, {"../other", "outside"}, {"a/../../b", "outside"}} {
		_, err := r.svc.PlatformRegisterModel(t.Context(), inst.ID, dto.AppPlatformModelRequest{Name: "m", SourcePath: bad.path})
		if productCode(err) != messages.ErrorAppModelSourceInvalid || productParams(err)["reason"] != bad.reason {
			t.Fatalf("%q: %v", bad.path, err)
		}
	}
	got, err := r.svc.PlatformRegisterModel(t.Context(), inst.ID, dto.AppPlatformModelRequest{Name: "tuned", SourcePath: "out/run-1", JobRunID: run.ID})
	if err != nil {
		t.Fatal(err)
	}
	base := ".gpuworks/apps/trainer/" + inst.ID
	if len(reg.got) != 1 || reg.got[0].RelPath != base+"/out/run-1" || !strings.HasSuffix(reg.got[0].HostPath, "/"+base+"/out/run-1") ||
		!strings.HasSuffix(reg.got[0].Within, "/"+base) || !reg.got[0].Shared || reg.got[0].SourceID != "app:"+inst.ID+"/tuned" || reg.got[0].NodeUUID != r.a.UUID {
		t.Fatalf("registration = %+v", reg.got)
	}
	if got.JobRunID != run.ID || got.DeployPath != "/deploy?model="+itoa(got.ID) || got.ConsolePath != "/models?detail="+itoa(got.ID) {
		t.Fatalf("model = %+v", got)
	}
	mine, err := r.svc.PlatformModels(t.Context(), inst.ID)
	if err != nil || len(mine) != 1 || mine[0].ID != got.ID {
		t.Fatalf("mine = %+v %v", mine, err)
	}
	if err := r.svc.PlatformDeleteModel(t.Context(), inst.ID, modelID); productCode(err) != messages.ErrorAppModelNotFound {
		t.Fatalf("deleting a model the instance did not register: %v", err)
	}
	if err := r.svc.PlatformDeleteModel(t.Context(), inst.ID, got.ID); err != nil {
		t.Fatal(err)
	}
	reg.err = &ModelRejectedError{Reason: "invalid", Detail: "not one complete model"}
	if _, err := r.svc.PlatformRegisterModel(t.Context(), inst.ID, dto.AppPlatformModelRequest{Name: "x", SourcePath: "out"}); productCode(err) != messages.ErrorAppModelRejected {
		t.Fatalf("a rejected directory: %v", err)
	}
}
