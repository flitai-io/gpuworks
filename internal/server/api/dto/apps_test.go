package dto

import (
	"encoding/json"
	"strings"
	"testing"
)

// appWire decodes wire into a value of T and encodes it again: the field
// names, defaults and nulls must come back exactly.
func appWire[T any](t *testing.T, wire string) {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(wire), &v); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(v)
	if err != nil || string(encoded) != wire {
		t.Fatalf("wire = %s, err=%v\nwant    %s", encoded, err, wire)
	}
}

func TestAppRequestsWire(t *testing.T) {
	appWire[AppImportRequest](t, `{"compose":"name: hello\n","grants":["gateway","console_origin"],"force":false,"instance":""}`)
	appWire[AppImportRequest](t, `{"compose":"name: hello\n","grants":[],"force":true,"instance":"app-0123456789ab"}`)
	appWire[AppImportRequest](t, `{"compose":"name: hello\n","grants":[],"storage_mounts":[{"storage_id":3,"path_prefix":"","read_only":false}],"force":false,"instance":""}`)
	appWire[AppGrantsRequest](t, `{"grants":["platform.workspaces"],"storage_mounts":[{"storage_id":3,"path_prefix":"datasets","read_only":true}]}`)
	appWire[AppImportPreviewRequest](t, `{"compose":"name: hello\n","repository":"","app":"","version":"","instance":""}`)
	appWire[AppImportPreviewRequest](t, `{"compose":"","repository":"official","app":"hello","version":"0.3.0","instance":"app-0123456789ab"}`)
	// The actor is the server's to set: never read from, nor written to, the
	// wire.
	var imp AppImportRequest
	if err := json.Unmarshal([]byte(`{"compose":"x","grants":[],"Actor":"mallory","actor":"mallory"}`), &imp); err != nil || imp.Actor != "" {
		t.Fatalf("actor from the wire = %q %v", imp.Actor, err)
	}
	if raw, _ := json.Marshal(AppImportRequest{Actor: "alice"}); strings.Contains(string(raw), "alice") {
		t.Fatalf("actor on the wire: %s", raw)
	}
	appWire[AppInstanceCreateRequest](t, `{"app":"notes","name":"notes-2","node_uuid":"n-1","storage_id":3}`)
	// Every field of a create but the app is optional.
	var req AppInstanceCreateRequest
	if err := json.Unmarshal([]byte(`{"app":"notes"}`), &req); err != nil || req != (AppInstanceCreateRequest{App: "notes"}) {
		t.Fatalf("minimal create = %+v, %v", req, err)
	}
}

func TestAppCatalogEntryWire(t *testing.T) {
	appWire[AppCatalogEntry](t, `{"name":"notes","title":{"en":"Notes","zh":"笔记"},"description":{"en":"N","zh":"记"},`+
		`"source":"imported","capabilities":[{"name":"console_origin","risky":true,"granted":true},{"name":"data","risky":false,"granted":true}],`+
		`"trusted":true,"resident":true,"entry_mode":"path","gateway":true,"sandbox":"docker",`+
		`"data":{"prefer":"shared","allow_local":false},"views":[{"key":"main","path":"/","label":{"en":"Main","zh":"主页"}}],`+
		`"jobs":[{"name":"convert","title":{"en":"Convert","zh":"转换"},"description":{"en":"","zh":""},"gpus":0,`+
		`"gpu_vendors":["nvidia"],"gpu_min_memory_gib":40,"privileged":true,`+
		`"params":[{"name":"FORMAT","type":"enum","default":"jsonl","required":true,"title":{"en":"Format","zh":"格式"},`+
		`"description":{"en":"","zh":""},"min":null,"max":null,"options":["jsonl","csv"]}],`+
		`"cancel_grace_seconds":120,"rdma":true,"gateway":true,"calls":false,"platform":["jobs","models"]}],`+
		`"apis":[{"name":"notes","path":"/api/notes","methods":["GET","HEAD"],"title":{"en":"Notes","zh":"笔记"},"description":{"en":"","zh":""}}],`+
		`"pages":[{"key":"note","path":"/note","title":{"en":"Note","zh":"笔记"},"description":{"en":"","zh":""},`+
		`"params":[{"name":"id","type":"string","default":"","required":true,"title":{"en":"ID","zh":"编号"},`+
		`"description":{"en":"","zh":""},"min":null,"max":null,"options":[]}]}],"calls":true,`+
		`"storage_mounts":[{"storage_id":3,"path_prefix":"datasets","read_only":true}],"grants_editable":true,"storage_mounts_editable":true,"instances":2,"removable":true,"version":"1.2.0","origin":"index","repository":"lab","versions_kept":3,`+
		`"update_available":{"version":"1.3.0","repository":"lab"},"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"}`)
	// An app that keeps no data and has no web interface or job.
	appWire[AppCatalogEntry](t, `{"name":"tools","title":{"en":"","zh":""},"description":{"en":"","zh":""},`+
		`"source":"builtin","capabilities":[],"trusted":false,"resident":false,"entry_mode":"none","gateway":false,"sandbox":"",`+
		`"data":null,"views":[],"jobs":[],"apis":[],"pages":[],"calls":false,"storage_mounts":[],"grants_editable":false,"storage_mounts_editable":false,"instances":0,"removable":false,`+
		`"version":"","origin":"builtin","repository":"","versions_kept":1,"update_available":null,"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"}`)
}

