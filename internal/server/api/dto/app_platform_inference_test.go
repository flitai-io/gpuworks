package dto

import (
	"encoding/json"
	"testing"
)

// The platform API's inference side on the wire (docs/reference/
// app-platform-api.md): every key, with the empty values an app sees
// (a null created_by, failure and best point; an empty node list).
func TestAppPlatformInferenceWire(t *testing.T) {
	appWire[AppPlatformDeployment](t, `{"id":7,"name":"pl-ab12-deploy","served_name":"pl-ab12-deploy","gateway_model":"pl-ab12-deploy",`+
		`"model_id":12,"model_name":"qwen3-ft","state":"running","desired_state":"active","ready":true,"replicas":1,"ready_replicas":1,`+
		`"console_path":"/deployments?deployment=7","created_via":"app","created_by":{"id":1,"username":"admin"},"created_at":"2026-12-03T00:00:00Z"}`)
	appWire[AppPlatformDeployment](t, `{"id":8,"name":"n","served_name":"n","gateway_model":"n","model_id":12,"model_name":"m","state":"pending",`+
		`"desired_state":"active","ready":false,"replicas":1,"ready_replicas":0,"console_path":"/deployments?deployment=8","created_via":"app",`+
		`"created_by":null,"created_at":"2026-12-03T00:00:00Z"}`)
	appWire[AppPlatformBenchmark](t, `{"id":3,"name":"perf","deployment_id":7,"state":"done","failure":null,"error":"","mode":"grid","points":2,`+
		`"best_point":{"seq":2,"concurrency":4,"request_rate":0,"success":40,"errors":0,"request_tput":3.1,"output_tput":410.5,"total_tput":900.2,`+
		`"p50_ttft":120,"p99_ttft":300,"p50_tpot":9.5,"p99_tpot":14,"p50_latency":2100,"p99_latency":3300},"console_path":"/evaluations/3",`+
		`"created_via":"app","created_by":null,"created_at":"2026-12-03T00:00:00Z","started_at":"2026-12-03T00:00:01Z","ended_at":"2026-12-03T00:01:00Z"}`)
	appWire[AppPlatformBenchmark](t, `{"id":4,"name":"p","deployment_id":7,"state":"failed","failure":{"code":"BENCHMARK_TARGET_INACTIVE","params":{"id":7},`+
		`"message":"inactive"},"error":"inactive","mode":"grid","points":0,"best_point":null,"console_path":"/evaluations/4","created_via":"app",`+
		`"created_by":{"id":2,"username":"alice"},"created_at":"2026-12-03T00:00:00Z","started_at":null,"ended_at":null}`)
	appWire[AppPlatformDirectory[AppPlatformDirectoryModel]](t, `{"items":[{"id":12,"name":"qwen","source_id":"Qwen/Qwen3-0.6B",`+
		`"nodes":[{"uuid":"n-1","name":"gpu-a"}]},{"id":13,"name":"m","source_id":"s","nodes":[]}],"total":40,"truncated":true}`)
	appWire[AppPlatformDirectory[AppPlatformDirectoryDeployment]](t, `{"items":[{"id":7,"name":"d","served_name":"d","model_id":12,`+
		`"state":"running","ready":true}],"total":1,"truncated":false}`)
	appWire[AppPlatformBenchmarkRequest](t, `{"name":"perf","deployment_id":7,"load_origin":"n-1","dataset":{"kind":"random"},"mode":"grid",`+
		`"search":{"concurrency":[1,2]},"keep_detail":true,"detail_cap_mb":8,"tokenizer_ref":"Qwen/Qwen3-0.6B","allow_conflict":true}`)
	appWire[AppPlatformBenchmarkRequest](t, `{"name":"perf","deployment_id":7}`)
	// The caller is the server's: never on the wire.
	raw, _ := json.Marshal(AppPlatformCaller{InstanceID: "app-0123456789ab", Name: "lab", UserID: 3})
	if string(raw) != `{}` {
		t.Fatalf("caller = %s", raw)
	}
}
