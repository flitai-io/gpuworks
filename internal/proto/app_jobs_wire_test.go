package proto

import (
	"encoding/json"
	"reflect"
	"testing"
)

// A job run as the server writes it, every key as the wire spells it, the
// optional ones left out when empty; an ended run is its ID and done.
func TestAppJobRunWire(t *testing.T) {
	raw := `{"id":"jobrun-0123456789ab","instance":"app-0123456789ab","app":"acceptance","job":"burn","started":true,"cancel":true,"cancel_grace_seconds":30,` +
		`"image":"gpuworks/app-acceptance:0.2.0","image_pull_candidates":[{"ref":"mirror.example/app-acceptance:0.2.0"}],"command":["acceptance-app","burn"],` +
		`"env":{"DURATION":"600","GPUWORKS_JOB_RUN_ID":"jobrun-0123456789ab"},"mounts":[{"storage_id":2,"rel":".gpuworks/apps/acceptance","target":"/data"}],` +
		`"gpu_indexes":[1,3],"gpu_idents":["GPU-b","GPU-d"],"host_network":true}`
	var got AppJobRun
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := AppJobRun{
		ID: "jobrun-0123456789ab", Instance: "app-0123456789ab", App: "acceptance", Job: "burn", Started: true, Cancel: true, CancelGraceSeconds: 30,
		Image: "gpuworks/app-acceptance:0.2.0", ImagePullCandidates: []ImagePullCandidate{{Ref: "mirror.example/app-acceptance:0.2.0"}},
		Command: []string{"acceptance-app", "burn"}, Env: map[string]string{"DURATION": "600", "GPUWORKS_JOB_RUN_ID": "jobrun-0123456789ab"},
		Mounts:     []AppMount{{StorageID: 2, Rel: ".gpuworks/apps/acceptance", Target: "/data"}},
		GPUIndexes: []int{1, 3}, GPUIdents: []string{"GPU-b", "GPU-d"}, HostNetwork: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v", got)
	}
	out, _ := json.Marshal(got)
	if string(out) != raw {
		t.Fatalf("round trip = %s", out)
	}
	done, _ := json.Marshal(AppJobRun{ID: "jobrun-0123456789ab", Instance: "app-0123456789ab", App: "a", Job: "j", Done: true})
	if string(done) != `{"id":"jobrun-0123456789ab","instance":"app-0123456789ab","app":"a","job":"j","done":true}` {
		t.Fatalf("done wire = %s", done)
	}
	update, _ := json.Marshal(StateUpdate{RemovedAppJobRuns: []string{"jobrun-0123456789ab"}, ImageRefs: []string{}})
	if string(update) != `{"image_refs":[],"removed_app_job_runs":["jobrun-0123456789ab"]}` {
		t.Fatalf("update wire = %s", update)
	}
}

func TestAppJobRunStatusWireAndIDs(t *testing.T) {
	code := 3
	failed, _ := json.Marshal(AppJobRunStatus{ID: "jobrun-0123456789ab", State: AppJobFailed, ExitCode: &code, Code: ErrorAppJobExited, Message: "the job exited with code 3"})
	if string(failed) != `{"id":"jobrun-0123456789ab","state":"failed","exit_code":3,"code":"APP_JOB_EXITED","message":"the job exited with code 3"}` {
		t.Fatalf("failed wire = %s", failed)
	}
	zero := 0
	ok, _ := json.Marshal(AppJobRunStatus{ID: "jobrun-0123456789ab", State: AppJobSucceeded, ExitCode: &zero})
	if string(ok) != `{"id":"jobrun-0123456789ab","state":"succeeded","exit_code":0}` {
		t.Fatalf("succeeded wire = %s (an exit code of 0 must stay on the wire)", ok)
	}
	for id, valid := range map[string]bool{
		"jobrun-0123456789ab": true, "jobrun-0123456789AB": false, "app-0123456789ab": false, "jobrun-../../etc": false, "jobrun-0123456789abc": false,
	} {
		if ValidAppJobRunID(id) != valid {
			t.Errorf("ValidAppJobRunID(%q) = %v", id, !valid)
		}
	}
	for state, final := range map[string]bool{AppJobPending: false, AppJobPulling: false, AppJobRunning: false, AppJobCanceling: false,
		AppJobSucceeded: true, AppJobFailed: true, AppJobCanceled: true} {
		if AppJobRunFinal(state) != final {
			t.Errorf("AppJobRunFinal(%s) = %v", state, !final)
		}
	}
}
