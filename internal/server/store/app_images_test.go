package store

import (
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// An app's images become custom catalog rows in the app's series (purpose
// app) with its sources; an image the catalog already lists is left alone.
// The images an app instance runs and an unfinished job run uses count as
// references, so the catalog does not delete them.
func TestAppImagesAreRegisteredAndCounted(t *testing.T) {
	st, a, _ := appsStore(t)
	if _, err := st.UpsertImage(&Image{ImageRef: "vllm/vllm-openai:v0.9.0", Source: "official", Engine: "vllm", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	created, err := st.RegisterAppImages("notes", []AppImage{
		{Ref: "example/notes:1", Sources: []string{"mirror.example/example/notes:1"}},
		{Ref: "vllm/vllm-openai:v0.9.0"},
	})
	if err != nil || created != 1 {
		t.Fatalf("created %d %v", created, err)
	}
	row, err := st.ResolveImageRef("example/notes:1")
	if err != nil || row.Source != "custom" || !strings.Contains(row.RegistrySources, "mirror.example/example/notes:1") {
		t.Fatalf("app image row %+v %v", row, err)
	}
	var series ImageSeries
	if err := st.db.Where("id = ?", row.SeriesID).First(&series).Error; err != nil || series.Purpose != ImagePurposeApp || series.Name != AppImageSeries("notes") {
		t.Fatalf("series %+v %v", series, err)
	}
	official, _ := st.ResolveImageRef("vllm/vllm-openai:v0.9.0")
	if official.Source != "official" || official.RegistrySources != "" {
		t.Fatalf("the official row changed: %+v", official)
	}
	// A later version declares other sources: the app's own row follows.
	if created, err := st.RegisterAppImages("notes", []AppImage{{Ref: "example/notes:1", Sources: []string{"other.example/example/notes:1"}}}); err != nil || created != 0 {
		t.Fatalf("again: %d %v", created, err)
	}
	if row, _ = st.ResolveImageRef("example/notes:1"); !strings.Contains(row.RegistrySources, "other.example/example/notes:1") {
		t.Fatalf("sources %s", row.RegistrySources)
	}

	// An app of two images lists the copies of both: each row keeps the
	// copies of its own image only.
	sources := []string{
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3", "quay.io/gpuworks/app-finetune:0.3.3",
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3", "quay.io/gpuworks/app-finetune-trainer:0.3.3",
	}
	if created, err := st.RegisterAppImages("finetune", []AppImage{
		{Ref: "gpuworks/app-finetune:0.3.3", Sources: sources}, {Ref: "gpuworks/app-finetune-trainer:0.3.3", Sources: sources},
	}); err != nil || created != 2 {
		t.Fatalf("finetune: %d %v", created, err)
	}
	for ref, want := range map[string]string{
		"gpuworks/app-finetune:0.3.3":         `["swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3","quay.io/gpuworks/app-finetune:0.3.3"]`,
		"gpuworks/app-finetune-trainer:0.3.3": `["swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3","quay.io/gpuworks/app-finetune-trainer:0.3.3"]`,
	} {
		if row, err := st.ResolveImageRef(ref); err != nil || row.RegistrySources != want {
			t.Fatalf("%s: sources %q %v, want %s", ref, row.RegistrySources, err, want)
		}
	}

	putApp(t, st, "notes", grantedApp) // runs example/notes:1
	newInstance(t, st, "app-000000000001", "notes", "notes", a.ID)
	newInstance(t, st, "app-000000000002", "notes-2", "notes", a.ID)
	for id, state := range map[string]string{"jobrun-000000000001": proto.AppJobRunning, "jobrun-000000000002": proto.AppJobSucceeded} {
		if err := st.db.Create(&AppJobRun{ID: id, InstanceID: "app-000000000001", App: "notes", Job: "j", State: state,
			Image: "example/burn:2", CreatedAt: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	counts, err := st.ImageReferenceCounts([]string{"example/notes:1", "example/burn:2", "example/unused:1"})
	if err != nil {
		t.Fatal(err)
	}
	if counts["example/notes:1"] != 2 || counts["example/burn:2"] != 1 || counts["example/unused:1"] != 0 {
		t.Fatalf("counts %v", counts)
	}
}
