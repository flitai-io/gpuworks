package apps

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// The query reaches the store as a window: phases pick the halves, Since
// cuts the ended runs and never those in progress, the node filter is the
// node's ranks, a cursor cuts after the row it names, and at most limit+1
// rows come back.
func TestJobRunTasksFollowTheQuery(t *testing.T) {
	tr := newTaskRuns(t)
	ids := func(q tasks.Query) []string { return rowIDs(tr.list(t, q)) }

	if got, want := ids(tasks.Query{Phases: []string{dto.TaskPhaseEnded}}), []string{tr.canceled, tr.failed, tr.ok}; !reflect.DeepEqual(got, want) {
		t.Errorf("ended = %v, want %v", got, want)
	}
	if got, want := ids(tasks.Query{Phases: []string{dto.TaskPhasePending}}), []string{tr.pending}; !reflect.DeepEqual(got, want) {
		t.Errorf("pending = %v, want %v", got, want)
	}
	if got, want := ids(tasks.Query{Phases: []string{dto.TaskPhaseRunning, dto.TaskPhaseStopping}}), []string{tr.canceling, tr.running}; !reflect.DeepEqual(got, want) {
		t.Errorf("running and stopping = %v, want %v", got, want)
	}
	// Ended runs older than Since are out, runs in progress stay.
	if got, want := ids(tasks.Query{Since: time.Now().Add(time.Hour)}), []string{tr.canceling, tr.running, tr.pending}; !reflect.DeepEqual(got, want) {
		t.Errorf("since the future = %v, want %v", got, want)
	}
	if got := ids(tasks.Query{NodeID: tr.a.ID}); len(got) != len(tr.all) {
		t.Errorf("node a = %v", got)
	}
	if got := ids(tasks.Query{NodeID: tr.b.ID}); len(got) != 0 {
		t.Errorf("node b = %v", got)
	}
	if got := ids(tasks.Query{Text: "bur"}); len(got) != len(tr.all) {
		t.Errorf("text bur = %v", got)
	}
	if got := ids(tasks.Query{Text: "zzz"}); len(got) != 0 {
		t.Errorf("text zzz = %v", got)
	}
	// Limit n reads up to n+1 rows so the merge knows more follow.
	if got := ids(tasks.Query{Limit: 2}); len(got) != 3 || got[0] != tr.canceling {
		t.Errorf("limit 2 = %v", got)
	}
	// A cursor of this kind cuts after its row; a kind that sorts before
	// this one keeps the rows at the cursor's time (this kind comes after
	// it there), one that sorts after cuts them.
	all := tr.list(t, tasks.Query{})
	at := all[2].Task.CreatedAt
	for kind, want := range map[string][]string{
		"app_job_run":   {tr.canceled, tr.failed, tr.ok},
		"agent_upgrade": {tr.pending, tr.canceled, tr.failed, tr.ok},
		"batch":         {tr.canceled, tr.failed, tr.ok},
	} {
		q := tasks.Query{Cursor: &tasks.Cursor{At: at, Kind: kind, ID: tr.pending}}
		if got := ids(q); !reflect.DeepEqual(got, want) {
			t.Errorf("cursor of kind %s at the pending run = %v, want %v", kind, got, want)
		}
	}
}

// Only administrators see job runs: they are apps', and apps are not for
// other users.
func TestJobRunTasksAreForAdministrators(t *testing.T) {
	r := newRig(t)
	p := r.svc.JobRunTasks()
	if !p.Visible(tasks.Caller{UserID: 1, Admin: true}) || p.Visible(tasks.Caller{UserID: 2}) {
		t.Errorf("visible to an administrator %v, to a user %v", p.Visible(tasks.Caller{Admin: true}), p.Visible(tasks.Caller{UserID: 2}))
	}
	for _, o := range []tasks.OccupantSource{r.svc.InstanceOccupants(), r.svc.JobRunOccupants()} {
		if !o.Visible(admin) || o.Visible(tasks.Caller{UserID: 2}) {
			t.Errorf("%s is visible to a user", o.OccupantKind())
		}
	}
}