func TestAppImportResultAndProblemWire(t *testing.T) {
	appWire[AppProblem](t, `{"path":"x-gpuworks.schema","line":3,"column":11,"code":"APP_SCHEMA_UNSUPPORTED","params":{"schema":"7","want":"2"},"message":"schema 7 is not supported"}`)
	appWire[AppImportResult](t, `{"app":{"name":"a","title":{"en":"","zh":""},"description":{"en":"","zh":""},"source":"imported","capabilities":[],`+
		`"trusted":false,"resident":true,"entry_mode":"port","gateway":false,"sandbox":"","data":null,"views":[],"jobs":[],"apis":[],"pages":[],"calls":false,"storage_mounts":[],"grants_editable":false,"storage_mounts_editable":false,"instances":1,"removable":true,`+
		`"version":"0.3.0","origin":"import","repository":"","versions_kept":2,"update_available":null,`+
		`"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"},"created":false,"recreated":1,`+
		`"recreated_instances":[{"id":"app-0123456789ab","name":"a","assigned":["endpoint_port"]}],"notice":null,"restart_instances":[]}`)
	appWire[AppImportResult](t, `{"app":{"name":"a","title":{"en":"","zh":""},"description":{"en":"","zh":""},"source":"imported","capabilities":[],`+
		`"trusted":false,"resident":true,"entry_mode":"port","gateway":false,"sandbox":"","data":null,"views":[],"jobs":[],"apis":[],"pages":[],"calls":false,"storage_mounts":[],"grants_editable":false,"storage_mounts_editable":true,"instances":1,"removable":true,`+
		`"version":"0.3.0","origin":"import","repository":"","versions_kept":2,"update_available":null,`+
		`"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"},"created":false,"recreated":0,`+
		`"recreated_instances":[],"notice":null,"restart_instances":[],`+
		`"ungranted_workspaces":[{"id":"ws-0123456789ab","name":"lab","instance_id":"app-0123456789ab","instance_name":"a","target":"/datasets","reason":"not_granted"}]}`)
	appWire[AppImportNotice](t, `{"code":"APP_IMPORT_UNCHANGED","params":{"app":"a","instances":"1"},"message":"the file of app a is the one installed"}`)
	appWire[AppInstanceLack](t, `{"id":"app-0123456789ab","name":"a","lacks":["storage"]}`)
}

