package apps

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// wantNotes is the desired state of a notes instance: the compose file with
// the platform's values in, the gateway's address and key, the storage
// directories as mounts, the sandbox, the image's pull planned.
func wantNotes(inst approw.Instance, storage uint, key, basePath string) proto.AppDesiredState {
	gateway := GatewayURL(inst.GatewayPort)
	limits := DefaultSandboxLimits
	return proto.AppDesiredState{
		ID: inst.ID, App: "notes", Running: true, Generation: inst.Generation, Image: "example/notes:1",
		ImagePullCandidates: []proto.ImagePullCandidate{{Ref: "example/notes:1"}, {Ref: "mirror.example/example/notes:1"}},
		Entrypoint:          []string{"notes"},
		Command:             []string{"serve", "--port", strconv.Itoa(inst.WebPort), "--host", "127.0.0.1", "--base", basePath},
		Env: map[string]string{
			"MODEL_URL": gateway, "MODEL_KEY": key, "MODE": "plain", "IDENTITY_SECRET": "identity-" + inst.ID,
			"OPENAI_BASE_URL": gateway, "OPENAI_API_KEY": key,
		},
		Mounts: []proto.AppMount{
			{StorageID: storage, Rel: ".gpuworks/apps/notes", Target: "/shared", ReadOnly: true},
			{StorageID: storage, Rel: ".gpuworks/apps/notes/" + inst.ID + "/notes", Target: "/shared/notes"},
		},
		WebPort: inst.WebPort, HealthPath: "/healthz", GatewayPort: inst.GatewayPort,
		Sandbox: true, SandboxLimits: &limits, ShmBytes: 256 << 20,
	}
}

// The node's full desired state carries exactly its own instances, rendered;
// GPUWORKS_BASE_PATH is the instance's path in entry mode path and / in
// entry mode port; a stopped instance is sent not running, its pull
// unplanned.
func TestNodeAppStatesRenderTheComposeFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trusted bool
		base    func(name string) string
	}{
		{"path", true, func(name string) string { return "/app/" + name }},
		{"port", false, func(string) string { return "/" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.connect(t, r.a, proto.CapApps, proto.CapAppsSandbox)
			r.connect(t, r.b, proto.CapApps)
			r.install(t, "notes", tc.trusted)
			storage := r.sharedStorage(t, "team", r.a, true)
			r.sharedStorage(t, "team-b", r.b, true)
			created := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage, NodeUUID: r.a.UUID})
			r.installWeb(t)
			r.create(t, dto.AppInstanceCreateRequest{App: "web", NodeUUID: r.b.UUID})
			inst, _ := r.st.AppInstanceByID(created.ID)
			key, _ := r.st.AppGatewayKey(inst.ID)

			states, err := r.svc.NodeAppStates(r.a.ID)
			if err != nil || len(states) != 1 {
				t.Fatalf("states = %+v, %v", states, err)
			}
			if want := wantNotes(inst, storage, key, tc.base(inst.Name)); !reflect.DeepEqual(states[0], want) {
				t.Fatalf("desired state =\n%+v\nwant\n%+v", states[0], want)
			}
			if err := r.svc.Stop(t.Context(), inst.ID); err != nil {
				t.Fatal(err)
			}
			states, _ = r.svc.NodeAppStates(r.a.ID)
			if len(states) != 1 || states[0].Running || states[0].ImagePullCandidates != nil {
				t.Fatalf("stopped = %+v", states)
			}
		})
	}
}

// eventually waits for cond, polling.
func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// run serves the service's changes until the test ends, subscribed before
// it returns so no change is missed.
func (r *rig) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	sub := r.svc.subscribe()
	done := make(chan struct{})
	go func() { defer close(done); r.svc.serve(ctx, sub) }()
	t.Cleanup(func() { cancel(); <-done })
}

