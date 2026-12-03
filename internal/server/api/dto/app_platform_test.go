package dto

import (
	"encoding/json"
	"testing"
)

// The contracts of permissions, the platform API, run groups and results,
// as literal wire JSON: field names, nulls and empty lists come back
// exactly.

func TestAppImportPreviewWire(t *testing.T) {
	appWire[AppImportPreview](t, `{"valid":true,"problems":[],"app":{"name":"suite","title":{"en":"Suite","zh":"套件"},`+
		`"description":{"en":"D","zh":"描"},"version":"1.1.0","requires":"\u003e=26.12","changelog":null},"capabilities":[{"name":"console_origin","risky":true,"granted":true},`+
		`{"name":"platform.jobs","risky":true,"granted":false},{"name":"gpus","risky":false,"granted":true}],`+
		`"changes":{"new":false,"unchanged":false,"version":{"from":"1.0.0","to":"1.1.0","kind":"upgrade","refused":false},"capabilities_added":["platform.jobs"],`+
		`"instances":[{"id":"app-0123456789ab","name":"suite","effect":"restart","lacks":[]},`+
		`{"id":"app-0123456789ac","name":"suite-2","effect":"blocked","lacks":["storage"]}]}}`)
	appWire[AppImportPreview](t, `{"valid":false,"problems":[{"path":"name","line":1,"column":7,"code":"APP_NAME_INVALID",`+
		`"params":{"name":"X"},"message":"bad"}],"app":{"name":"","title":{"en":"","zh":""},"description":{"en":"","zh":""},"version":"","requires":"","changelog":null},`+
		`"capabilities":[],"changes":{"new":false,"unchanged":false,"version":null,"capabilities_added":[],"instances":[]}}`)
}

func TestAppJobRunCreateRequestWire(t *testing.T) {
	appWire[AppJobRunCreateRequest](t, `{"job":"burn","params":{"SECONDS":"60"},"node_uuid":"n-1","gpu_indexes":null,`+
		`"gpus":{"rule":"all_idle","equalize":true},"group":"suite-1"}`)
	appWire[AppJobRunCreateRequest](t, `{"job":"allreduce","params":null,"node_uuid":"","gpu_indexes":null,`+
		`"ranks":[{"node_uuid":"n-1","gpu_indexes":null,"gpus":{"rule":"count","count":2}},{"node_uuid":"n-2","gpu_indexes":[0,1]}]}`)
	var req AppJobRunCreateRequest
	if err := json.Unmarshal([]byte(`{"job":"burn"}`), &req); err != nil || req.GPUs != nil || req.Group != "" {
		t.Fatalf("minimal = %+v %v", req, err)
	}
}

func TestAppJobRunWithResultWire(t *testing.T) {
	appWire[AppJobRun](t, `{"id":"jobrun-0123456789ab","instance_id":"app-0123456789ab","app":"acceptance","job":"burn",`+
		`"state":"succeeded","exit_code":0,"failure":null,"progress":0,"node_uuid":"n-1","node_name":"gpu-1","gpu_count":2,`+
		`"gpu_indexes":[1,3],"params":{},"image":"x:1","content_digest":"abc","cancelable":false,"deletable":true,`+
		`"created_at":"2026-12-01T00:00:00Z","started_at":null,"finished_at":null,"updated_at":"2026-12-01T00:00:00Z",`+
		`"ranks":[{"rank":0,"node_uuid":"n-1","node_name":"gpu-1","gpu_indexes":[1,3],"state":"succeeded","exit_code":0,"failure":null,`+
		`"result":{"verdict":"warn","consistent":true,"headline":null,"checks":[]},`+
		`"progress_detail":{"step":120,"total":1000,"eta_seconds":340,"message":{"en":"Epoch 2","zh":"第 2 轮"},`+
		`"metrics":[{"name":"loss","value":1.23,"unit":""}],"updated_at":"2026-12-01T00:00:30Z"}}],"result_url":"",`+
		`"created_via":"app","created_by":{"id":7,"username":"alice"},"group":"suite-1",`+
		`"result":{"verdict":"warn","consistent":true,"headline":{"label":{"en":"Max temperature","zh":"最高温度"},"value":91,"unit":"C"},`+
		`"checks":[{"id":"temp","status":"warn","entity":{"kind":"gpu","gpu_index":1},"code":"GPU_HOT","params":{"limit":"85"},`+
		`"metrics":[{"name":"max_temperature","value":91,"unit":"C"}],"title":{"en":"Temperature","zh":"温度"}},`+
		`{"id":"node","status":"pass","entity":null,"code":"","params":{},"metrics":[],"title":{"en":"","zh":""}}]},`+
		`"result_warnings":[{"code":"APP_JOB_RESULT_INVALID","params":{"path":"verdict","rank":"1","reason":"schema"},"message":"m"}],`+
		`"waiting_since":null,"wait_deadline":null,"wait_reason":null,`+
		`"progress_detail":{"step":120,"total":1000,"eta_seconds":340,"message":{"en":"Epoch 2","zh":"第 2 轮"},`+
		`"metrics":[{"name":"loss","value":1.23,"unit":""}],"updated_at":"2026-12-01T00:00:30Z"},`+
		`"cancel_grace_seconds":120,"models":[{"param":"BASE","id":7,"name":"Qwen3 0.6B"}]}`)
	// A waiting run no app or user is known for, without a result.
	appWire[AppJobRun](t, `{"id":"jobrun-0123456789ac","instance_id":"app-0123456789ab","app":"a","job":"j","state":"pending",`+
		`"exit_code":null,"failure":null,"progress":0,"node_uuid":"","node_name":"","gpu_count":0,"gpu_indexes":[],"params":{},`+
		`"image":"","content_digest":"","cancelable":true,"deletable":false,"created_at":"2026-12-01T00:00:00Z","started_at":null,`+
		`"finished_at":null,"updated_at":"2026-12-01T00:00:00Z","ranks":[],"result_url":"","created_via":"console","created_by":null,`+
		`"group":"","result":null,"result_warnings":[],"waiting_since":"2026-12-01T00:00:00Z","wait_deadline":"2026-12-01T01:00:00Z",`+
		`"wait_reason":{"code":"APP_JOB_CARD_BUSY","params":{"gpu_index":"0","node":"gpu-1","reason":"queued"},"message":"m"},`+
		`"progress_detail":null,"cancel_grace_seconds":30,"models":[]}`)
}

