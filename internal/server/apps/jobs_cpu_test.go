package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A job whose minimum is 0 cards: the options say cards are optional with
// a minimum of 0, and a node with no card at all takes a run. Such a run
// holds no card (no claim row) and its node is sent no card; cards picked
// anyway are held like any job's.
func TestZeroGPUJobRunsOnANodeWithoutCards(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	r.connect(t, r.b, proto.CapApps, proto.CapAppJobs)
	r.cards(t, r.a, 0, 1) // node b has no card at all
	r.install(t, "tools", false)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "tools", NodeUUID: r.a.UUID})

	opts, err := r.svc.JobOptions(t.Context(), inst.ID, "convert")
	if err != nil {
		t.Fatal(err)
	}
	if opts.GPUsMin != 0 || !opts.GPUsOptional || opts.GPUsDefault != dto.AppJobGPUsDefaultNone || opts.Job.GPUs != 0 {
		t.Fatalf("options gpus: min %d optional %v default %q job %d", opts.GPUsMin, opts.GPUsOptional, opts.GPUsDefault, opts.Job.GPUs)
	}
	byNode := map[string]dto.AppJobNodeOption{}
	for _, n := range opts.Nodes {
		byNode[n.NodeUUID] = n
	}
	if b := byNode[r.b.UUID]; !b.Eligible || b.Reason != "" || len(b.Cards) != 0 {
		t.Fatalf("node without cards = %+v", b)
	}
	if a := byNode[r.a.UUID]; !a.Eligible || len(a.Cards) != 2 {
		t.Fatalf("node with cards = %+v", a)
	}

	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "convert", NodeUUID: r.b.UUID, GPUIndexes: []int{}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.NodeUUID != r.b.UUID || run.GPUCount != 0 || len(run.GPUIndexes) != 0 {
		t.Fatalf("run = %+v", run)
	}
	var claims int64
	if err := r.st.DB().Model(&store.AppJobRunCard{}).Where("run_id = ?", run.ID).Count(&claims).Error; err != nil {
		t.Fatal(err)
	}
	if claims != 0 {
		t.Fatalf("a run without cards holds %d card rows", claims)
	}
	sent, err := r.svc.NodeJobRuns(r.b.ID)
	if err != nil || len(sent) != 1 || sent[0].ID != run.ID || len(sent[0].GPUIndexes) != 0 || len(sent[0].GPUIdents) != 0 {
		t.Fatalf("node b is sent %+v, %v", sent, err)
	}

	// Cards picked for an optional job are held as any job's.
	withCard, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "convert", NodeUUID: r.a.UUID, GPUIndexes: []int{1}}, 0)
	if err != nil || withCard.GPUCount != 1 || len(withCard.GPUIndexes) != 1 || withCard.GPUIndexes[0] != 1 {
		t.Fatalf("run with a card = %+v, %v", withCard, err)
	}
	opts, _ = r.svc.JobOptions(t.Context(), inst.ID, "convert")
	for _, n := range opts.Nodes {
		if n.NodeUUID == r.a.UUID && (len(n.Cards) != 1 || n.Cards[0].Index != 0) {
			t.Fatalf("idle cards of a after the run took card 1 = %+v", n.Cards)
		}
	}
}
