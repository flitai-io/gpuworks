package apps_test

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// labApp is a training app: a job that takes an optional base model,
// reaches the model gateway and the platform API (jobs and models) through
// its own endpoint, writes into the instance's data, and has a grace.
const labApp = `name: lab
x-gpuworks:
  schema: 2
  title: {en: Lab, zh: 实验室}
  description: {en: Trains and registers models, zh: 训练并登记模型}
  data:
    prefer: local
    allow_local: true
services:
  train:
    image: example/train:1
    profiles: [job]
    command: ["train", "--base", "${BASE_PATH:-./base}"]
    environment:
      GATEWAY: ${GPUWORKS_GATEWAY_URL:-}
      KEY: ${GPUWORKS_GATEWAY_KEY:-}
      PLATFORM: ${GPUWORKS_PLATFORM_URL:-}
      PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
    volumes:
      - ${GPUWORKS_INSTANCE_DATA:-./out}:/out
    x-gpuworks:
      gateway: true
      platform: [jobs, models]
      job:
        title: {en: Train, zh: 训练}
        gpus: {min: 1}
        cancel_grace_seconds: 90
        params:
          - name: BASE
            type: model
`

// labRig is a node with GPUs, a local storage on it, and the lab app with
// an instance whose data is on that storage.
type labRig struct {
	env      *testenv.Env
	node     *testenv.Node
	api      *testenv.APIClient
	storage  uint
	root     string
	inst     dto.AppInstance
	mu       sync.Mutex
	workload map[string]runtime.WorkloadSpec
}

func newLabRig(t *testing.T, gpus int) *labRig {
	t.Helper()
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("lab-1", testenv.WithGPUs(gpus, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "lab-1")
	env.WaitNodeGPUs(t, "lab-1", gpus)
	r := &labRig{env: env, node: node, api: env.API(t), root: t.TempDir(), workload: map[string]runtime.WorkloadSpec{}}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		r.mu.Lock()
		r.workload[s.Name] = s
		r.mu.Unlock()
	})
	env.Eventually(t, 10*time.Second, func() bool {
		caps := env.Hub().NodeCaps(node.UUID)
		return slices.Contains(caps, proto.CapAppJobEndpoint) && slices.Contains(caps, proto.CapAppJobModels)
	})
	body, _ := json.Marshal(map[string]any{"name": "lab-data", "type": proto.StorageLocal, "path": r.root, "all_nodes": false,
		"targets": []map[string]any{{"node_uuid": node.UUID}}, "probe_node": node.UUID})
	resp, err := r.api.PostJSON("/api/v1/storages", body)
	if err != nil {
		t.Fatal(err)
	}
	r.storage = decode[struct {
		ID uint `json:"id"`
	}](t, resp, http.StatusCreated).ID
	nodeRow, err := env.Store().NodeByUUID(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	env.Eventually(t, 20*time.Second, func() bool {
		state, err := env.Store().StorageNodeStateFor(r.storage, nodeRow.ID)
		return err == nil && state.State == proto.StorageStateReady && state.Writable
	})
	body, _ = json.Marshal(importRequest(t, labApp, false))
	resp, err = r.api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	body, _ = json.Marshal(dto.AppInstanceCreateRequest{App: "lab", NodeUUID: node.UUID, StorageID: r.storage})
	resp, err = r.api.PostJSON("/api/v1/app-instances", body)
	if err != nil {
		t.Fatal(err)
	}
	r.inst = decode[dto.AppInstance](t, resp, http.StatusCreated)
	return r
}

func (r *labRig) post(t *testing.T, req dto.AppJobRunCreateRequest, want int) dto.AppJobRun {
	t.Helper()
	raw, _ := json.Marshal(req)
	resp, err := r.api.PostJSON("/api/v1/app-instances/"+r.inst.ID+"/job-runs", raw)
	if err != nil {
		t.Fatal(err)
	}
	return decode[dto.AppJobRun](t, resp, want)
}

func (r *labRig) get(t *testing.T, id string) dto.AppJobRun {
	t.Helper()
	resp, err := r.api.Get("/api/v1/app-job-runs/" + id)
	if err != nil {
		t.Fatal(err)
	}
	return decode[dto.AppJobRun](t, resp, http.StatusOK)
}

func (r *labRig) started(name string) (runtime.WorkloadSpec, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ws, ok := r.workload[name]
	return ws, ok
}

