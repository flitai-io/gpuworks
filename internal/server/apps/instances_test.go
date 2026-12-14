package apps

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// webOnly is an app keeping no data, so it needs no storage.
const webOnly = "name: web\nx-gpuworks:\n  schema: 2\n  title: {en: Web, zh: 网页}\n  description: {en: Web, zh: 网页}\n" +
	"services:\n  web:\n    image: example/web:1\n    x-gpuworks:\n      web: {}\n      gateway: true\n"

func (r *rig) installWeb(t *testing.T) {
	t.Helper()
	if _, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: webOnly, Grants: grantsFor(t, webOnly, true)}); err != nil || len(problems) > 0 {
		t.Fatalf("import: %v %v", problems, err)
	}
}

func (r *rig) create(t *testing.T, req dto.AppInstanceCreateRequest) dto.AppInstance {
	t.Helper()
	got, err := r.svc.Create(t.Context(), req, 1)
	if err != nil {
		t.Fatalf("create %+v: %v", req, err)
	}
	return got
}

// Names default to the app's, then <app>-2, -3...; an explicit one is
// kept, a taken one refused, a malformed one refused; two instances of one
// app get their own ports.
func TestCreateNamesInstances(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.installWeb(t)
	first := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	second := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	named := r.create(t, dto.AppInstanceCreateRequest{App: "web", Name: "web-3"})
	fourth := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	if first.Name != "web" || second.Name != "web-2" || named.Name != "web-3" || fourth.Name != "web-4" {
		t.Fatalf("names = %s %s %s %s", first.Name, second.Name, named.Name, fourth.Name)
	}
	if !proto.ValidAppID(first.ID) || first.ID == second.ID {
		t.Fatalf("ids = %s %s", first.ID, second.ID)
	}
	ports := map[int]bool{}
	for _, inst := range []dto.AppInstance{first, second, named, fourth} {
		for _, p := range []int{inst.WebPort, inst.GatewayPort} {
			if p < DefaultPorts.Start || p > DefaultPorts.End || ports[p] {
				t.Fatalf("port %d of %s is outside the range or taken twice", p, inst.Name)
			}
			ports[p] = true
		}
		if inst.State != approw.StatePending || inst.Desired != approw.DesiredRunning || inst.Generation != 1 || inst.NodeUUID != r.a.UUID {
			t.Fatalf("created = %+v", inst)
		}
	}
	if _, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "web", Name: "web-2"}, 1); productCode(err) != messages.ErrorAppInstanceNameTaken {
		t.Fatalf("taken name: %v", err)
	}
	for _, bad := range []string{"Web", "1web", "web_2", "w" + strings.Repeat("x", 40)} {
		if _, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "web", Name: bad}, 1); productCode(err) != messages.ErrorAppInstanceNameInvalid {
			t.Fatalf("name %q: %v", bad, err)
		}
	}
}

func TestCreateRefusals(t *testing.T) {
	r := newRig(t)
	r.installWeb(t)
	r.install(t, "tools", false)
	r.install(t, "notes", false)
	if _, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "nothing"}, 1); productCode(err) != messages.ErrorAppNotInstalled {
		t.Fatalf("unknown app: %v", err)
	}
	// No node runs apps yet.
	if _, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "web"}, 1); productCode(err) != messages.ErrorAppNoEligibleNode {
		t.Fatalf("no node: %v", err)
	}
	r.connect(t, r.a)                // online, but its agent runs no apps
	r.connect(t, r.b, proto.CapApps) // runs apps
	unsupported := func(req dto.AppInstanceCreateRequest, reason string) {
		t.Helper()
		_, err := r.svc.Create(t.Context(), req, 1)
		var p *messages.ProductError
		if productCode(err) != messages.ErrorAppNodeUnsupported || !asProduct(err, &p) || p.Params()["reason"] != reason {
			t.Fatalf("%+v: %v, want reason %s", req, err, reason)
		}
	}
	unsupported(dto.AppInstanceCreateRequest{App: "web", NodeUUID: r.a.UUID}, "agent")
	unsupported(dto.AppInstanceCreateRequest{App: "web", NodeUUID: "no-such-node"}, "missing")
	if got := r.create(t, dto.AppInstanceCreateRequest{App: "web"}); got.NodeUUID != r.b.UUID {
		t.Fatalf("auto placement chose %s", got.NodeUUID)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.b.UUID] = false
	r.nodes.mu.Unlock()
	unsupported(dto.AppInstanceCreateRequest{App: "web", NodeUUID: r.b.UUID}, "offline")
}