// Run sends what changes: a new instance, a stop, a restart; an instance on
// an offline node reads node_offline and pending once the node is back; a
// file that no longer resolves and a refused pull are the instance's
// failures, by code; a failed send is tried again.
func TestRunSendsChangesAndFollowsNodes(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.installWeb(t)
	retryAfter = 20 * time.Millisecond
	t.Cleanup(func() { retryAfter = 5 * time.Second })
	r.run(t)

	inst := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	pushedApps := func() []proto.AppDesiredState {
		var out []proto.AppDesiredState
		for _, su := range r.nodes.pushed(r.a.UUID) {
			out = append(out, su.Apps...)
		}
		return out
	}
	eventually(t, func() bool { return len(pushedApps()) == 1 })
	if got := pushedApps()[0]; got.ID != inst.ID || !got.Running || got.Generation != 1 || got.Sandbox {
		t.Fatalf("pushed = %+v", got)
	}
	if err := r.svc.Stop(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { a := pushedApps(); return len(a) == 2 && !a[1].Running })

	// A failed send is retried.
	r.nodes.mu.Lock()
	r.nodes.failPush[r.a.UUID] = true
	r.nodes.mu.Unlock()
	if err := r.svc.Restart(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	r.nodes.mu.Lock()
	r.nodes.failPush[r.a.UUID] = false
	r.nodes.mu.Unlock()
	eventually(t, func() bool { a := pushedApps(); return len(a) == 3 && a[2].Running && a[2].Generation == 2 })

	// A refused pull is the instance's failure.
	r.planErr = messages.NewProductError(messages.ErrorImageSourceForbidden, "no allowed source", nil)
	if err := r.svc.Restart(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		got, _ := r.st.AppInstanceByID(inst.ID)
		return got.State == proto.AppFailed && got.Code == proto.ErrorAppImagePull
	})
	r.planErr = nil

	// The node drops and returns.
	if err := r.st.SetNodeState(r.a.UUID, "offline"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { got, _ := r.st.AppInstanceByID(inst.ID); return got.State == approw.StateNodeOffline })
	if err := r.st.SetNodeState(r.a.UUID, "online"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { got, _ := r.st.AppInstanceByID(inst.ID); return got.State == approw.StatePending })

	// A file that no longer resolves (stored before this server read the
	// format more strictly) is the instance's failure, by code.
	if _, err := r.st.PutApp(approw.App{Name: "web", Source: approw.SourceImported, Compose: "name: web\n"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		got, _ := r.st.AppInstanceByID(inst.ID)
		return got.State == proto.AppFailed && got.Code == messages.ErrorAppSpecUnresolved
	})
	if states, err := r.svc.NodeAppStates(r.a.ID); err != nil || len(states) != 0 {
		t.Fatalf("an unresolved instance was sent: %+v %v", states, err)
	}
}

// A node whose agent does not run apps is sent nothing; the sandbox is
// cleared for a node that cannot give it.
func TestPushFitsTheAgent(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", false)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: r.sharedStorage(t, "team", r.a, true)})
	if err := r.svc.push(inst.ID); err != nil {
		t.Fatal(err)
	}
	pushes := r.nodes.pushed(r.a.UUID)
	if len(pushes) != 1 || pushes[0].Apps[0].Sandbox || pushes[0].Apps[0].SandboxLimits != nil {
		t.Fatalf("pushes = %+v", pushes)
	}
	r.nodes.connect(r.a.UUID) // its agent no longer runs apps
	if err := r.svc.push(inst.ID); err != nil || len(r.nodes.pushed(r.a.UUID)) != 1 {
		t.Fatalf("pushed to an agent without apps: %v", err)
	}
	if err := r.svc.push("app-0000000000ff"); err != nil {
		t.Fatalf("a deleted instance: %v", err)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if err := r.svc.push(inst.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.st.AppInstanceByID(inst.ID); got.State != approw.StateNodeOffline {
		t.Fatalf("offline node: %+v", got)
	}
}

// An instance whose app lost a grant it needs (an upgrade that kept only
// console_origin, say) is left out of its node's full desired state and
// recorded as failed with APP_GRANT_MISSING, as a push records it.
func TestNodeAppStatesRecordAMissingGrant(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", false)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: r.sharedStorage(t, "team", r.a, true)})
	app, err := r.st.AppByName("notes")
	if err != nil {
		t.Fatal(err)
	}
	app.Grants = nil
	if _, err := r.st.PutApp(app); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.SetAppServerState(inst.ID, approw.StatePending, "", ""); err != nil {
		t.Fatal(err)
	}
	if states, err := r.svc.NodeAppStates(r.a.ID); err != nil || len(states) != 0 {
		t.Fatalf("an ungranted instance was sent: %+v %v", states, err)
	}
	got, _ := r.st.AppInstanceByID(inst.ID)
	if got.State != proto.AppFailed || got.Code != messages.ErrorAppGrantMissing {
		t.Fatalf("instance = %s %s", got.State, got.Code)
	}
}