func TestAppInstanceWire(t *testing.T) {
	const instance = `"id":"app-0123456789ab","name":"notes","app":"notes","title":{"en":"Notes","zh":"笔记"},` +
		`"node_uuid":"n-1","node_name":"gpu-1","storage_id":3,"storage_name":"team","storage_type":"shared_dir",` +
		`"desired":"running","state":"failed","code":"APP_PORT_IN_USE","message":"port 28200 is in use","step":"","probe":null,"progress":0,` +
		`"generation":2,"entry_mode":"path","entry_port":0,"entry_path":"/app/notes/","web_port":28200,"gateway_port":28201,` +
		`"sandbox":{"available":true,"reason":"","containers":1,"memory_bytes":4096},` +
		`"actions":["open","stop","restart","delete","run_jobs"],` +
		`"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:01:00Z"`
	appWire[AppInstance](t, `{`+instance+`}`)
	appWire[AppInstanceDetail](t, `{`+instance+`,"access":{"gateway_url":"http://127.0.0.1:28201/v1","gateway_key_masked":"gw-abc…"},`+
		`"data_dirs":[{"path":".gpuworks/apps/notes","mount":"/shared","read_only":true,"label":{"en":"Shared","zh":"共享"}},`+
		`{"path":".gpuworks/apps/notes/app-0123456789ab/notes","mount":"/shared/notes","read_only":false,"label":null}]}`)
	appWire[AppInstanceDetail](t, `{`+instance+`,"access":null,"data_dirs":[]}`)
	appWire[AppGatewayKey](t, `{"key":"gw-0123456789"}`)
	// In entry mode port the instance is opened on its entry port and has no
	// path; 0 means no web entry.
	appWire[AppInstance](t, `{"id":"app-0123456789ab","name":"chat","app":"chat","title":{"en":"","zh":""},`+
		`"node_uuid":"n-1","node_name":"gpu-1","storage_id":0,"storage_name":"","storage_type":"",`+
		`"desired":"running","state":"running","code":"","message":"","step":"","probe":null,"progress":0,`+
		`"generation":1,"entry_mode":"port","entry_port":28801,"entry_path":"","web_port":28200,"gateway_port":0,`+
		`"sandbox":{"available":false,"reason":"","containers":0,"memory_bytes":0},"actions":["open","stop","restart","delete"],`+
		`"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:01:00Z"}`)
}

// A starting instance says what it is doing; while its node waits for the
// health path, and after APP_UNHEALTHY, the probe says what it asks and what
// it last saw.
func TestAppInstanceProbeWire(t *testing.T) {
	appWire[AppInstance](t, `{"id":"app-0123456789ab","name":"hello","app":"hello","title":{"en":"","zh":""},`+
		`"node_uuid":"n-1","node_name":"gpu-1","storage_id":0,"storage_name":"","storage_type":"",`+
		`"desired":"running","state":"starting","code":"","message":"waiting for the app to answer /healthz on port 28200 (last: HTTP 401)",`+
		`"step":"awaiting_health","probe":{"port":28200,"path":"/healthz","status":401,"error":"","hint":"identity"},"progress":0,`+
		`"generation":1,"entry_mode":"path","entry_port":0,"entry_path":"/app/hello/","web_port":28200,"gateway_port":0,`+
		`"sandbox":{"available":false,"reason":"","containers":0,"memory_bytes":0},"actions":["open","stop","restart","delete"],`+
		`"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:01:00Z"}`)
	appWire[AppProbe](t, `{"port":28200,"path":"","status":0,"error":"connection_refused","hint":"listen"}`)
}

// An instance of an app with only jobs runs no container: nothing to open,
// start, stop or restart.
func TestAppJobsOnlyInstanceWire(t *testing.T) {
	appWire[AppInstance](t, `{"id":"app-0123456789ab","name":"tools","app":"tools","title":{"en":"","zh":""},`+
		`"node_uuid":"n-1","node_name":"gpu-1","storage_id":3,"storage_name":"team","storage_type":"shared_dir",`+
		`"desired":"running","state":"jobs_only","code":"","message":"","step":"","probe":null,"progress":0,`+
		`"generation":1,"entry_mode":"none","entry_port":0,"entry_path":"","web_port":0,"gateway_port":0,`+
		`"sandbox":{"available":false,"reason":"","containers":0,"memory_bytes":0},"actions":["delete","run_jobs"],`+
		`"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:01:00Z"}`)
}

func TestAppTicketWire(t *testing.T) {
	appWire[AppTicket](t, `{"url":"https://gpu.example.com:28801/?gpuworks_ticket=abc","entry_port":28801}`)
}