// writeTinyModel writes a real, tiny model (a config and a one-element
// safetensors file) into dir.
func writeTinyModel(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const config = `{"model_type":"qwen3","architectures":["Qwen3ForCausalLM"],"torch_dtype":"bfloat16","num_hidden_layers":1,"hidden_size":256,"num_attention_heads":8,"num_key_value_heads":8,"max_position_embeddings":2048,"vocab_size":32}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	header := `{"weight":{"dtype":"BF16","shape":[1],"data_offsets":[0,2]}}`
	header += strings.Repeat(" ", (8-len(header)%8)%8)
	weights := make([]byte, 8+len(header)+2)
	binary.LittleEndian.PutUint64(weights, uint64(len(header)))
	copy(weights[8:], header)
	if err := os.WriteFile(filepath.Join(dir, "model.safetensors"), weights, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Runs that ask to wait for a busy card wait holding nothing, and run in
// the order they asked once the card is free; a wait that runs out fails.
//
//	go test ./internal/integrationtest/apps/ -run TestJobRunsWaitForTheirCardInOrder -v
func TestJobRunsWaitForTheirCardInOrder(t *testing.T) {
	r := newLabRig(t, 1)
	first := r.post(t, dto.AppJobRunCreateRequest{Job: "train", NodeUUID: r.node.UUID, GPUIndexes: []int{0}}, http.StatusCreated)
	wait := &dto.AppJobRunWait{TimeoutSeconds: 600}
	w1 := r.post(t, dto.AppJobRunCreateRequest{Job: "train", NodeUUID: r.node.UUID, GPUIndexes: []int{0}, Wait: wait}, http.StatusCreated)
	time.Sleep(5 * time.Millisecond)
	w2 := r.post(t, dto.AppJobRunCreateRequest{Job: "train", NodeUUID: r.node.UUID, GPUIndexes: []int{0}, Wait: wait}, http.StatusCreated)
	if w1.State != proto.AppJobWaiting || w2.State != proto.AppJobWaiting || w1.WaitingSince == nil || w1.WaitReason == nil {
		t.Fatalf("waiting runs = %+v / %+v", w1, w2)
	}
	r.env.Eventually(t, 30*time.Second, func() bool { return r.get(t, first.ID).State == proto.AppJobRunning })
	if _, ok := r.started(proto.AppJobContainerPrefix + w1.ID); ok {
		t.Fatal("a waiting run's container was started")
	}
	r.node.Driver.Exit(proto.AppJobContainerPrefix+first.ID, 0)
	r.env.Eventually(t, 30*time.Second, func() bool { return r.get(t, w1.ID).State == proto.AppJobRunning })
	if got := r.get(t, w2.ID); got.State != proto.AppJobWaiting || got.WaitReason == nil || got.WaitReason.Code != "APP_JOB_CARD_BUSY" {
		t.Fatalf("the later waiting run = %+v", got)
	}
	r.node.Driver.Exit(proto.AppJobContainerPrefix+w1.ID, 0)
	r.env.Eventually(t, 30*time.Second, func() bool { return r.get(t, w2.ID).State == proto.AppJobRunning })

	// A run that waits one second for the card w2 holds fails when the
	// next pass sees its wait ran out.
	short := r.post(t, dto.AppJobRunCreateRequest{Job: "train", NodeUUID: r.node.UUID, GPUIndexes: []int{0}, Wait: &dto.AppJobRunWait{TimeoutSeconds: 1}}, http.StatusCreated)
	r.env.Eventually(t, 40*time.Second, func() bool {
		got := r.get(t, short.ID)
		return got.State == proto.AppJobFailed && got.Failure != nil && got.Failure.Code == proto.ErrorAppJobWaitTimeout
	})
}

// A run takes its model read-only, reaches the gateway and the platform API
// through its own endpoint, reports its progress, registers its output as
// a model with its provenance, and keeps its log after its container is
// removed; the endpoint's tokens die with the run.
//
//	go test ./internal/integrationtest/apps/ -run TestATrainingRunEndToEnd -v
func TestATrainingRunEndToEnd(t *testing.T) {
	r := newLabRig(t, 1)
	base := filepath.Join(r.root, "base-model")
	writeTinyModel(t, base)
	body, _ := json.Marshal(map[string]any{"node_uuid": r.node.UUID, "storage_id": r.storage, "path": base, "name": "base"})
	resp, err := r.api.PostJSON("/api/v1/models/local", body)
	if err != nil {
		t.Fatal(err)
	}
	model := decode[dto.Model](t, resp, http.StatusCreated)
	r.node.Driver.OnLogs(func(id string, follow bool, tail int) (io.ReadCloser, error, bool) {
		if strings.HasPrefix(id, proto.AppJobContainerPrefix) {
			return io.NopCloser(strings.NewReader("epoch 1\nepoch 2\n")), nil, true
		}
		return nil, nil, false
	})

	run := r.post(t, dto.AppJobRunCreateRequest{Job: "train", Params: map[string]string{"BASE": fmt.Sprint(model.ID)},
		NodeUUID: r.node.UUID, GPUIndexes: []int{0}}, http.StatusCreated)
	if run.CancelGraceSeconds != 90 || len(run.Models) != 1 || run.Models[0].ID != model.ID {
		t.Fatalf("run = %+v", run)
	}
	container := proto.AppJobContainerPrefix + run.ID
	r.env.Eventually(t, 30*time.Second, func() bool { return r.get(t, run.ID).State == proto.AppJobRunning })
	ws, _ := r.started(container)
	// The test reaches the endpoint from the host, where the fake runtime
	// puts every container; a real container reaches the node's loopback
	// only on the host network, which the file does not ask for.
	if !ws.HostNetwork {
		t.Fatalf("a job with an endpoint is not on the host network: %+v", ws)
	}
	if !slices.Contains(ws.Mounts, runtime.Mount{Source: base, Target: "/gpuworks/models/BASE", ReadOnly: true}) ||
		ws.Env["BASE_PATH"] != "/gpuworks/models/BASE" || ws.Env["BASE_NAME"] != "base" || !slices.Contains(ws.Cmd, "/gpuworks/models/BASE") {
		t.Fatalf("workload = %+v", ws)
	}

	call := func(method, url, token, payload string) (int, []byte) {
		t.Helper()
		var status int
		var raw []byte
		r.env.Eventually(t, 10*time.Second, func() bool {
			req, _ := http.NewRequest(method, url, strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			raw, _ = io.ReadAll(resp.Body)
			status = resp.StatusCode
			return true
		})
		return status, raw
	}
	gateway, key, platform, token := ws.Env["GATEWAY"], ws.Env["KEY"], ws.Env["PLATFORM"], ws.Env["PLATFORM_TOKEN"]
	if status, raw := call(http.MethodGet, gateway+"/models", key, ""); status != http.StatusOK {
		t.Fatalf("gateway through the run's endpoint: %d %s", status, raw)
	}
	if status, raw := call(http.MethodGet, platform+"/v1/job-runs?include=result", token, ""); status != http.StatusOK || !strings.Contains(string(raw), run.ID) {
		t.Fatalf("platform through the run's endpoint: %d %s", status, raw)
	}

	// Progress.
	progress := filepath.Join(r.node.StateDir(), "apps", "jobs", run.ID+".result", proto.AppJobProgressName)
	if err := os.WriteFile(progress, []byte(`{"schema":1,"step":7,"total":10,"metrics":[{"name":"loss","value":0.5}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r.env.Eventually(t, 30*time.Second, func() bool {
		p := r.get(t, run.ID).ProgressDetail
		return p != nil && p.Step != nil && *p.Step == 7 && len(p.Metrics) == 1
	})

	// The run registers its output as a model.
	writeTinyModel(t, filepath.Join(r.root, ".gpuworks", "apps", "lab", r.inst.ID, "out", "tuned"))
	status, raw := call(http.MethodPost, platform+"/v1/models", token, `{"name":"lab-tuned","source_path":"out/tuned","job_run_id":"`+run.ID+`"}`)
	var registered dto.AppPlatformModel
	if status != http.StatusCreated || json.Unmarshal(raw, &registered) != nil || registered.DeployPath != fmt.Sprintf("/deploy?model=%d", registered.ID) {
		t.Fatalf("register: %d %s", status, raw)
	}
	resp, err = r.api.Get("/api/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	models := decode[struct {
		Items []dto.Model `json:"items"`
	}](t, resp, http.StatusOK).Items
	idx := slices.IndexFunc(models, func(m dto.Model) bool { return m.ID == registered.ID })
	if idx < 0 || models[idx].App == nil || models[idx].App.InstanceID != r.inst.ID || models[idx].App.JobRunID != run.ID || models[idx].Name != "lab-tuned" {
		t.Fatalf("models = %+v", models)
	}
	if status, raw := call(http.MethodPost, platform+"/v1/models", token, `{"name":"escape","source_path":"../../.."}`); status != http.StatusBadRequest {
		t.Fatalf("a path out of the data: %d %s", status, raw)
	}
	// A description over 512 bytes is the description's problem, not the
	// name's.
	long := `{"name":"lab-long","source_path":"out/tuned","description":"` + strings.Repeat("d", 513) + `"}`
	if status, raw := call(http.MethodPost, platform+"/v1/models", token, long); status != http.StatusBadRequest ||
		!strings.Contains(string(raw), `"code":"FIELD_INVALID"`) ||
		!strings.Contains(string(raw), `"params":{"detail":"must be at most 512 bytes","field":"description"}`) {
		t.Fatalf("a long description: %d %s", status, raw)
	}

	// The run ends: its container goes, its log stays, its tokens die.
	r.node.Driver.Exit(container, 0)
	r.env.Eventually(t, 30*time.Second, func() bool { return r.get(t, run.ID).State == proto.AppJobSucceeded })
	r.env.Eventually(t, 20*time.Second, func() bool {
		names, _ := r.node.Driver.ListContainers(context.Background())
		return !slices.Contains(names, container)
	})
	if !strings.Contains(r.logs(t, run.ID), "epoch 2") {
		t.Fatal("the captured log is not served")
	}
	// The endpoint closed with the run; were it reached, the token is dead.
	req, _ := http.NewRequest(http.MethodGet, platform+"/v1/job-runs", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("an ended run's token: %d", resp.StatusCode)
		}
	}
}

