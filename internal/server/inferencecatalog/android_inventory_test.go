package inferencecatalog

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestAndroidModelRegistration(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "android_inventory"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	n, err := st.RegisterNode("mobile", store.HashToken("test"), "mobile")
	if err != nil {
		t.Fatal(err)
	}
	tenant := st.InTenant(store.DefaultTenantID)
	dep, err := tenant.CreateDeploymentWithRequirements(&store.Deployment{NodeID: n.ID, Engine: proto.AndroidEngine, TemplateSpecName: proto.AndroidQ2K, ServedName: "android-mobile", State: store.DeployActive}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := hexagonTemplates[0]
	sync := func(present bool) {
		t.Helper()
		if err := syncAndroidFile(st, n, p, androidArtifacts[p.ID], present); err != nil {
			t.Fatal(err)
		}
	}
	sync(true)
	if store.CanDeleteNodeFiles(&store.Node{OS: "android"}, &store.Storage{Enabled: true, Type: proto.StorageLocal}) {
		t.Fatal("sandbox deletion offered")
	}
	m, err := st.FindModelArtifact(p.Repo, "modelscope", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if AndroidProfile(m) != p.ID {
		t.Fatal("no profile")
	}
	for _, v := range []store.Model{{SourceID: p.Repo, Source: "huggingface"}, {SourceID: p.Repo, Source: "modelscope", Revision: "other"}, {SourceID: p.Repo, Source: "modelscope", ArtifactSubfolder: "models"}} {
		if AndroidProfile(&v) != "" {
			t.Fatal("wrong artifact matched")
		}
	}
	if op, ok := inferenceapi.ModelContract(m).CheckOperation(); !ok || op.Endpoint != "/v1/chat/completions" {
		t.Fatal(op)
	}
	old, err := tenant.Deployment(dep.ID)
	if err != nil || old.ModelID != m.ID || !old.HealthCheck {
		t.Fatalf("binding %+v %v", old, err)
	}
	if err = st.SetDeploymentHealthCheck(dep.ID, false, 25); err != nil {
		t.Fatal(err)
	}
	sync(true)
	old, err = tenant.Deployment(dep.ID)
	if err != nil || old.HealthCheck || old.HealthCheckThresholdSec != 25 {
		t.Fatal("registration reset health settings")
	}
	rows, err := st.ModelFilesForModel(m.ID)
	if err != nil || len(rows) != 1 || rows[0].State != proto.MFRegistered || rows[0].NodeID != n.ID {
		t.Fatalf("%v %v", rows, err)
	}
	sync(false)
	if _, err = st.ModelFileByModelNode(m.ID, n.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("stale presence", err)
	}
	if _, err = st.GetModel(m.ID); err != nil {
		t.Fatal(err)
	}
}
