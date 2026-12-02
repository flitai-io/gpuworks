package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A re-import tells which instances it recreated and what it gave each;
// content that keeps data while an instance has no storage is 409
// APP_INSTANCES_LACK_STORAGE listing each instance with what it lacks, and
// installs nothing.
func TestReimportOnTheWire(t *testing.T) {
	r := newAppsRig(t)
	plain := strings.Replace(appsWebApp, "      gateway: true\n", "", 1)
	if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(plain, false)); rec.Code != http.StatusCreated ||
		!strings.Contains(rec.Body.String(), `"recreated":0,"recreated_instances":[],"notice":null,"restart_instances":[]`) {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances", `{"app":"hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var inst struct {
		ID          string `json:"id"`
		GatewayPort int    `json:"gateway_port"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &inst)
	if inst.GatewayPort != 0 {
		t.Fatalf("gateway port before = %d", inst.GatewayPort)
	}

	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, false))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(),
		`"recreated":1,"recreated_instances":[{"id":"`+inst.ID+`","name":"hello","assigned":["endpoint_port"]}]`) {
		t.Fatalf("re-import with gateway: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-instances/"+inst.ID, "")
	_ = json.Unmarshal(rec.Body.Bytes(), &inst)
	if inst.GatewayPort == 0 {
		t.Fatalf("no endpoint port after the import: %s", rec.Body)
	}

	// The same file again: nothing replaced or restarted, said by code,
	// with the instances a restart would recreate.
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(appsWebApp, false))
	want := `"created":false,"recreated":0,"recreated_instances":[],` +
		`"notice":{"code":"APP_IMPORT_UNCHANGED","params":{"app":"hello","instances":"1"},"message":"the file of app hello is the one installed; ` +
		`nothing was replaced and none of its 1 instances was restarted (a node that holds the image's tag does not pull it again: ` +
		`restart the instances to run an image rebuilt under the same tag)"},` +
		`"restart_instances":[{"id":"` + inst.ID + `","name":"hello","assigned":[]}]}`
	if rec.Code != http.StatusOK || !strings.HasSuffix(strings.TrimSpace(rec.Body.String()), want) {
		t.Fatalf("unchanged re-import: %d %s\nwant suffix %s", rec.Code, rec.Body, want)
	}

	withData := strings.Replace(appsWebApp, "services:\n", "  data: {prefer: shared}\nservices:\n", 1) +
		"    volumes:\n      - ${GPUWORKS_INSTANCE_DATA:-./data}:/data\n"
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(withData, false))
	want = `{"code":"APP_INSTANCES_LACK_STORAGE","error":"app hello now keeps data, but instances hello were created without a storage: ` +
		`delete and recreate them with a storage, or keep the earlier declaration","instances":[{"id":"` + inst.ID + `","name":"hello","lacks":["storage"]}],` +
		`"params":{"app":"hello","count":1,"instances":"hello"}}`
	if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("data without a storage: %d %s\nwant %s", rec.Code, rec.Body, want)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-catalog", "")
	if strings.Contains(rec.Body.String(), `"data":{`) {
		t.Fatalf("the refused content was installed: %s", rec.Body)
	}
}
