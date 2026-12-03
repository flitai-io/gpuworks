package dto

import (
	"encoding/json"
	"strings"
	"testing"
)

// The workspace requests and answers on the wire, key for key, as the
// platform API reference shows them.
func TestAppWorkspaceRequestsWire(t *testing.T) {
	appWire[AppWorkspaceCreateRequest](t, `{"name":"lab","description":"notebook","image":"jupyter/base-notebook:2024","command":["start.sh"],`+
		`"args":["jupyter","lab"],"env":{"JUPYTER_TOKEN":"t"},"node_uuid":"n-1","gpus":{"indexes":[0,1]},"wait":{"timeout_seconds":600},`+
		`"shm_size":"8g","mounts":[{"kind":"data","source_path":"home","target":"/home/jovyan/work","read_only":false},`+
		`{"kind":"storage","source_path":"datasets/imagenet","storage_id":3,"target":"/datasets","read_only":true},`+
		`{"kind":"model","model_id":12,"target":"/models/qwen","read_only":true}],`+
		`"ports":[{"name":"web","port":8888,"protocol":"http"},{"name":"ssh","port":22,"protocol":"tcp"}],`+
		`"user":"1000:100","working_dir":"/home/jovyan","labels":{"owner":"alice"},"max_lifetime_seconds":86400,"ssh_user":"jovyan"}`)
	// Everything but the name and the image is optional.
	appWire[AppWorkspaceCreateRequest](t, `{"name":"lab","image":"busybox:1.36"}`)
	appWire[AppWorkspaceStartRequest](t, `{"gpus":{"rule":"count","count":2},"wait":{"timeout_seconds":60}}`)
	appWire[AppWorkspaceStartRequest](t, `{"without_gpus":true}`)
	appWire[AppWorkspacePatchRequest](t, `{"description":"","labels":{"a":"b"}}`)
	appWire[AppWorkspaceRecreateRequest](t, `{"discard_changes":true,"image":"busybox:1.37","env":{"A":"1"}}`)
	appWire[AppWorkspaceRecreateRequest](t, `{"discard_changes":false}`)
	appWire[AppWorkspaceSnapshotRequest](t, `{"name":"base","description":"with deps","exclude":["/root/.cache"]}`)
	var req AppWorkspaceCreateRequest
	dec := json.NewDecoder(strings.NewReader(`{"name":"lab","image":"x:1","privileged":true}`))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err == nil {
		t.Fatal("privileged is a field of a workspace request")
	}
}

func TestAppWorkspaceWire(t *testing.T) {
	appWire[AppWorkspace](t, `{"id":"ws-0123456789ab","instance_id":"app-0123456789ab","instance_name":"bench","app":"workbench",`+
		`"name":"lab","description":"","state":"running","desired":"running","failure":null,`+
		`"node":{"uuid":"n-1","name":"gpu-1","online":true},"image":"jupyter/base-notebook:2024","command":[],"args":[],`+
		`"env":{"JUPYTER_TOKEN":"t"},"labels":{},"mounts":[{"kind":"data","source_path":"home","target":"/home/jovyan/work","read_only":false}],`+
		`"ports":[{"name":"web","port":8888,"protocol":"http","host_port":28202,"entry_port":9001},`+
		`{"name":"ssh","port":22,"protocol":"tcp","host_port":28203,"entry_port":0}],"gpus":{"indexes":[0]},"gpu_indexes":[0],`+
		`"last_gpu_indexes":[0],"shm_bytes":8589934592,"user":"","working_dir":"","ssh_user":"jovyan","wait":null,"max_lifetime_seconds":0,"stops_at":null,`+
		`"created_via":"app","created_by":{"id":7,"username":"alice"},"created_at":"2026-12-02T00:00:00Z","updated_at":"2026-12-02T00:01:00Z",`+
		`"started_at":"2026-12-02T00:00:30Z","stopped_at":null,"activity":{"last_terminal_at":null,"last_tunnel_at":"2026-12-02T00:05:00Z",`+
		`"last_http_at":null},"snapshot":{"seq":1,"name":"base","description":"","ref":"gpuworks.local/workspace-snapshot:ws-0123456789ab-1",`+
		`"exclude":[],"state":"succeeded","failure":null,"max_bytes":53687091200,"size_bytes":3221225472,"image_id":42,`+
		`"started_at":"2026-12-02T00:02:00Z","finished_at":"2026-12-02T00:04:00Z"},`+
		`"connect":{"ssh_command":"ssh -o ProxyCommand='gpuworks workspace proxy --server https://h:8800 ws-0123456789ab ssh' jovyan@ws-0123456789ab",`+
		`"forward_commands":[{"port":"ssh","command":"gpuworks workspace forward --server https://h:8800 ws-0123456789ab ssh 28203"}]},`+
		`"actions":["stop","restart","delete","snapshot","open_port","terminal"]}`)
	appWire[AppWorkspaceStats](t, `{"id":"ws-0123456789ab","state":"running","gpus":[{"index":0,"utilization_percent":87.5,`+
		`"memory_used_bytes":1073741824,"memory_total_bytes":85899345920,"sampled_at":"2026-12-02T00:05:00Z"}],"cpu_percent":null,"cpu_cores":64,`+
		`"memory_bytes":2147483648,"sampled_at":"2026-12-02T00:05:10Z","activity":{"last_terminal_at":null,"last_tunnel_at":null,"last_http_at":null}}`)
	appWire[AppWorkspacePortOpen](t, `{"url":"https://h:9001/?gpuworks_ticket=abc","entry_port":9001}`)
	appWire[AppStorageMountGrant](t, `{"storage_id":3,"path_prefix":"datasets","read_only":true}`)
}
