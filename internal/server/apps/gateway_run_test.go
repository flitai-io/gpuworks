package apps

import (
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// A job run's endpoint reaches /v1 with the run's gateway key only, from a
// node a rank of it runs on, while it has not ended; the request goes on
// with the instance's own gateway key (its usage is the instance's).
func TestGatewayAdmitsAJobRunsKeyAsItsInstance(t *testing.T) {
	g := newGatewayRig(t)
	_, inst, modelID := setupTrainer(t, g.rig)
	run, err := g.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "train", Params: map[string]string{"BASE": itoa(modelID)},
		NodeUUID: g.a.UUID, GPUIndexes: []int{0}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	key := "sk-gwjob-" + run.ID
	if status, code := g.request(t, g.a.UUID, run.ID, key); status != http.StatusOK {
		t.Fatalf("the run's key: %d %s", status, code)
	}
	instanceKey, err := g.st.AppGatewayKey(inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	reached := strings.Join(g.reached, "|")
	g.mu.Unlock()
	if reached != "/v1/models Bearer "+instanceKey {
		t.Fatalf("reached = %s", reached)
	}
	for name, tc := range map[string]struct{ node, key string }{
		"another run's key":  {g.a.UUID, "sk-gwjob-jobrun-ffffffffffff"},
		"the instance's key": {g.a.UUID, instanceKey},
		"no key":             {g.a.UUID, ""},
		"another node":       {g.b.UUID, key},
	} {
		if status, code := g.request(t, tc.node, run.ID, tc.key); status != http.StatusUnauthorized || code != messages.ErrorUnauthorized {
			t.Fatalf("%s: %d %s", name, status, code)
		}
	}
	if _, err := g.st.EndAppJobRun(run.ID, proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	if status, _ := g.request(t, g.a.UUID, run.ID, key); status != http.StatusUnauthorized {
		t.Fatalf("an ended run's key: %d", status)
	}
}
