package store

import (
	"errors"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A replacement's port assignments land with the file in one transaction:
// a port the instance already holds, or an instance of another app, fails
// the whole replacement and writes nothing; the same file with assignments
// recreates exactly the instances given a port.
func TestPutAppWithPortsIsOneTransaction(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "web", "v1")
	putApp(t, st, "other", "v1")
	inst, err := st.CreateAppInstance(approw.NewInstance{ID: "app-000000000001", Name: "web", App: "web", NodeID: a.ID, WebPort: 28200, UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	foreign := newInstance(t, st, "app-000000000002", "other", "other", a.ID)
	for _, bad := range [][]approw.PortAssignment{
		{{ID: inst.ID, WebPort: 28300}},        // holds a web port already
		{{ID: foreign.ID, GatewayPort: 28301}}, // another app's instance
		{{ID: inst.ID, GatewayPort: 28302}, {ID: "app-0000000000ff", GatewayPort: 28303}},
	} {
		_, err := st.PutAppWithPorts(approw.App{Name: "web", Source: approw.SourceImported, Compose: "v2"}, bad)
		if !errors.Is(err, ErrAppPortsChanged) {
			t.Fatalf("assignments %+v: err = %v", bad, err)
		}
		app, _ := st.AppByName("web")
		got, _ := st.AppInstanceByID(inst.ID)
		if app.Compose != "v1" || got.GatewayPort != 0 || got.Generation != 1 {
			t.Fatalf("a refused replacement wrote: %q %+v", app.Compose, got)
		}
	}
	put, err := st.PutAppWithPorts(approw.App{Name: "web", Source: approw.SourceImported, Compose: "v1"}, []approw.PortAssignment{{ID: inst.ID, GatewayPort: 28301}})
	if err != nil || put.Replaced || !slices.Equal(put.Bumped, []string{inst.ID}) || !slices.Equal(put.Assigned, []string{inst.ID}) {
		t.Fatalf("put = %+v, %v", put, err)
	}
	if got, _ := st.AppInstanceByID(inst.ID); got.GatewayPort != 28301 || got.WebPort != 28200 || got.Generation != 2 || got.State != approw.StatePending {
		t.Fatalf("instance = %+v", got)
	}
	if got, _ := st.AppInstanceByID(foreign.ID); got.Generation != 1 {
		t.Fatalf("another app's instance was recreated: %+v", got)
	}
	of, err := st.AppInstancesOfApp("web")
	if err != nil || len(of) != 1 || of[0].ID != inst.ID {
		t.Fatalf("instances of web = %+v, %v", of, err)
	}
}

// Storage mount grants given with an install land in its transaction: a
// refused install leaves them as they were, the same file with new grants
// replaces them without recreating an instance, and none given keeps them.
func TestPutAppWithGrantsWritesStorageMountsInTheSameTransaction(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "web", "v1")
	inst, err := st.CreateAppInstance(approw.NewInstance{ID: "app-000000000001", Name: "web", App: "web", NodeID: a.ID, WebPort: 28200, UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	kept := []approw.StorageMountGrant{{StorageID: 3, PathPrefix: "datasets", ReadOnly: true}}
	if err := st.SetAppStorageMountGrants("web", kept); err != nil {
		t.Fatal(err)
	}
	other := []approw.StorageMountGrant{{StorageID: 4, PathPrefix: "", ReadOnly: false}}
	_, err = st.PutAppWithGrants(approw.App{Name: "web", Source: approw.SourceImported, Compose: "v2", Grants: []string{"gateway"}},
		[]approw.PortAssignment{{ID: inst.ID, WebPort: 28300}}, &other)
	if !errors.Is(err, ErrAppPortsChanged) {
		t.Fatalf("refused put: %v", err)
	}
	if got, _ := st.AppStorageMountGrants("web"); !slices.Equal(got, kept) {
		t.Fatalf("a refused install wrote storage grants: %+v", got)
	}
	if app, _ := st.AppByName("web"); app.Compose != "v1" || app.Granted("gateway") {
		t.Fatalf("a refused install wrote the app: %+v", app)
	}
	put, err := st.PutAppWithGrants(approw.App{Name: "web", Source: approw.SourceImported, Compose: "v1"}, nil, &other)
	if err != nil || put.Replaced || len(put.Bumped) != 0 {
		t.Fatalf("put = %+v, %v", put, err)
	}
	if got, _ := st.AppStorageMountGrants("web"); !slices.Equal(got, other) {
		t.Fatalf("storage grants = %+v", got)
	}
	if _, err := st.PutAppWithGrants(approw.App{Name: "web", Source: approw.SourceImported, Compose: "v1"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.AppStorageMountGrants("web"); !slices.Equal(got, other) {
		t.Fatalf("no storage grants given changed them: %+v", got)
	}
	if got, _ := st.AppInstanceByID(inst.ID); got.Generation != 1 {
		t.Fatalf("a storage grant change recreated the instance: %+v", got)
	}
}
