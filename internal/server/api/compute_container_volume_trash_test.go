package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A deleted data volume is in the trash for as long as the site says: its
// owner and the administrators can restore it or delete it for good at once.
func TestADeletedVolumeStaysInTheTrash(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	eve := site.signIn(store.DefaultTenantID, "eve", "user")
	storage := computeContainerStorage(t, site.st)
	volume := func(name string) string {
		t.Helper()
		rec := site.do(ann, "POST", "/api/v1/compute-container-volumes", fmt.Sprintf(`{"name":%q,"storage_id":%d}`, name, storage))
		if rec.Code != http.StatusCreated {
			t.Fatalf("create: %d %s", rec.Code, rec.Body)
		}
		return "/api/v1/compute-container-volumes/" + answeredID(t, rec)
	}
	answered := func(session, method, path, body string, state ccrow.VolumeState, actions ...string) dto.ComputeContainerVolume {
		t.Helper()
		rec := site.do(session, method, path, body)
		var v dto.ComputeContainerVolume
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusAccepted {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		if v.State != string(state) || !slices.Equal(v.Actions, actions) || (v.PurgeAt != nil) != (state == ccrow.VolumeTrashing) {
			t.Fatalf("%s %s answered %+v, want it %s with %v", method, path, v, state, actions)
		}
		return v
	}

	data := volume("data")
	answered(ann, "DELETE", data, "", ccrow.VolumeTrashing, "restore", "purge")
	if rec := site.do(ann, "DELETE", data, ""); rec.Code != http.StatusConflict {
		t.Errorf("deleted twice: %d %s", rec.Code, rec.Body)
	}
	for _, req := range [][2]string{{"POST", data + "/restore"}, {"DELETE", data + "?permanent=true"}} {
		if rec := site.do(eve, req[0], req[1], `{}`); rec.Code != http.StatusNotFound {
			t.Errorf("another member: %s %s answered %d %s", req[0], req[1], rec.Code, rec.Body)
		}
	}
	volume("data")
	if rec := site.do(ann, "POST", data+"/restore", `{}`); rec.Code != http.StatusConflict {
		t.Errorf("restored to a taken name: %d %s", rec.Code, rec.Body)
	}
	if v := answered(site.session, "POST", data+"/restore", `{"name":"data-2"}`, ccrow.VolumeRestoring, "delete", "purge"); v.Name != "data-2" {
		t.Errorf("restored as %q", v.Name)
	}
	answered(ann, "DELETE", data, "", ccrow.VolumeTrashing, "restore", "purge")
	answered(site.session, "DELETE", data+"?permanent=true", "", ccrow.VolumeDeleting)
	if rec := site.do(ann, "POST", data+"/restore", `{}`); rec.Code != http.StatusConflict {
		t.Errorf("restored while being erased: %d %s", rec.Code, rec.Body)
	}

	// Zero hours: nothing is kept. What is in the trash already keeps its time.
	kept := volume("kept")
	answered(ann, "DELETE", kept, "", ccrow.VolumeTrashing, "restore", "purge")
	if rec := site.do(site.session, "PUT", "/api/v1/compute-container-policy", `{"volume_trash_hours":0}`); rec.Code != http.StatusOK {
		t.Fatalf("policy: %d %s", rec.Code, rec.Body)
	}
	answered(ann, "DELETE", volume("scratch"), "", ccrow.VolumeDeleting)
	answered(ann, "POST", kept+"/restore", `{}`, ccrow.VolumeRestoring, "delete", "purge")
	if rec := site.do(site.session, "PUT", "/api/v1/compute-container-policy", `{"volume_trash_hours":-1}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a negative time: %d %s", rec.Code, rec.Body)
	}
}
