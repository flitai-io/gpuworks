package api

import (
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A job run that holds no card (a job whose minimum is 0, run without
// picking any) leaves the overview as it was: its node's cards stay free,
// the run is not listed, and no card is counted as a job run's.
func TestSchedulingOverviewIgnoresAJobRunWithoutCards(t *testing.T) {
	rig := newOverviewRig(t)
	n, err := rig.st.RegisterNode("zero-gpu", store.HashToken("zero-gpu"), "zero-gpu")
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.DB().Create(&store.GPU{NodeID: n.ID, Index: 0, Ident: "zero-gpu-0", Name: "L20", MemoryTotal: 48 * gib}).Error; err != nil {
		t.Fatal(err)
	}
	cpuOnly, err := rig.st.RegisterNode("zero-cpu", store.HashToken("zero-cpu"), "zero-cpu")
	if err != nil {
		t.Fatal(err)
	}
	box, err := auth.NewSecretbox("overview-cpu-runs-master-secret-0123")
	if err != nil {
		t.Fatal(err)
	}
	rig.st.SetSecretbox(box)
	if _, err := rig.st.PutApp(approw.App{Name: "tools", Source: approw.SourceImported, Compose: "name: tools\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.CreateAppInstance(approw.NewInstance{ID: "app-0123456789ac", Name: "tools", App: "tools", NodeID: n.ID, UserID: 1}); err != nil {
		t.Fatal(err)
	}
	for i, node := range []uint{n.ID, cpuOnly.ID} {
		if _, err := rig.st.CreateAppJobRun(approw.NewJobRun{
			ID: fmt.Sprintf("jobrun-00000000000%d", i), InstanceID: "app-0123456789ac", App: "tools", Job: "convert", NodeID: node,
			Image: "python:3.12-slim", ContentDigest: "x",
		}); err != nil {
			t.Fatal(err)
		}
	}
	rig.h = Router(rig.deps)
	out, _ := rig.overview(t)
	if len(out.JobRuns) != 0 || out.Summary.JobRun != 0 {
		t.Fatalf("job runs = %+v, summary %+v", out.JobRuns, out.Summary)
	}
	for _, node := range out.Nodes {
		if node.UUID != "zero-gpu" && node.UUID != "zero-cpu" {
			continue // the rig's own nodes
		}
		for _, card := range node.Cards {
			if card.JobRun != nil || out.States[card.State] != "free" {
				t.Fatalf("node %s card %d: state %s run %v", node.UUID, card.Index, out.States[card.State], card.JobRun)
			}
		}
	}
	assertCardStatesMatchSummary(t, out)
}