func TestAppJobRunGroupWire(t *testing.T) {
	appWire[AppJobRunGroup](t, `{"group":"suite-1","instance_id":"app-0123456789ab","total":3,"active":1,`+
		`"counts":{"pending":1,"succeeded":2},"first_created_at":"2026-12-01T00:00:00Z","last_created_at":"2026-12-01T00:01:00Z",`+
		`"last_finished_at":null,"verdict":"","verdicts":{},"marker":"0a1b2c3d4e5f6071"}`)
	appWire[AppJobRunGroup](t, `{"group":"suite-2","instance_id":"app-0123456789ab","total":3,"active":0,`+
		`"counts":{"failed":1,"succeeded":2},"first_created_at":"2026-12-01T00:00:00Z","last_created_at":"2026-12-01T00:01:00Z",`+
		`"last_finished_at":"2026-12-01T00:02:00Z","verdict":"fail","verdicts":{"fail":1,"pass":1},"marker":"0a1b2c3d4e5f6072"}`)
	appWire[AppJobRunGroupCancel](t, `{"canceled":["jobrun-0123456789ab"],"group":{"group":"g","instance_id":"app-0123456789ab",`+
		`"total":1,"active":1,"counts":{"canceling":1},"first_created_at":"2026-12-01T00:00:00Z","last_created_at":"2026-12-01T00:00:00Z",`+
		`"last_finished_at":"2026-12-01T00:02:00Z","verdict":"","verdicts":{},"marker":"ffeeddccbbaa9988"}}`)
}

func TestAppNodeJobResultsWire(t *testing.T) {
	appWire[AppNodeJobResults](t, `{"node_uuid":"n-1","gpus":[{"gpu_index":1,"run_id":"jobrun-0123456789ab",`+
		`"instance_id":"app-0123456789ab","instance_name":"acceptance","app":"acceptance","job":"burn",`+
		`"recorded_at":"2026-12-01T00:00:00Z","checks":[{"id":"gflops","status":"pass","entity":{"kind":"gpu","gpu_index":1},`+
		`"code":"","params":{},"metrics":[{"name":"gflops","value":51000,"unit":"Gflop/s"}],"title":{"en":"Compute","zh":"算力"}}]}]}`)
	appWire[AppNodeJobResults](t, `{"node_uuid":"n-1","gpus":[]}`)
}

func TestAppPlatformNodeAndJobCardWire(t *testing.T) {
	appWire[AppPlatformNode](t, `{"node_uuid":"n-1","node_name":"gpu-1","online":true,"accelerator_vendor":"nvidia",`+
		`"gpus":[{"index":0,"name":"H100","memory_bytes":85899345920,"idle":true},{"index":1,"name":"H100","memory_bytes":85899345920,"idle":false}],`+
		`"network_groups":["network-3"]}`)
	appWire[AppJobCard](t, `{"index":1,"name":"T4","memory_bytes":17179869184,"eligible":false,"reason":"memory"}`)
}
