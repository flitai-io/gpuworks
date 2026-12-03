//go:build docker

package l3

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
)

// endpointJobApp is a job that reaches the model gateway and does not ask
// for the host network: its endpoint URL is on the node's loopback all the
// same.
const endpointJobApp = `name: scorer
x-gpuworks: {schema: 2, title: {en: Scorer, zh: Scorer}, description: {en: Scores, zh: Scores}}
services:
  score:
    image: busybox:1.36
    profiles: [job]
    environment:
      - BASE=${GPUWORKS_GATEWAY_URL:-http://localhost:8000/v1}
    x-gpuworks:
      gateway: true
      job:
        title: {en: Score, zh: Score}
        gpus: {min: 0}
`

// A job that declares gateway without network: host reaches its node-local
// endpoint from its real container: the platform runs it on the host
// network (appspec JobHostNetwork, which the server's rendering of a run
// reads), so http://127.0.0.1:<port> is the agent's listener. The same
// container on a bridge cannot reach it, which is why.
//
//	go test -tags=docker ./test/l3/ -run TestDockerJobReachesItsEndpointWithoutAskingForTheHostNetwork -v
func TestDockerJobReachesItsEndpointWithoutAskingForTheHostNetwork(t *testing.T) {
	spec, problems := appspec.Lint([]byte(endpointJobApp), nil)
	if len(problems) > 0 {
		t.Fatalf("app file: %+v", problems)
	}
	svc, ok := spec.Service("score")
	if !ok || svc.Job == nil || svc.Job.Network != "" {
		t.Fatalf("the job asks for the host network itself: %+v", svc)
	}
	r := newJobRig(t)
	const key = "gpw-l3-run-key"
	hub := newStubGateway(t, key)
	r.m.BindGateway(hub.open)

	start := func(hostNetwork bool) proto.AppJobRun {
		port := reservePort(t)
		url := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
		run := r.run(t, `wget -q -T 5 -O - --header "Authorization: Bearer $OPENAI_API_KEY" "$OPENAI_BASE_URL/models" | grep -q stub-model`)
		run.EndpointPort, run.HostNetwork = port, hostNetwork
		run.Env["OPENAI_BASE_URL"], run.Env["OPENAI_API_KEY"] = url, key
		r.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		return run
	}

	t.Run("on_the_platform_the_job_reaches_its_endpoint", func(t *testing.T) {
		run := start(svc.JobHostNetwork())
		if !run.HostNetwork {
			t.Fatal("the platform does not run the job on the host network")
		}
		if st := r.wait(t, run.ID, final, 90*time.Second); st.State != proto.AppJobSucceeded {
			t.Fatalf("final = %+v: the job did not reach its endpoint", st)
		}
		if hub.requests() == 0 {
			t.Fatal("no request reached the gateway")
		}
	})

	t.Run("on_a_bridge_the_endpoint_is_out_of_reach", func(t *testing.T) {
		before := hub.requests()
		run := start(false)
		if st := r.wait(t, run.ID, final, 90*time.Second); st.State != proto.AppJobFailed {
			t.Fatalf("final = %+v: a bridged job reached the node's loopback", st)
		}
		if hub.requests() != before {
			t.Fatal("a bridged job's request reached the gateway")
		}
	})
}
