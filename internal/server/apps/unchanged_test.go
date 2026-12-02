package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Importing the file already installed restarts nothing and says so by
// code, listing the instances a restart would recreate: those that run a
// container, none for an app with only jobs. A changed file says nothing.
func TestUnchangedImportSaysSoAndOffersTheRestart(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	if res, err := r.importFile(t, plainApp("", false)); err != nil || res.Notice != nil || len(res.RestartInstances) != 0 {
		t.Fatalf("first import = %+v, %v", res, err)
	}
	b := r.create(t, dto.AppInstanceCreateRequest{App: "plain", Name: "plain-b"})
	a := r.create(t, dto.AppInstanceCreateRequest{App: "plain", Name: "plain-a"})
	res, err := r.importFile(t, plainApp("", false))
	if err != nil {
		t.Fatal(err)
	}
	if res.Notice == nil || res.Notice.Code != messages.NoticeAppImportUnchanged || res.Notice.Params["app"] != "plain" || res.Notice.Params["instances"] != "2" {
		t.Fatalf("notice = %+v", res.Notice)
	}
	if res.Recreated != 0 || len(res.RestartInstances) != 2 || res.RestartInstances[0].ID != a.ID || res.RestartInstances[1].ID != b.ID {
		t.Fatalf("restart instances = %+v", res.RestartInstances)
	}
	if got := mustInstance(t, r, a.ID); got.Generation != 1 {
		t.Fatalf("an unchanged import restarted %+v", got)
	}
	if res, _ := r.importFile(t, plainApp("      gateway: true\n", false)); res.Notice != nil || len(res.RestartInstances) != 0 || res.Recreated != 2 {
		t.Fatalf("changed import = %+v", res)
	}

	jobs := "name: tools\nx-gpuworks:\n  schema: 2\n  title: {en: T, zh: T}\n  description: {en: T, zh: T}\nservices:\n" +
		"  run:\n    image: example/tools:1\n    profiles: [job]\n    x-gpuworks:\n      job:\n        title: {en: Run, zh: 运行}\n        gpus: {min: 0}\n"
	if _, err := r.importFile(t, jobs); err != nil {
		t.Fatal(err)
	}
	r.create(t, dto.AppInstanceCreateRequest{App: "tools"})
	res, _ = r.importFile(t, jobs)
	if res.Notice == nil || res.Notice.Params["instances"] != "1" || len(res.RestartInstances) != 0 {
		t.Fatalf("jobs-only unchanged = %+v", res)
	}
}
