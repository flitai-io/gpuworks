package api

import (
	"fmt"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
)

func TestSGLangDistributedGuardChecksWorkerRank(t *testing.T) {
	r := newAutoRig(t, 2)
	image := "lmsysorg/sglang:v0.5.6"
	tpl := distributedGuardTemplate(t, r, "sglang", image, "def resolve(gpu):\n    if gpu.nnodes != 2: return reject('requires two hosts')\n    return {}")
	request := func(extra string) string {
		return fmt.Sprintf(`{"name":"sg-ranks","model_id":%d,"engine":"sglang","image":%q,"template_id":%d,"template_spec_source":"upstream","template_spec_name":"trial","nnodes":2,"node_uuid":"au-1","node_uuids":["au-1","au-2"],"placement_mode":"manual","placement":{"tp":2,"pp":1},"extra_args":%q}`, r.modelID, image, tpl, extra)
	}
	bad := request("--node-rank 0")
	status, _, ev := autoEvaluate(t, r, bad)
	if status != 200 || ev.OK || !strings.Contains(fmt.Sprint(ev.Errors), "rank 1") {
		t.Fatalf("bad preview %d %+v", status, ev.Errors)
	}
	rec, _ := r.create(t, bad)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "rank 1") || r.deployments(t) != 0 {
		t.Fatalf("bad create %d %s", rec.Code, rec.Body)
	}
	good := request("")
	status, _, ev = autoEvaluate(t, r, good)
	if status != 200 || !ev.OK || len(ev.RankCommands) != 2 {
		t.Fatalf("valid preview %d %+v", status, ev.Errors)
	}
	for i, rank := range ev.RankCommands {
		if n, ok := deploy.LaunchFlag(rank.Command, "--node-rank"); !ok || n != fmt.Sprint(i) {
			t.Fatalf("rank %d command %q", i, rank.Command)
		}
	}
	r.mustCreate(t, good)
}
