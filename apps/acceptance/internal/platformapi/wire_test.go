package platformapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The wire JSON below is copied from the platform's own DTO tests
// (internal/server/api/dto/app_platform_test.go): what the platform
// answers decodes into the app's types, and what the app sends is a
// request the platform's strict decoder takes.

const runWire = `{"id":"jobrun-0123456789ab","instance_id":"app-0123456789ab","app":"acceptance","job":"burn",` +
	`"state":"succeeded","exit_code":0,"failure":null,"progress":0,"node_uuid":"n-1","node_name":"gpu-1","gpu_count":2,` +
	`"gpu_indexes":[1,3],"params":{},"image":"x:1","content_digest":"abc","cancelable":false,"deletable":true,` +
	`"created_at":"2026-12-01T00:00:00Z","started_at":null,"finished_at":null,"updated_at":"2026-12-01T00:00:00Z",` +
	`"ranks":[{"rank":0,"node_uuid":"n-1","node_name":"gpu-1","gpu_indexes":[1,3],"state":"succeeded","exit_code":0,"failure":null,` +
	`"result":{"verdict":"warn","consistent":true,"headline":null,"checks":[]}}],"result_url":"",` +
	`"created_via":"app","created_by":{"id":7,"username":"alice"},"group":"suite-1",` +
	`"result":{"verdict":"warn","consistent":true,"headline":{"label":{"en":"Max temperature","zh":"最高温度"},"value":91,"unit":"C"},` +
	`"checks":[{"id":"temp","status":"warn","entity":{"kind":"gpu","gpu_index":1},"code":"GPU_HOT","params":{"limit":"85"},` +
	`"metrics":[{"name":"max_temperature","value":91,"unit":"C"}],"title":{"en":"Temperature","zh":"温度"}},` +
	`{"id":"node","status":"pass","entity":null,"code":"","params":{},"metrics":[],"title":{"en":"","zh":""}}]},` +
	`"result_warnings":[{"code":"APP_JOB_RESULT_INVALID","params":{"path":"verdict","rank":"1","reason":"schema"},"message":"m"}]}`

const groupWire = `{"group":"suite-1","instance_id":"app-0123456789ab","total":3,"active":1,` +
	`"counts":{"pending":1,"succeeded":2},"first_created_at":"2026-12-01T00:00:00Z","last_created_at":"2026-12-01T00:01:00Z",` +
	`"last_finished_at":null}`

const nodeWire = `{"node_uuid":"n-1","node_name":"gpu-1","online":true,"accelerator_vendor":"nvidia",` +
	`"gpus":[{"index":0,"name":"H100","memory_bytes":85899345920,"idle":true},{"index":1,"name":"H100","memory_bytes":85899345920,"idle":false}],` +
	`"network_groups":["network-3"]}`

func TestDecodesThePlatformsWire(t *testing.T) {
	var r Run
	if err := json.Unmarshal([]byte(runWire), &r); err != nil {
		t.Fatal(err)
	}
	if r.ID != "jobrun-0123456789ab" || r.State != StateSucceeded || *r.ExitCode != 0 || r.Group != "suite-1" || r.Result.Verdict != "warn" ||
		*r.Result.Checks[0].Entity.GPUIndex != 1 || r.Result.Checks[1].Entity != nil || r.Ranks[0].Result.Verdict != "warn" ||
		len(r.NodeUUIDs()) != 1 || !Final(r.State) || r.Result.Headline.Unit != "C" {
		t.Fatalf("%+v", r)
	}
	var g Group
	if err := json.Unmarshal([]byte(groupWire), &g); err != nil || g.Total != 3 || g.Active != 1 || g.Counts["succeeded"] != 2 || g.LastFinishedAt != nil {
		t.Fatalf("%+v %v", g, err)
	}
	var n Node
	if err := json.Unmarshal([]byte(nodeWire), &n); err != nil || len(n.IdleGPUs()) != 1 || n.IdleGPUs()[0] != 0 || n.AcceleratorVendor != "nvidia" {
		t.Fatalf("%+v %v", n, err)
	}
}

// What the app sends: only fields of the platform's request, with the
// shapes of its wire test ({"gpus":{"rule":"all_idle","equalize":true}}).
func TestEncodesRequestsThePlatformTakes(t *testing.T) {
	raw, _ := json.Marshal(CreateRun{Job: "burn", Params: map[string]string{"SECONDS": "60"}, NodeUUID: "n-1", GPUs: &GPURule{Rule: RuleAllIdle, Equalize: true}, Group: "suite-1"})
	if string(raw) != `{"job":"burn","params":{"SECONDS":"60"},"node_uuid":"n-1","gpus":{"rule":"all_idle","equalize":true},"group":"suite-1"}` {
		t.Fatalf("%s", raw)
	}
	raw, _ = json.Marshal(CreateRun{Job: "allreduce", Ranks: []RankPlacement{{NodeUUID: "n-1", GPUs: &GPURule{Rule: RuleCount, Count: 2}}, {NodeUUID: "n-2", GPUIndexes: []int{0, 1}}}})
	if string(raw) != `{"job":"allreduce","ranks":[{"node_uuid":"n-1","gpus":{"rule":"count","count":2}},{"node_uuid":"n-2","gpu_indexes":[0,1]}]}` {
		t.Fatalf("%s", raw)
	}
}

// The client sends the token and the forwarded identity, pages through a
// group's runs with before=, and turns the platform's error body into an
// *Error whose Busy and Retry-After the suite reacts to.
func TestClient(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization")+" "+r.Header.Get(OnBehalfOfHeader))
		switch {
		case r.Method == http.MethodPost:
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"node n-1 has 0 idle cards","code":"APP_JOB_CARDS_SHORT","params":{"node":"n-1","idle":0,"want":1}}`))
		case r.URL.Query().Get("before") == "":
			items := make([]string, PageSize)
			for i := range items {
				items[i] = `{"id":"jobrun-` + strings.Repeat("a", 11) + string(rune('a'+i%26)) + `"}`
			}
			items[PageSize-1] = `{"id":"jobrun-last00000000"}`
			_, _ = w.Write([]byte(`{"items":[` + strings.Join(items, ",") + `]}`))
		default:
			_, _ = w.Write([]byte(`{"items":[{"id":"jobrun-000000000001"}]}`))
		}
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/platform", Token: "gwplat_x", HTTP: &http.Client{Timeout: 5 * time.Second}}
	runs, err := c.GroupRuns(context.Background(), "g", 10)
	if err != nil || len(runs) != PageSize+1 || !strings.Contains(seen[1], "before=jobrun-last00000000") || !strings.Contains(seen[0], "Bearer gwplat_x") {
		t.Fatalf("%d %v %v", len(runs), err, seen)
	}
	_, err = c.StartRun(context.Background(), CreateRun{Job: "burn"}, "ident")
	e, ok := AsError(err)
	if !ok || e.Status != 409 || e.Code != CodeCardsShort || !e.Busy() || e.Transient() || e.RetryAfter != 3*time.Second || !strings.HasSuffix(seen[2], " ident") {
		t.Fatalf("%+v %v", e, seen)
	}
	down := &Client{URL: "http://127.0.0.1:1/platform", Token: "x"}
	if _, err := down.Nodes(context.Background()); err == nil {
		t.Fatal("no error")
	} else if e, _ := AsError(err); !e.Transient() {
		t.Fatalf("%+v", e)
	}
	if _, ok := FromEnv(func(string) (string, bool) { return "", false }); ok {
		t.Fatal("client without the platform")
	}
}