func TestAppPlacementWire(t *testing.T) {
	appWire[AppPlacement](t, `{"storages":[{"id":1,"name":"local","type":"local","default":true,"eligible":false,"reason":"local"},`+
		`{"id":2,"name":"team","type":"shared_dir","default":false,"eligible":true,"reason":""}],`+
		`"nodes":[{"node_uuid":"n-1","node_name":"gpu-1","eligible":true,"reason":""},{"node_uuid":"n-2","node_name":"gpu-2","eligible":false,"reason":"agent"}]}`)
	appWire[AppPlacement](t, `{"storages":[],"nodes":[]}`)
}

func TestAppVersionsWire(t *testing.T) {
	appWire[AppVersionChange](t, `{"from":"1.2.0","to":"1.0.0","kind":"downgrade","refused":true}`)
	appWire[AppVersionEntry](t, `{"id":7,"version":"1.0.0","digest":"`+strings.Repeat("a", 64)+`","origin":"index","repository":"lab",`+
		`"installed_at":"2026-12-01T00:00:00Z","current":false,"instances":1,"kind":"downgrade","downgrade_refused":false}`)
	appWire[AppRollbackRequest](t, `{"id":0,"version":"1.0.0","force":true,"instance":"","grants":null}`)
	appWire[AppRollbackRequest](t, `{"id":7,"version":"","force":false,"instance":"app-0123456789ab","grants":["gateway"]}`)
	appWire[AppInstallRequest](t, `{"repository":"builtin","app":"acceptance","version":"","grants":[],"force":false,"instance":""}`)
	appWire[AppRepository](t, `{"name":"lab","kind":"extra","url":"https://apps.example/index.json","serial":3,`+
		`"refreshed_at":"2026-12-01T00:00:00Z","apps":2,"cached":true,"error":{"code":"APP_REPOSITORY_UNREACHABLE",`+
		`"params":{"detail":"HTTP 502","url":"https://apps.example/index.json"},"message":"m"}}`)
	appWire[AppRepository](t, `{"name":"builtin","kind":"builtin","url":"","serial":1,"refreshed_at":null,"apps":2,"cached":true,"error":null}`)
	appWire[AppRepositoryCreateRequest](t, `{"name":"lab","url":"https://apps.example/index.json"}`)
	appWire[AppAvailableList](t, `{"items":[{"repository":"official","name":"hello","title":{"en":"Hello","zh":"你好"},"description":{"en":"","zh":""},`+
		`"installed":{"version":"0.2.0","source":"imported","origin":"index","repository":"official"},`+
		`"versions":[{"version":"0.3.0","requires":"\u003e=27.1","installable":false,"reason":{"code":"APP_NEEDS_NEWER_PLATFORM",`+
		`"params":{"platform":"v26.12.0","requires":"\u003e=27.1"},"message":"m"},"capabilities":["gateway"],"changelog":{"en":"New","zh":"新"},`+
		`"released_at":"2026-12-01T00:00:00Z","images":[{"ref":"example/hello:0.3.0","digest":"","sources":[],"size_bytes":0}]}],"action":"none","target":""}],`+
		`"errors":[{"repository":"lab","code":"APP_REPOSITORY_NOT_CACHED","params":{"repository":"lab"},"message":"m"}]}`)
	appWire[AppImportPreview](t, `{"valid":true,"problems":[],"app":{"name":"hello","title":{"en":"","zh":""},"description":{"en":"","zh":""},`+
		`"version":"0.3.0","requires":"","changelog":{"en":"New","zh":"新"}},"capabilities":[],`+
		`"changes":{"new":false,"unchanged":false,"version":{"from":"0.2.0","to":"0.3.0","kind":"upgrade","refused":false},`+
		`"capabilities_added":[],"instances":[]}}`)
	appWire[AppImportPreview](t, `{"valid":true,"problems":[],"app":{"name":"hello","title":{"en":"","zh":""},"description":{"en":"","zh":""},`+
		`"version":"","requires":"","changelog":null},"capabilities":[],`+
		`"changes":{"new":true,"unchanged":false,"version":null,"capabilities_added":[],"instances":[]}}`)
}