func asProduct(err error, out **messages.ProductError) bool {
	p, ok := err.(*messages.ProductError)
	*out = p
	return ok
}

// An app keeping data needs an enabled shared storage (it does not allow a
// local one), ready and writable on the node; an app keeping none takes no
// storage.
func TestCreateStorageRules(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.connect(t, r.b, proto.CapApps)
	r.install(t, "notes", false)
	r.installWeb(t)
	refused := func(req dto.AppInstanceCreateRequest, code, reason string) {
		t.Helper()
		_, err := r.svc.Create(t.Context(), req, 1)
		var p *messages.ProductError
		if productCode(err) != code || (reason != "" && (!asProduct(err, &p) || p.Params()["reason"] != reason)) {
			t.Fatalf("%+v: %v, want %s %s", req, err, code, reason)
		}
	}
	team := r.sharedStorage(t, "team", r.a, true)
	off := r.sharedStorage(t, "off", r.a, false)
	local, err := r.st.CreateStorage(&store.Storage{Name: "disk", Type: proto.StorageLocal, Enabled: true, AllNodes: true, Path: "/disk"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	refused(dto.AppInstanceCreateRequest{App: "notes"}, messages.ErrorAppStorageUnavailable, "required")
	refused(dto.AppInstanceCreateRequest{App: "notes", StorageID: 999}, messages.ErrorAppStorageUnavailable, "missing")
	refused(dto.AppInstanceCreateRequest{App: "notes", StorageID: off}, messages.ErrorAppStorageUnavailable, "disabled")
	refused(dto.AppInstanceCreateRequest{App: "notes", StorageID: local.ID}, messages.ErrorAppStorageUnavailable, "local")
	refused(dto.AppInstanceCreateRequest{App: "web", StorageID: team}, messages.ErrorAppStorageUnavailable, "unused")
	// The storage is ready on node a only.
	refused(dto.AppInstanceCreateRequest{App: "notes", StorageID: team, NodeUUID: r.b.UUID}, messages.ErrorAppNodeUnsupported, "storage")
	got := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: team})
	if got.NodeUUID != r.a.UUID || got.StorageID != team || got.StorageName != "team" || got.StorageType != proto.StorageSharedDir {
		t.Fatalf("created = %+v", got)
	}
}

