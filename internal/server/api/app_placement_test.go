package api

import (
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The create dialog's dictionary on the wire: every storage with whether it
// can hold the app's data and why not, and the nodes with the storage
// chosen, by the rules the create applies.
func TestAppPlacementWire(t *testing.T) {
	r := newAppsRig(t)
	notes, err := os.ReadFile("../apps/testdata/notes/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(string(notes), true)); rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, false)); rec.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	team, err := r.st.CreateStorage(&store.Storage{Name: "team", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.ApplyStorageStatus(r.node.ID, proto.StorageStatusReport{Storages: []proto.StorageStatus{
		{ID: team.ID, State: proto.StorageStateReady, Path: team.Path, Writable: true},
	}}); err != nil {
		t.Fatal(err)
	}
	other, err := r.st.CreateStorage(&store.Storage{Name: "other", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/other"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	storages, err := r.st.ListStorages()
	if err != nil {
		t.Fatal(err)
	}
	// The store's own default storage is local and off: notes wants a shared one.
	var wantStorages []string
	for _, s := range storages {
		reason, eligible := "", "true"
		switch {
		case !s.Enabled:
			reason, eligible = "disabled", "false"
		case !proto.StorageShared(s.Type):
			reason, eligible = "local", "false"
		}
		wantStorages = append(wantStorages, `{"id":`+strconv.Itoa(int(s.ID))+`,"name":"`+s.Name+`","type":"`+s.Type+`","default":`+
			strconv.FormatBool(s.IsDefault)+`,"eligible":`+eligible+`,"reason":"`+reason+`"}`)
	}
	storagesWire := `"storages":[` + strings.Join(wantStorages, ",") + `]`
	node := func(eligible bool, reason string) string {
		return `{"node_uuid":"` + r.node.UUID + `","node_name":"apps-host","eligible":` + strconv.FormatBool(eligible) + `,"reason":"` + reason + `"}`
	}
	for _, tc := range []struct {
		path, want string
	}{
		// No storage chosen: choose one first.
		{"/api/v1/app-catalog/notes/placement", `{` + storagesWire + `,"nodes":[]}`},
		{"/api/v1/app-catalog/notes/placement?storage_id=" + strconv.Itoa(int(team.ID)), `{` + storagesWire + `,"nodes":[` + node(true, "") + `]}`},
		{"/api/v1/app-catalog/notes/placement?storage_id=" + strconv.Itoa(int(other.ID)), `{` + storagesWire + `,"nodes":[` + node(false, "storage") + `]}`},
		// An app that keeps no data takes no storage; its nodes are the online ones.
		{"/api/v1/app-catalog/hello/placement?storage_id=" + strconv.Itoa(int(team.ID)), `{"storages":[],"nodes":[` + node(true, "") + `]}`},
	} {
		rec := r.do(r.session, http.MethodGet, tc.path, "")
		if rec.Code != http.StatusOK || rec.Body.String() != tc.want+"\n" {
			t.Errorf("%s: %d\n%s\nwant\n%s", tc.path, rec.Code, rec.Body, tc.want)
		}
	}
	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{
		{http.MethodGet, "/api/v1/app-catalog/nothing/placement", http.StatusNotFound, "APP_NOT_INSTALLED"},
		{http.MethodGet, "/api/v1/app-catalog/notes/placement?storage_id=x", http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodGet, "/api/v1/app-catalog/notes/placement?storage_id=-1", http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-catalog/notes/placement", http.StatusMethodNotAllowed, ""},
	} {
		rec := r.do(r.session, tc.method, tc.path, "")
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
			t.Errorf("%s %s: %d %s, want %d %s", tc.method, tc.path, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
	if rec := r.do("", http.MethodGet, "/api/v1/app-catalog/notes/placement", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", rec.Code)
	}
	if rec := r.do(r.viewer, http.MethodGet, "/api/v1/app-catalog/notes/placement", ""); rec.Code != http.StatusForbidden {
		t.Errorf("as a viewer: %d", rec.Code)
	}
}