// The cluster's job runs: filters, the node by UUID, and pages that
// continue after the last run.
func TestListJobRunsFiltersAndPages(t *testing.T) {
	tr := newTaskRuns(t)
	ids := func(req dto.AppJobRunListRequest) ([]string, string) {
		t.Helper()
		page, err := tr.svc.ListJobRuns(t.Context(), req)
		if err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		out := make([]string, 0, len(page.Items))
		for _, it := range page.Items {
			out = append(out, it.ID)
		}
		return out, page.Next
	}
	newest := []string{tr.canceling, tr.running, tr.pending, tr.canceled, tr.failed, tr.ok}
	if got, next := ids(dto.AppJobRunListRequest{}); !reflect.DeepEqual(got, newest) || next != "" {
		t.Fatalf("all = %v next %q, want %v", got, next, newest)
	}
	for name, tc := range map[string]struct {
		req  dto.AppJobRunListRequest
		want []string
	}{
		"states":    {dto.AppJobRunListRequest{States: []string{proto.AppJobFailed, proto.AppJobSucceeded}}, []string{tr.failed, tr.ok}},
		"instance":  {dto.AppJobRunListRequest{Instances: []string{tr.inst.ID}}, newest},
		"app":       {dto.AppJobRunListRequest{Apps: []string{"burn"}}, newest},
		"other app": {dto.AppJobRunListRequest{Apps: []string{"other"}}, nil},
		"job":       {dto.AppJobRunListRequest{Jobs: []string{"burn"}}, newest},
		"node":      {dto.AppJobRunListRequest{Node: tr.a.UUID}, newest},
		"node b":    {dto.AppJobRunListRequest{Node: tr.b.UUID}, nil},
	} {
		if got, _ := ids(tc.req); !reflect.DeepEqual(got, tc.want) && !(len(got) == 0 && len(tc.want) == 0) {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
	// Pages of two: Next is the last run of the page, and none on the last.
	var seen []string
	req := dto.AppJobRunListRequest{Limit: 2}
	for i := 0; i < 5; i++ {
		got, next := ids(req)
		seen = append(seen, got...)
		if next == "" {
			if len(got) == 0 {
				t.Fatal("an empty last page")
			}
			break
		}
		if next != got[len(got)-1] {
			t.Fatalf("next = %q, want the page's last run %q", next, got[len(got)-1])
		}
		req.Cursor = next
	}
	if !reflect.DeepEqual(seen, newest) {
		t.Errorf("paged = %v, want %v", seen, newest)
	}
	page, _ := tr.svc.ListJobRuns(t.Context(), dto.AppJobRunListRequest{Limit: 1})
	if len(page.Items) != 1 || page.Items[0].State != proto.AppJobCanceling || page.Items[0].InstanceID != tr.inst.ID {
		t.Errorf("a listed run = %+v", page.Items)
	}
}

func filterError(err error) (name, value string, ok bool) {
	var fe *ListFilterError
	if errors.As(err, &fe) {
		return fe.Name, fe.Value, true
	}
	return "", "", false
}

// A filter value the list does not know is a *ListFilterError naming it: a
// state outside the run states, a group that is no group name, a cursor
// that is no run ID or names a run that is gone, a node that is not one.
func TestListJobRunsRefusesUnknownFilters(t *testing.T) {
	tr := newTaskRuns(t)
	for name, tc := range map[string]struct {
		req         dto.AppJobRunListRequest
		field, text string
	}{
		"state":         {dto.AppJobRunListRequest{States: []string{proto.AppJobRunning, "paused"}}, "state", "paused"},
		"group":         {dto.AppJobRunListRequest{Group: "Team A"}, "group", "Team A"},
		"cursor syntax": {dto.AppJobRunListRequest{Cursor: "bogus"}, "cursor", "bogus"},
		"cursor gone":   {dto.AppJobRunListRequest{Cursor: "jobrun-0000000000ff"}, "cursor", "jobrun-0000000000ff"},
		"node":          {dto.AppJobRunListRequest{Node: "no-such-node"}, "node", "no-such-node"},
	} {
		page, err := tr.svc.ListJobRuns(t.Context(), tc.req)
		field, value, ok := filterError(err)
		if !ok || field != tc.field || value != tc.text {
			t.Errorf("%s: err = %v, want a list filter error on %s %q", name, err, tc.field, tc.text)
		}
		if page.Items == nil || len(page.Items) != 0 {
			t.Errorf("%s: items = %v, want an empty list", name, page.Items)
		}
	}
	// A group name filters; this rig's runs carry none.
	if page, err := tr.svc.ListJobRuns(t.Context(), dto.AppJobRunListRequest{Group: "team-a"}); err != nil || len(page.Items) != 0 {
		t.Errorf("a group: %v %v", page.Items, err)
	}
}

// The runs that have not ended are counted for the dashboard: running and
// stopping are active, pending and pulling are waiting.
func TestCountActiveJobRuns(t *testing.T) {
	tr := newTaskRuns(t)
	active, waiting, err := tr.svc.CountActiveJobRuns()
	if err != nil || active != 2 || waiting != 1 {
		t.Fatalf("active %d waiting %d err %v, want 2 and 1", active, waiting, err)
	}
	tr.report(t, tr.a, tr.running, proto.AppJobSucceeded, exit(0))
	if active, waiting, _ = tr.svc.CountActiveJobRuns(); active != 1 || waiting != 1 {
		t.Errorf("after one ended: active %d waiting %d", active, waiting)
	}
}

func TestCountActiveJobRunsWithoutRuns(t *testing.T) {
	active, waiting, err := newRig(t).svc.CountActiveJobRuns()
	if err != nil || active != 0 || waiting != 0 {
		t.Fatalf("no runs: %d %d %v", active, waiting, err)
	}
}

// What runs on a node: the app instances with their ports, and the job runs
// that have not ended with the cards their rank there holds.
func TestAppOccupantsOfANode(t *testing.T) {
	tr := newTaskRuns(t)
	insts, err := tr.svc.InstanceOccupants().NodeOccupants(t.Context(), tr.a.ID)
	if err != nil || len(insts) != 1 {
		t.Fatalf("instances = %+v %v", insts, err)
	}
	got := insts[0]
	if got.Kind != "app_instance" || got.ID != tr.inst.ID || got.Name != tr.inst.Name || got.Link != "/apps/instances/"+tr.inst.ID ||
		got.Parent == nil || got.Parent.Kind != "app" || got.Parent.ID != "burn" || got.State != tr.inst.State || got.StateLabel.EN == "" ||
		got.StartedAt == nil || got.StartedAt.Location() != time.UTC {
		t.Errorf("instance occupant = %+v", got)
	}
	var wantPorts []int
	for _, p := range []int{tr.inst.WebPort, tr.inst.GatewayPort} {
		if p > 0 {
			wantPorts = append(wantPorts, p)
		}
	}
	if !reflect.DeepEqual(got.Ports, wantPorts) {
		t.Errorf("ports = %v, want %v", got.Ports, wantPorts)
	}
	if none, err := tr.svc.InstanceOccupants().NodeOccupants(t.Context(), tr.b.ID); err != nil || len(none) != 0 {
		t.Errorf("node b instances = %+v %v", none, err)
	}

	runs, err := tr.svc.JobRunOccupants().NodeOccupants(t.Context(), tr.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]dto.NodeOccupant{}
	for _, o := range runs {
		byID[o.ID] = o
	}
	// The ended runs are gone from it; the three in progress are there.
	if len(byID) != 3 || byID[tr.ok].ID != "" || byID[tr.failed].ID != "" || byID[tr.canceled].ID != "" {
		t.Fatalf("job run occupants = %+v", runs)
	}
	for id, c := range map[string]struct {
		cards       []int
		state, en   string
		startedSeen bool
	}{
		tr.pending:   {[]int{0}, proto.AppJobPending, "Pending", false},
		tr.running:   {[]int{1}, proto.AppJobRunning, "Running", true},
		tr.canceling: {[]int{2}, proto.AppJobCanceling, "Stopping", true},
	} {
		o := byID[id]
		if o.Kind != "app_job_run" || o.Name != "burn / burn" || o.Link != "/tasks/job-runs/"+id || !reflect.DeepEqual(o.Cards, c.cards) ||
			o.State != c.state || o.StateLabel.EN != c.en || (o.StartedAt != nil) != c.startedSeen ||
			o.Parent == nil || o.Parent.Kind != "app_instance" || o.Parent.ID != tr.inst.ID || o.Parent.Name != tr.inst.Name {
			t.Errorf("%s occupant = %+v", c.state, o)
		}
		if len(o.Ports) != 0 {
			t.Errorf("a single-node run holds ports %v", o.Ports)
		}
	}
	if none, err := tr.svc.JobRunOccupants().NodeOccupants(t.Context(), tr.b.ID); err != nil || len(none) != 0 {
		t.Errorf("node b runs = %+v %v", none, err)
	}
}

// A run over two nodes is an occupant of each, with that node's cards; its
// rendezvous port is rank 0's node's alone.
func TestJobRunOccupantsOfARunOverTwoNodes(t *testing.T) {
	r, inst := collectiveRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0, 1}, []int{1, 0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := r.st.AppJobRunByID(run.ID)
	if err != nil || stored.MasterPort == 0 {
		t.Fatalf("a run over two nodes holds no master port: %+v %v", stored, err)
	}
	a, err := r.svc.JobRunOccupants().NodeOccupants(t.Context(), r.a.ID)
	if err != nil || len(a) != 1 || !reflect.DeepEqual(a[0].Cards, []int{0, 1}) || !reflect.DeepEqual(a[0].Ports, []int{stored.MasterPort}) {
		t.Errorf("node a = %+v %v", a, err)
	}
	b, err := r.svc.JobRunOccupants().NodeOccupants(t.Context(), r.b.ID)
	if err != nil || len(b) != 1 || !reflect.DeepEqual(b[0].Cards, []int{0, 1}) || len(b[0].Ports) != 0 {
		t.Errorf("node b = %+v %v", b, err)
	}
}
