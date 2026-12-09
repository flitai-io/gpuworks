package storagefiles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestLocalModelTarPublication(t *testing.T) {
	e := newEnv(t)
	src := filepath.Join(e.root, "qwen.tar")
	stage := proto.StorageUploadStagingRel("test", "model")
	if err := os.WriteFile(src, tarArchive(t, tarEntry{name: "model/config.json", body: "{}"}), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.UnpackModelTar(t.Context(), 1, src, stage)
	want := filepath.Join(e.root, "files", "qwen", "model")
	if err != nil || got != want {
		t.Fatalf("directory %q, %v", got, err)
	}
	if _, err = e.svc.UnpackModelTar(t.Context(), 1, src, stage); err == nil {
		t.Fatal("replaced existing directory")
	} else {
		var conflict *proto.RPCError
		if !errors.As(err, &conflict) || conflict.Code != proto.ErrorModelArchiveDestinationExists || conflict.Params["path"] != want {
			t.Fatalf("retry did not identify the existing model directory: %v", err)
		}
	}
	if _, err = os.Stat(src); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(e.root, "bad.tar")
	if err = os.WriteFile(bad, tarArchive(t, tarEntry{name: "../bad", body: "bad"}), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.UnpackModelTar(t.Context(), 1, bad, stage); err == nil {
		t.Fatal("accepted invalid tar")
	}
	if _, err = os.Stat(filepath.Join(e.root, "files", "bad")); !os.IsNotExist(err) {
		t.Fatalf("published failed extraction: %v", err)
	}
	if _, err = e.svc.UnpackModelTar(t.Context(), 1, filepath.Join(e.outside, "sample.tar"), stage); err == nil {
		t.Fatal("read outside storage")
	}
}

func TestLocalModelTarRefusesChangedRoot(t *testing.T) {
	e := newEnv(t)
	src := e.path("model.tar")
	if err := os.WriteFile(src, tarArchive(t, tarEntry{name: "config.json", body: "new"}), 0600); err != nil {
		t.Fatal(err)
	}
	// Storage is reassigned while the extractor determines its space budget.
	e.availFn = func(string) (int64, error) { e.r.Dir = e.outside; return e.avail, nil }
	got, err := e.svc.UnpackModelTar(t.Context(), 1, src, proto.StorageUploadStagingRel("test", "switch"))
	if got != "" || err == nil || !strings.Contains(err.Error(), "root changed") {
		t.Fatalf("path %q, error %v", got, err)
	}
	for _, root := range []string{e.root, e.outside} {
		if _, err := os.Stat(filepath.Join(root, "files", "model")); !os.IsNotExist(err) {
			t.Fatalf("destination under %s: %v", root, err)
		}
	}
}

func TestArchivePollingOutlivesStartAndSharesOneReader(t *testing.T) {
	e := newEnv(t)
	src := e.path("qwen.tar")
	data := tarArchive(t, tarEntry{name: "qwen/config.json", body: "{}"})
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	block, entered := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.availFn = func(string) (int64, error) {
		once.Do(func() { close(entered); <-block })
		return e.avail, nil
	}
	var jobs ModelUnpacks
	defer jobs.Close()
	var release sync.Once
	unblock := func() { release.Do(func() { close(block) }) }
	defer unblock()
	start := proto.ModelUnpackTarParams{StorageID: 1, Path: src, Staging: proto.StorageUploadStagingRel("plane", "one")}
	first, err := jobs.Request(start, e.svc)
	if err != nil || first.JobID == "" || first.Path != "" {
		t.Fatalf("start %+v %v", first, err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("did not reach extraction")
	}
	start.Staging = proto.StorageUploadStagingRel("plane", "two")
	second, err := jobs.Request(start, e.svc)
	if err != nil || first.JobID != second.JobID || second.TotalBytes != int64(len(data)) {
		t.Fatalf("join %+v %v", second, err)
	}
	start.JobID = first.JobID
	other := start
	other.Staging = proto.StorageUploadStagingRel("other", "three")
	if _, err = jobs.Request(other, e.svc); !errors.Is(err, &proto.RPCError{Code: proto.ErrorModelUnpackJobGone}) {
		t.Fatalf("other owner: %v", err)
	}
	unblock()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := jobs.Request(start, e.svc)
		if err != nil {
			t.Fatal(err)
		}
		if res.Path != "" {
			if res.Path != e.path("files/qwen/qwen") || res.ReadBytes != int64(len(data)) {
				t.Fatalf("completed %+v", res)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("archive did not finish")
}
