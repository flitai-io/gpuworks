package store

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// A storage the apps use is not deleted: the app instances keeping their
// data on it, the workspaces binding it (a storage mount, or a data mount
// of an instance kept there) and the apps granted storage mounts on it
// refuse the deletion with STORAGE_IN_USE, each kind listed with its count
// beside the deployments and instances; once each is gone - the grants
// removed by an administrator - the storage goes.
func TestStorageDeletionRefusedWhileAppsUseIt(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "burn", "v1")
	putApp(t, st, "lab", "v1")
	team, err := st.CreateStorage(&Storage{Name: "team", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := st.CreateAppInstance(approw.NewInstance{ID: "app-000000000001", Name: "keeper", App: "burn", NodeID: a.ID, StorageID: team.ID,
		WebPort: 28200, GatewayPort: 28201, UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := newInstance(t, st, "app-000000000002", "elsewhere", "lab", a.ID)
	data := newWorkspace("ws-000000000001", "on-data", kept, a.ID, approw.WorkspaceCards{})
	if _, err := st.CreateAppWorkspace(data); err != nil {
		t.Fatal(err)
	}
	mounted := newWorkspace("ws-000000000002", "on-mount", elsewhere, a.ID, approw.WorkspaceCards{})
	mounted.Mounts = []approw.WorkspaceMount{{Kind: approw.MountStorage, StorageID: team.ID, SourcePath: "datasets", Target: "/d", ReadOnly: true}}
	if _, err := st.CreateAppWorkspace(mounted); err != nil {
		t.Fatal(err)
	}
	unrelated := newWorkspace("ws-000000000003", "unrelated", elsewhere, a.ID, approw.WorkspaceCards{})
	if _, err := st.CreateAppWorkspace(unrelated); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppStorageMountGrants("lab", []approw.StorageMountGrant{{StorageID: team.ID, PathPrefix: "datasets"}, {StorageID: team.ID, PathPrefix: "home"}}); err != nil {
		t.Fatal(err)
	}

	err = st.DeleteStorage(team.ID)
	refusal := inUseOf(t, err, messages.ErrorStorageInUse)
	if !errors.Is(err, ErrStorageInUse) {
		t.Fatalf("sentinel lost: %v", err)
	}
	got, _ := json.Marshal(refusal.Params(0))
	want := `{"app_instance_count":1,"app_instances":[{"id":"app-000000000001","name":"keeper"}],` +
		`"app_storage_grant_count":1,"app_storage_grants":[{"id":"lab","name":"lab"}],` +
		`"app_workspace_count":2,"app_workspaces":[{"id":"ws-000000000001","name":"on-data"},{"id":"ws-000000000002","name":"on-mount"}],` +
		`"deployment_count":0,"deployments":[],"instance_count":0,"instances":[]}`
	if string(got) != want {
		t.Fatalf("params =\n%s\nwant\n%s", got, want)
	}

	// The handler's preview reads the same users.
	refs, err := st.StorageModelReferences(team.ID, nil)
	if err != nil || !slices.Equal(refs.DirectUsers.AppInstanceIDs, []string{kept.ID}) ||
		!slices.Equal(refs.DirectUsers.AppWorkspaceIDs, []string{"ws-000000000001", "ws-000000000002"}) || !slices.Equal(refs.DirectUsers.GrantedApps, []string{"lab"}) {
		t.Fatalf("preview = %+v %v", refs.DirectUsers, err)
	}

	// Gone one kind after the other: the grants stay until removed.
	for _, id := range []string{"ws-000000000001", "ws-000000000002"} {
		if _, err := st.DeleteAppWorkspace(id, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DeleteAppInstance(kept.ID); err != nil {
		t.Fatal(err)
	}
	refusal = inUseOf(t, st.DeleteStorage(team.ID), messages.ErrorStorageInUse)
	if g, _ := refusal.Group("app_storage_grant"); g.Count != 1 {
		t.Fatalf("grants = %+v", refusal.Referrers)
	}
	if g, _ := refusal.Group("app_workspace"); g.Count != 0 {
		t.Fatalf("workspaces = %+v", refusal.Referrers)
	}
	if err := st.SetAppStorageMountGrants("lab", nil); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteStorage(team.ID); err != nil {
		t.Fatalf("an unused storage: %v", err)
	}
}

// The model directories of a storage as a node sees them: a shared
// storage's rows as they are, a node's rows of a local storage relative to
// the storage's directory there, nothing of another node or of a cache
// directory outside it.
func TestAppStorageModelDirs(t *testing.T) {
	st, a, b := appsStore(t)
	team, err := st.CreateStorage(&Storage{Name: "team", Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/team"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	local := st.DefaultLocalStorageID()
	root, err := st.AppStorageRootOn(local, a.ID)
	if err != nil || root == "" {
		t.Fatalf("root = %q %v", root, err)
	}
	m := Model{Source: "huggingface", SourceID: "Qwen/Qwen3", Name: "Qwen3"}
	if err := st.DB().Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	for _, mf := range []ModelFile{
		{ModelID: m.ID, StorageID: team.ID, Path: "Qwen/Qwen3", State: proto.MFPresent},
		{ModelID: m.ID, StorageID: local, NodeID: a.ID, Path: root + "/huggingface/Qwen_Qwen3-main", State: proto.MFPresent},
		{ModelID: m.ID, StorageID: local, NodeID: b.ID, Path: root + "/huggingface/other", State: proto.MFPresent},
	} {
		if err := st.DB().Create(&mf).Error; err != nil {
			t.Fatal(err)
		}
	}
	cache := ModelFile{ModelID: m.ID, StorageID: team.ID, NodeID: a.ID, Path: "/var/cache/gpuworks/qwen", State: proto.MFPresent}
	if err := st.DB().Create(&cache).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		storage, node uint
		want          []string
	}{
		{team.ID, 0, []string{"Qwen/Qwen3"}},
		{team.ID, a.ID, []string{"Qwen/Qwen3"}},
		{local, a.ID, []string{"huggingface/Qwen_Qwen3-main"}},
		{local, 0, []string{}},
	} {
		got, err := st.AppStorageModelDirs(tc.storage, tc.node)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("dirs(%d, %d) = %v %v, want %v", tc.storage, tc.node, got, err, tc.want)
		}
	}
}