// logs reads a run's log route (SSE) until it ends or holds a few lines.
func (r *labRig) logs(t *testing.T, id string) string {
	t.Helper()
	var out strings.Builder
	r.env.Eventually(t, 20*time.Second, func() bool {
		resp, err := r.api.Get("/api/v1/app-job-runs/" + id + "/logs")
		if err != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				resp.Body.Close()
			}
			return false
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && sc.Scan() {
			out.WriteString(sc.Text() + "\n")
			if strings.Contains(out.String(), "epoch 2") {
				return true
			}
		}
		return strings.Contains(out.String(), "epoch 2")
	})
	return out.String()
}

// A suite's later runs of a group keep the user its first run was created
// for, though they forward no identity (the forwarded identity expires
// after ten minutes; a suite runs for hours).
//
//	go test ./internal/integrationtest/apps/ -run TestAGroupKeepsItsUser -v
func TestAGroupKeepsItsUser(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("suite-2", testenv.WithGPUs(1, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "suite-2")
	env.WaitNodeGPUs(t, "suite-2", 1)
	var mu sync.Mutex
	started := map[string]runtime.WorkloadSpec{}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		started[s.Name] = s
		mu.Unlock()
	})
	node.Driver.SetEngineHandler(func(testenv.EngineInstance) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	})
	env.Eventually(t, 10*time.Second, func() bool { return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapAppJobs) })
	api := env.API(t)
	body, _ := json.Marshal(importRequest(t, suiteApp, false))
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"suite","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)
	env.Eventually(t, 30*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + inst.ID)
		return err == nil && decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
	})
	mu.Lock()
	residentEnv := started[proto.AppContainerPrefix+inst.ID].Env
	mu.Unlock()
	url, token, secret := residentEnv["PLATFORM_URL"], residentEnv["PLATFORM_TOKEN"], residentEnv["IDENTITY_SECRET"]
	now := time.Now()
	onBehalf := appentry.SignIdentity(appentry.Identity{UserID: 1, Username: "admin", Role: "admin", Instance: inst.Name,
		IssuedAt: now.Unix(), Expires: now.Add(appentry.IdentityTTL).Unix()}, secret)
	post := func(header bool) dto.AppJobRun {
		t.Helper()
		var run dto.AppJobRun
		env.Eventually(t, 10*time.Second, func() bool {
			req, _ := http.NewRequest(http.MethodPost, url+"/v1/job-runs",
				strings.NewReader(`{"job":"check","gpus":{"rule":"count","count":1},"group":"suite-1","wait":{"timeout_seconds":600}}`))
			req.Header.Set("Authorization", "Bearer "+token)
			if header {
				req.Header.Set(appentry.OnBehalfOfHeader, onBehalf)
			}
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				return false
			}
			run = decode[dto.AppJobRun](t, resp, http.StatusCreated)
			return true
		})
		return run
	}
	first := post(true)
	if first.CreatedBy == nil || first.CreatedBy.ID != 1 {
		t.Fatalf("first = %+v", first)
	}
	// The card is taken: the later run waits, and is the user's.
	later := post(false)
	if later.CreatedBy == nil || later.CreatedBy.ID != 1 || later.State != proto.AppJobWaiting {
		t.Fatalf("a later run of the group = %+v", later)
	}
}
