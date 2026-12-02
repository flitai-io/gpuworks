package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// startSoakRun starts a run of the soak job on cards and returns its ID.
func startSoakRun(t *testing.T, r *appsRig, instance string, cards string) string {
	t.Helper()
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+instance+"/job-runs", `{"job":"soak","gpu_indexes":`+cards+`}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var run dto.AppJobRun
	_ = json.Unmarshal(rec.Body.Bytes(), &run)
	return run.ID
}

// GET /app-job-runs lists the cluster's runs newest first, filtered and
// paged, for administrators only.
func TestListAllAppJobRuns(t *testing.T) {
	r, instance := jobsRig(t)
	first := startSoakRun(t, r, instance, "[0,1]")
	// The node reports the first canceled: its cards are free again.
	if _, err := r.st.EndAppJobRun(first, proto.AppJobCanceled, "", ""); err != nil {
		t.Fatal(err)
	}
	second := startSoakRun(t, r, instance, "[0,1]")

	page := func(query string) dto.AppJobRunPage {
		t.Helper()
		rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs"+query, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
		var out dto.AppJobRunPage
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := page("")
	if len(all.Items) != 2 || all.Items[0].ID != second || all.Items[1].ID != first || all.Next != "" {
		t.Fatalf("all = %+v", all)
	}
	one := page("?limit=1")
	if len(one.Items) != 1 || one.Items[0].ID != second || one.Next != second {
		t.Fatalf("first page = %+v", one)
	}
	if next := page("?limit=1&cursor=" + one.Next); len(next.Items) != 1 || next.Items[0].ID != first || next.Next != "" {
		t.Fatalf("second page = %+v", next)
	}
	if got := page("?state=canceled,failed"); len(got.Items) != 1 || got.Items[0].ID != first {
		t.Fatalf("canceled = %+v", got)
	}
	if got := page("?app=soak&instance=" + instance + "&job=soak&node=" + r.node.UUID); len(got.Items) != 2 {
		t.Fatalf("filtered = %+v", got)
	}
	if got := page("?group=nightly"); len(got.Items) != 0 || got.Items == nil {
		t.Fatalf("a group without runs = %+v", got)
	}
	if got := page("?app=other"); len(got.Items) != 0 || got.Items == nil {
		t.Fatalf("no match = %+v", got)
	}
	for _, bad := range []struct{ query, name string }{
		{"?state=sleeping", "state"}, {"?group=Night%20ly", "group"}, {"?node=missing", "node"}, {"?cursor=x", "cursor"},
		{"?cursor=jobrun-000000000000", "cursor"},
	} {
		rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs"+bad.query, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ErrorListFilterInvalid) || !strings.Contains(rec.Body.String(), `"name":"`+bad.name+`"`) {
			t.Errorf("%s: %d %s", bad.query, rec.Code, rec.Body)
		}
	}
	for _, bad := range []string{"?limit=0", "?limit=201"} {
		if rec := r.do(r.session, http.MethodGet, "/api/v1/app-job-runs"+bad, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	if rec := r.do(r.viewer, http.MethodGet, "/api/v1/app-job-runs", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", rec.Code)
	}
	if rec := r.do("", http.MethodGet, "/api/v1/app-job-runs", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}

// The dashboard's tasks count the job runs that have not ended, for
// administrators; a viewer's answer carries null.
func TestDashboardCountsJobRuns(t *testing.T) {
	r, instance := jobsRig(t)
	startSoakRun(t, r, instance, "[0,1]")
	read := func(session string) map[string]any {
		t.Helper()
		rec := r.do(session, http.MethodGet, "/api/v1/dashboard/summary", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("summary: %d %s", rec.Code, rec.Body)
		}
		var out struct {
			Tasks map[string]any `json:"tasks"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Tasks
	}
	if got := fmt.Sprint(read(r.session)["app_job_runs"]); got != "map[active:0 waiting:1]" {
		t.Fatalf("admin job runs = %s", got)
	}
	if v, ok := read(r.viewer)["app_job_runs"]; !ok || v != nil {
		t.Fatalf("viewer job runs = %v (present %v), want null", v, ok)
	}
}

// The residency timeline shows the cards a job run holds, in a quick window
// as in a custom range, naming the run to administrators only.
func TestTimelineShowsJobRunSegments(t *testing.T) {
	r, instance := jobsRig(t)
	run := startSoakRun(t, r, instance, "[0,1]")
	// A quick window ends at the current whole second: the run started a
	// minute before it.
	if err := r.st.DB().Exec("UPDATE app_job_runs SET created_at = ? WHERE id = ?", time.Now().UTC().Add(-time.Minute), run).Error; err != nil {
		t.Fatal(err)
	}
	deps := r.deps
	deps.SchedulingActivity = replayActivity{r.st}
	r.h = Router(deps)
	read := func(session string) dto.SchedulingTimeline {
		t.Helper()
		rec := r.do(session, http.MethodGet, "/api/v1/scheduling/timeline?window=1h&node="+r.node.UUID, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("timeline: %d %s", rec.Code, rec.Body)
		}
		var out dto.SchedulingTimeline
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	held := map[int]dto.TimelineSegment{}
	for _, gpu := range read(r.session).Nodes[0].GPUs {
		for _, seg := range gpu.Segments {
			if seg.State == TimelineStateJobRun {
				held[gpu.Index] = seg
			}
		}
	}
	if len(held) != 2 || held[0].JobRun == nil || held[0].JobRun.ID != run || held[0].JobRun.Link != "/tasks/job-runs/"+run || held[0].Instance == "" {
		t.Fatalf("admin segments = %+v", held)
	}
	for _, gpu := range read(r.viewer).Nodes[0].GPUs {
		for _, seg := range gpu.Segments {
			if seg.State == TimelineStateJobRun && (seg.JobRun != nil || seg.Instance != "") {
				t.Fatalf("viewer sees the run: %+v", seg)
			}
		}
	}
}
