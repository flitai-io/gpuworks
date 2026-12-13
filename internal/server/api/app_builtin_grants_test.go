package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/appsnapshot"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The built-in workspaces app, installed from the embedded index, keeps
// the risky capabilities it was installed with, but an administrator grants it the
// storage paths its workspaces may mount, as for an imported app: the
// catalog says only the storage mounts are editable, PUT .../grants with
// exactly what it holds replaces them (200, nothing recreated), grants
// naming anything else are 409 APP_BUILTIN_GRANTS_FIXED, an unknown
// storage 400 APP_STORAGE_GRANT_INVALID, and neither refusal writes
// anything. Only an administrator may change them.
func TestBuiltinAppStorageMountGrantsOnTheWire(t *testing.T) {
	r := newAppsRig(t)
	svc := r.deps.Apps.(appsWithEntry).Service
	if err := svc.SetEmbedded(appsnapshot.FS()); err != nil {
		t.Fatal(err)
	}
	if err := svc.SeedBuiltin(t.Context()); err != nil {
		t.Fatal(err)
	}
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog/install", `{"repository":"builtin","app":"workspaces","grants":["platform.workspaces"]}`); rec.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", rec.Code, rec.Body)
	}
	team, err := r.st.CreateStorage(&store.Storage{Name: "team", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	type entry struct {
		Source                string            `json:"source"`
		StorageMounts         []json.RawMessage `json:"storage_mounts"`
		GrantsEditable        *bool             `json:"grants_editable"`
		StorageMountsEditable *bool             `json:"storage_mounts_editable"`
		Capabilities          []struct {
			Name    string `json:"name"`
			Risky   bool   `json:"risky"`
			Granted bool   `json:"granted"`
		} `json:"capabilities"`
	}
	read := func() entry {
		rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", "")
		var list struct {
			Items []struct {
				Name string `json:"name"`
				entry
			} `json:"items"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil {
			t.Fatalf("catalog: %d %s", rec.Code, rec.Body)
		}
		for _, it := range list.Items {
			if it.Name == "workspaces" {
				return it.entry
			}
		}
		t.Fatalf("no workspaces in %s", rec.Body)
		return entry{}
	}
	got := read()
	if got.Source != "builtin" || got.GrantsEditable == nil || *got.GrantsEditable || got.StorageMountsEditable == nil || !*got.StorageMountsEditable {
		t.Fatalf("built-in workspaces = %+v", got)
	}
	var held []string
	for _, c := range got.Capabilities {
		if c.Risky && c.Granted {
			held = append(held, strconv.Quote(c.Name))
		}
	}
	grants := `"grants":[` + strings.Join(held, ",") + `]`
	id := strconv.FormatUint(uint64(team.ID), 10)
	mount := `{"storage_id":` + id + `,"path_prefix":"datasets","read_only":true}`

	if rec := r.do(r.viewer, http.MethodPut, "/api/v1/app-catalog/workspaces/grants", `{`+grants+`,"storage_mounts":[`+mount+`]}`); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d %s", rec.Code, rec.Body)
	}
	rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workspaces/grants", `{`+grants+`,"storage_mounts":[`+mount+`]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"storage_mounts":[`+mount+`],"grants_editable":false,"storage_mounts_editable":true,`) ||
		!strings.Contains(rec.Body.String(), `"created":false,"recreated":0,"recreated_instances":[],"notice":null,"restart_instances":[]}`) {
		t.Fatalf("storage grant: %d %s", rec.Code, rec.Body)
	}
	other := `{"storage_id":` + id + `,"path_prefix":"","read_only":false}`
	for _, body := range []string{`{"grants":[],"storage_mounts":[` + other + `]}`, `{"grants":["platform.workspaces","privileged"],"storage_mounts":[` + other + `]}`} {
		rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workspaces/grants", body)
		if rec.Code == http.StatusOK || (!strings.Contains(rec.Body.String(), messages.ErrorAppBuiltinGrantsFixed) && !strings.Contains(rec.Body.String(), messages.ErrorAppGrantInvalid)) {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workspaces/grants", `{"grants":[],"storage_mounts":[`+other+`]}`); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), `"code":"`+messages.ErrorAppBuiltinGrantsFixed+`"`) {
		t.Fatalf("revoking a built-in grant: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do(r.session, http.MethodPut, "/api/v1/app-catalog/workspaces/grants", `{`+grants+`,"storage_mounts":[{"storage_id":999,"path_prefix":""}]}`); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), messages.ErrorAppStorageGrantInvalid) {
		t.Fatalf("an unknown storage: %d %s", rec.Code, rec.Body)
	}
	if got := read(); len(got.StorageMounts) != 1 || string(got.StorageMounts[0]) != mount {
		t.Fatalf("refused changes wrote storage grants: %s", got.StorageMounts)
	}
}
