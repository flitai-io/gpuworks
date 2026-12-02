package apps

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// labApp has a job whose result_page is the resident service's page run,
// which takes the run's ID as its one parameter id.
const labApp = `name: lab
x-gpuworks:
  schema: 2
  title: {en: Lab, zh: 实验}
  description: {en: Lab, zh: 实验}
services:
  web:
    image: example/lab:1
    x-gpuworks:
      web:
        health_path: /healthz
        pages:
          - key: run
            path: /run
            title: {en: Run, zh: 运行}
            params:
              - {name: id, type: string, required: true}
  measure:
    image: example/lab:1
    profiles: [job]
    x-gpuworks:
      job:
        title: {en: Measure, zh: 测量}
        gpus: {min: 0}
        result_page: run
`

// A run of a job that names its result page carries the console address
// of that page with the run's ID as its parameter; listed or read alone,
// the same. A job that names none, or whose app no longer does, has none.
func TestJobRunCarriesItsResultURL(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	if _, err := r.importFile(t, labApp); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "lab", Name: "lab-1"})
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "measure", GPUIndexes: []int{}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := "/apps/open/lab-1/run?id=" + run.ID
	if run.ResultURL != want {
		t.Fatalf("result url = %q, want %q", run.ResultURL, want)
	}
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.ResultURL != want {
		t.Fatalf("read alone: %q", got.ResultURL)
	}
	if list, _ := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{Limit: 0, Before: ""}); len(list) != 1 || list[0].ResultURL != want {
		t.Fatalf("listed: %+v", list)
	}
	// The page resolves with that parameter, as the console opens it.
	open, problems, err := r.svc.OpenPage(t.Context(), "lab-1", "run", map[string]string{"id": run.ID})
	if err != nil || len(problems) > 0 || open.Path != "/run" || open.Query != "id="+run.ID {
		t.Fatalf("open = %+v %v %v", open, problems, err)
	}
	// Without result_page the run has no address of its own.
	if _, err := r.importFile(t, strings.Replace(labApp, "        result_page: run\n", "", 1)); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.ResultURL != "" {
		t.Fatalf("after the app dropped result_page: %q", got.ResultURL)
	}
}