// Start, stop and restart follow the generation rules and are sent to the
// node; delete tells the node to remove the container and drops the row.
func TestLifecycleActions(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.installWeb(t)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	gen := func() int64 {
		got, err := r.st.AppInstanceByID(inst.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Generation
	}
	for _, tc := range []struct {
		action func() error
		want   int64
	}{
		{func() error { return r.svc.Start(t.Context(), inst.ID) }, 1},
		{func() error { return r.svc.Stop(t.Context(), inst.ID) }, 1},
		{func() error { return r.svc.Start(t.Context(), inst.ID) }, 2},
		{func() error { return r.svc.Restart(t.Context(), inst.ID) }, 3},
	} {
		if err := tc.action(); err != nil {
			t.Fatal(err)
		}
		if got := gen(); got != tc.want {
			t.Fatalf("generation = %d, want %d", got, tc.want)
		}
	}
	for _, act := range []func(string) error{
		func(id string) error { return r.svc.Start(t.Context(), id) },
		func(id string) error { return r.svc.Delete(t.Context(), id) },
		func(id string) error { _, err := r.svc.RevealKey(t.Context(), id); return err },
		func(id string) error { return r.svc.ResetKey(t.Context(), id, 1) },
	} {
		for _, id := range []string{"app-0000000000ff", "../etc"} {
			if err := act(id); productCode(err) != messages.ErrorAppInstanceNotFound {
				t.Fatalf("action on %s: %v", id, err)
			}
		}
	}
	key, err := r.svc.RevealKey(t.Context(), inst.ID)
	if err != nil || key == "" {
		t.Fatalf("reveal = %q %v", key, err)
	}
	if err := r.svc.ResetKey(t.Context(), inst.ID, 1); err != nil {
		t.Fatal(err)
	}
	if again, _ := r.svc.RevealKey(t.Context(), inst.ID); again == key || gen() != 4 {
		t.Fatalf("reset kept the key or the generation (%d)", gen())
	}
	before := len(r.nodes.pushed(r.a.UUID))
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	// The delete calls no node; the leader's loop tells it.
	if got := len(r.nodes.pushed(r.a.UUID)); got != before {
		t.Fatalf("the delete pushed to the node itself: %d pushes, %d before", got, before)
	}
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatal(err)
	}
	pushes := r.nodes.pushed(r.a.UUID)
	if len(pushes) == 0 || len(pushes[len(pushes)-1].RemovedApps) != 1 || pushes[len(pushes)-1].RemovedApps[0] != inst.ID {
		t.Fatalf("pushes = %+v", pushes)
	}
	if len(r.nodes.forgot) != 1 || r.nodes.forgot[0] != inst.ID {
		t.Fatalf("progress not forgotten: %v", r.nodes.forgot)
	}
	if _, err := r.svc.Get(t.Context(), inst.ID); productCode(err) != messages.ErrorAppInstanceNotFound {
		t.Fatalf("get after delete: %v", err)
	}
}

// A node offline at delete time is not pushed to; its next full desired
// state no longer lists the instance.
func TestDeleteOnAnOfflineNode(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.installWeb(t)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	states, err := r.svc.NodeAppStates(r.a.ID)
	if err != nil || len(states) != 0 {
		t.Fatalf("states = %+v, %v", states, err)
	}
}

func TestGetShowsAccessAndDataDirectories(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", true)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: r.sharedStorage(t, "team", r.a, true)})
	got, err := r.svc.Get(t.Context(), inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EntryMode != EntryPath || got.Title.EN != "Notes" {
		t.Fatalf("instance = %+v", got.AppInstance)
	}
	if got.Access == nil || got.Access.GatewayURL != GatewayURL(inst.GatewayPort) || !strings.HasSuffix(got.Access.GatewayKeyMasked, "…") {
		t.Fatalf("access = %+v", got.Access)
	}
	want := []dto.AppDataDir{
		{Path: ".gpuworks/apps/notes", Mount: "/shared", ReadOnly: true, Label: &dto.AppText{EN: "Shared files", ZH: "共享文件"}},
		{Path: ".gpuworks/apps/notes/" + inst.ID + "/notes", Mount: "/shared/notes"},
	}
	if len(got.DataDirs) != 2 {
		t.Fatalf("data dirs = %+v", got.DataDirs)
	}
	for i := range want {
		g, w := got.DataDirs[i], want[i]
		if g.Path != w.Path || g.Mount != w.Mount || g.ReadOnly != w.ReadOnly || (w.Label == nil) != (g.Label == nil) || (w.Label != nil && *g.Label != *w.Label) {
			t.Fatalf("data dir %d = %+v, want %+v", i, g, w)
		}
	}
	list, err := r.svc.List(t.Context())
	if err != nil || len(list) != 1 || list[0].ID != inst.ID || list[0].NodeName == "" {
		t.Fatalf("list = %+v, %v", list, err)
	}
}
