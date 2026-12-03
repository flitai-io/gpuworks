package api

import (
	"fmt"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A card a job run holds is named in the overview: the run with its app,
// job and instance, and the card pointing at it, so it no longer reads as
// busy with no one on it, and the card is in state job_run, not serving.
// The card next to it stays free.
func TestSchedulingOverviewNamesTheJobRunHoldingACard(t *testing.T) {
	rig := newOverviewRig(t)
	n, err := rig.st.RegisterNode("gpu-j", store.HashToken("gpu-j"), "gpu-j")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := rig.st.DB().Create(&store.GPU{NodeID: n.ID, Index: i, Ident: fmt.Sprintf("gpu-j-%d", i), Name: "L20", MemoryTotal: 48 * gib}).Error; err != nil {
			t.Fatal(err)
		}
	}
	box, err := auth.NewSecretbox("overview-job-runs-master-secret-0123")
	if err != nil {
		t.Fatal(err)
	}
	rig.st.SetSecretbox(box) // an instance's gateway key is sealed with it
	if _, err := rig.st.PutApp(approw.App{Name: "acceptance", Source: approw.SourceBuiltin, Compose: "name: acceptance\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.CreateAppInstance(approw.NewInstance{ID: "app-0123456789ab", Name: "burn-lab", App: "acceptance", NodeID: n.ID, UserID: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.CreateAppJobRun(approw.NewJobRun{
		ID: "jobrun-0123456789ab", InstanceID: "app-0123456789ab", App: "acceptance", Job: "burn", NodeID: n.ID,
		GPUCount: 1, Cards: []approw.JobCard{{Index: 1}}, Image: "gpuworks/app-acceptance:0.2.0", ContentDigest: "x",
	}); err != nil {
		t.Fatal(err)
	}
	rig.h = Router(rig.deps) // a fresh cache: the rows were written past the bus
	out, _ := rig.overview(t)
	if len(out.JobRuns) != 1 || out.JobRuns[0].ID != "jobrun-0123456789ab" || out.JobRuns[0].App != "acceptance" ||
		out.JobRuns[0].Job != "burn" || out.JobRuns[0].InstanceID != "app-0123456789ab" || out.JobRuns[0].InstanceName != "burn-lab" {
		t.Fatalf("job runs = %+v", out.JobRuns)
	}
	var cards []string
	for _, node := range out.Nodes {
		if node.UUID != "gpu-j" {
			continue
		}
		for _, card := range node.Cards {
			run := "none"
			if card.JobRun != nil {
				run = fmt.Sprint(*card.JobRun)
			}
			cards = append(cards, fmt.Sprintf("%d state=%s run=%s occupants=%v", card.Index, out.States[card.State], run, card.Occupants))
		}
	}
	// The card is the run's: its own state, not serving, counted in the
	// summary's job_run bucket and not as allocated to deployments.
	want := []string{"0 state=free run=none occupants=[]", "1 state=job_run run=0 occupants=[]"}
	if !slices.Equal(cards, want) {
		t.Fatalf("gpu-j cards = %v\nwant %v", cards, want)
	}
	if out.Summary.JobRun != 1 {
		t.Fatalf("summary = %+v, want one card held by a job run", out.Summary)
	}
	assertCardStatesMatchSummary(t, out)

	// A workspace of the same instance takes card 0: the card is in state
	// workspace and names it, the run's card is unchanged.
	if _, err := rig.st.CreateAppWorkspace(approw.NewWorkspace{
		Workspace: approw.Workspace{ID: "ws-0123456789ab", InstanceID: "app-0123456789ab", App: "acceptance", Name: "dev", NodeID: n.ID,
			Image: "example/dev:1", Cards: approw.WorkspaceCards{Indexes: []int{0}}},
		PortStart: 28200, PortEnd: 28999,
	}); err != nil {
		t.Fatal(err)
	}
	rig.h = Router(rig.deps)
	out, _ = rig.overview(t)
	if len(out.Workspaces) != 1 || out.Workspaces[0].ID != "ws-0123456789ab" || out.Workspaces[0].Name != "dev" || out.Workspaces[0].App != "acceptance" ||
		out.Workspaces[0].InstanceID != "app-0123456789ab" || out.Workspaces[0].InstanceName != "burn-lab" {
		t.Fatalf("workspaces = %+v", out.Workspaces)
	}
	cards = nil
	for _, node := range out.Nodes {
		if node.UUID != "gpu-j" {
			continue
		}
		for _, card := range node.Cards {
			held := "none"
			switch {
			case card.JobRun != nil:
				held = "run " + fmt.Sprint(*card.JobRun)
			case card.Workspace != nil:
				held = "workspace " + fmt.Sprint(*card.Workspace)
			}
			cards = append(cards, fmt.Sprintf("%d state=%s %s", card.Index, out.States[card.State], held))
		}
	}
	want = []string{"0 state=workspace workspace 0", "1 state=job_run run 0"}
	if !slices.Equal(cards, want) {
		t.Fatalf("gpu-j cards = %v\nwant %v", cards, want)
	}
	if out.Summary.Workspace != 1 || out.Summary.JobRun != 1 {
		t.Fatalf("summary = %+v", out.Summary)
	}
	assertCardStatesMatchSummary(t, out)
}
