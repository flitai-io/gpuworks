package apps

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

func portOf(ws dto.AppWorkspace, name string) dto.AppWorkspacePort {
	for _, p := range ws.Ports {
		if p.Name == name {
			return p
		}
	}
	return dto.AppWorkspacePort{}
}

func taskQuery() tasks.Query { return tasks.Query{Caller: tasks.Caller{Admin: true}, Limit: 50} }

// benchRig is a rig with the workbench app installed (platform:
// [workspaces, jobs]), a shared storage ready on both nodes, node a running
// workspaces and jobs with cards 0-2, node b online without workspaces, and
// an instance on a.
func benchRig(t *testing.T) (*rig, dto.AppInstance, uint) {
	t.Helper()
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs, proto.CapAppWorkspaces, proto.CapAppWorkspaceSnapshots)
	r.connect(t, r.b, proto.CapApps)
	r.install(t, "workbench", false)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.ready[r.b.ID] = r.ready[r.a.ID]
	if err := r.st.ApplyStorageStatus(r.b.ID, proto.StorageStatusReport{Storages: r.ready[r.b.ID]}); err != nil {
		t.Fatal(err)
	}
	r.cards(t, r.a, 0, 1, 2)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "workbench", StorageID: storage, NodeUUID: r.a.UUID})
	return r, inst, storage
}

func wsRequest(name string, cards ...int) dto.AppWorkspaceCreateRequest {
	req := dto.AppWorkspaceCreateRequest{Name: name, Image: "jupyter/base-notebook:2024",
		Ports:  []dto.AppWorkspacePortRequest{{Name: "web", Port: 8888, Protocol: "http"}, {Name: "ssh", Port: 22, Protocol: "tcp"}},
		Mounts: []dto.AppWorkspaceMount{{Kind: "data", SourcePath: "home", Target: "/home/jovyan/work"}},
		Env:    map[string]string{"JUPYTER_TOKEN": "t"}}
	if len(cards) > 0 {
		req.GPUs = &dto.AppWorkspaceGPUs{Indexes: cards}
	}
	return req
}

// reportWS is node's report of a workspace.
func (r *rig) reportWS(t *testing.T, node *store.Node, ws dto.AppWorkspace, state string, generation, binding int64) {
	t.Helper()
	if err := r.st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: node.ID, ID: ws.ID, State: state,
		Generation: generation, Binding: binding, Container: state != proto.WorkspaceFailed}}); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) workspace(t *testing.T, id string) dto.AppWorkspace {
	t.Helper()
	ws, err := r.svc.Workspace(t.Context(), "", id)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// bodyOf is what node a is told about workspace id in its full state.
func (r *rig) bodyOf(t *testing.T, id string) (proto.AppWorkspace, bool) {
	t.Helper()
	all, err := r.svc.NodeWorkspaces(r.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range all {
		if b.ID == id {
			return b, true
		}
	}
	return proto.AppWorkspace{}, false
}

// A workspace's whole course: created on its cards with its ports
// published; stopped, its cards go and a job takes one; started again it
// is refused while the card is taken and starts without cards; recreating
// needs discard_changes; deleting leaves it until its node says the
// container is gone.
func TestWorkspaceLifecycle(t *testing.T) {
	r, inst, _ := benchRig(t)
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab", 0), 7)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.ValidAppWorkspaceID(ws.ID) || ws.State != proto.WorkspacePending || !reflect.DeepEqual(ws.GPUIndexes, []int{0}) ||
		ws.Node.UUID != r.a.UUID || !ws.Node.Online || ws.InstanceName != inst.Name || ws.CreatedVia != approw.CreatedViaApp {
		t.Fatalf("created = %+v", ws)
	}
	if len(ws.Ports) != 2 || ws.Ports[0].HostPort == 0 || ws.Ports[1].HostPort == 0 || ws.Ports[0].HostPort == ws.Ports[1].HostPort {
		t.Fatalf("ports = %+v", ws.Ports)
	}
	if !strings.Contains(ws.Connect.SSHCommand, "gpuworks workspace proxy") || !strings.Contains(ws.Connect.SSHCommand, ws.ID+" ssh") ||
		len(ws.Connect.ForwardCommands) != 1 || ws.Connect.ForwardCommands[0].Port != "ssh" {
		t.Fatalf("connect = %+v", ws.Connect)
	}
	body, ok := r.bodyOf(t, ws.ID)
	if !ok || body.Desired != proto.WorkspaceDesiredRunning || !reflect.DeepEqual(body.GPUIndexes, []int{0}) || body.Created ||
		len(body.Mounts) != 1 || body.Mounts[0].Rel != InstanceDataRel("workbench", inst.ID)+"/home" || body.Env["JUPYTER_TOKEN"] != "t" ||
		len(body.ImagePullCandidates) == 0 || len(body.Ports) != 2 {
		t.Fatalf("body = %+v", body)
	}
	// The app's image_sources that name the workspace's image are its
	// copies: not the service's, not another tag's.
	if want := []proto.ImagePullCandidate{{Ref: "jupyter/base-notebook:2024"}, {Ref: "quay.io/jupyter/base-notebook:2024"}}; !reflect.DeepEqual(body.ImagePullCandidates, want) {
		t.Fatalf("pull candidates %+v, want %+v", body.ImagePullCandidates, want)
	}
	if row, err := r.st.ResolveImageRef("jupyter/base-notebook:2024"); err != nil || row.RegistrySources != `["quay.io/jupyter/base-notebook:2024"]` {
		t.Fatalf("catalog row %+v %v", row, err)
	}
	r.reportWS(t, r.a, ws, proto.WorkspaceRunning, body.Generation, body.Binding)
	ws = r.workspace(t, ws.ID)
	if ws.State != proto.WorkspaceRunning || !slices.Contains(ws.Actions, WorkspaceActionStop) || !slices.Contains(ws.Actions, WorkspaceActionOpenPort) {
		t.Fatalf("running = %+v", ws)
	}
	if b, _ := r.bodyOf(t, ws.ID); !b.Created {
		t.Fatal("a reported container is not marked created")
	}

	// Stop: the cards go at once; a job takes card 0.
	ws, err = r.svc.StopWorkspace(t.Context(), "", ws.ID)
	if err != nil || ws.Desired != proto.WorkspaceDesiredStopped || len(ws.GPUIndexes) != 0 || !reflect.DeepEqual(ws.LastGPUIndexes, []int{0}) {
		t.Fatalf("stopped = %+v %v", ws, err)
	}
	if b, _ := r.bodyOf(t, ws.ID); b.Desired != proto.WorkspaceDesiredStopped || len(b.GPUIndexes) != 0 {
		t.Fatalf("stopped body = %+v", b)
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "probe", NodeUUID: r.a.UUID, GPUIndexes: []int{0}}, 0); err != nil {
		t.Fatalf("a job cannot take the released card: %v", err)
	}
	r.reportWS(t, r.a, ws, proto.WorkspaceStopped, body.Generation, body.Binding)

	// Start on the same card: taken. Without cards: starts, and its
	// container is to be bound again (no card).
	if _, err := r.svc.StartWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceStartRequest{}); productCode(err) != messages.ErrorWorkspaceCardsBusy ||
		productParams(err)["gpu_index"] != 0 {
		t.Fatalf("start on a taken card: %v %v", err, productParams(err))
	}
	if got := r.workspace(t, ws.ID); got.State != proto.WorkspaceStopped || got.Desired != proto.WorkspaceDesiredStopped ||
		len(got.GPUIndexes) != 0 || !slices.Contains(got.Actions, WorkspaceActionStart) {
		t.Fatalf("a refused start left = %+v", got)
	}
	ws, err = r.svc.StartWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceStartRequest{WithoutGPUs: true})
	if err != nil || ws.Desired != proto.WorkspaceDesiredRunning || len(ws.GPUIndexes) != 0 {
		t.Fatalf("start without cards = %+v %v", ws, err)
	}
	started, _ := r.bodyOf(t, ws.ID)
	if started.Binding == body.Binding || len(started.GPUIndexes) != 0 {
		t.Fatalf("a start on other cards keeps the binding: %+v (was %d)", started, body.Binding)
	}
	if _, err := r.svc.StartWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceStartRequest{}); productCode(err) != messages.ErrorWorkspaceStateConflict || productParams(err)["action"] != "start" {
		t.Fatalf("start of a running one: %v", err)
	}

	// Recreate: refused while it runs and without discard_changes.
	image := "jupyter/scipy-notebook:2024"
	if _, err := r.svc.RecreateWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceRecreateRequest{Image: &image}); productCode(err) != messages.ErrorWorkspaceDiscardRequired {
		t.Fatalf("recreate without discard: %v", err)
	}
	if _, err := r.svc.RecreateWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceRecreateRequest{DiscardChanges: true, Image: &image}); productCode(err) != messages.ErrorWorkspaceStateConflict {
		t.Fatalf("recreate while running: %v", err)
	}
	if _, err := r.svc.StopWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	r.reportWS(t, r.a, ws, proto.WorkspaceStopped, started.Generation, started.Binding)
	ws, err = r.svc.RecreateWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceRecreateRequest{DiscardChanges: true, Image: &image})
	if err != nil || ws.Image != image || ws.Desired != proto.WorkspaceDesiredStopped || len(ws.Ports) != 2 {
		t.Fatalf("recreated = %+v %v", ws, err)
	}
	if b, _ := r.bodyOf(t, ws.ID); b.Generation <= body.Generation || b.Created {
		t.Fatalf("a recreate keeps the generation: %+v (was %d)", b, body.Generation)
	}

	// Delete: the instance cannot go while it has workspaces; the
	// workspace goes once its node removed the container.
	if err := r.svc.Delete(t.Context(), inst.ID); productCode(err) != messages.ErrorAppInstanceHasWorkspaces {
		t.Fatalf("instance delete with a workspace: %v", err)
	}
	if err := r.svc.DeleteWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.bodyOf(t, ws.ID); b.Desired != proto.WorkspaceDesiredDeleted {
		t.Fatalf("deleting body = %+v", b)
	}
	if err := r.st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: r.a.ID, ID: ws.ID, State: proto.WorkspaceDeleting, Removed: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Workspace(t.Context(), "", ws.ID); productCode(err) != messages.ErrorWorkspaceNotFound {
		t.Fatalf("a removed workspace is still there: %v", err)
	}
}

// Every request is checked: names, images, environment, ports, mounts
// (kinds, traversal, targets, grants), cards and sizes; nothing is stored
// for a refused one.
func TestWorkspaceRequestsAreChecked(t *testing.T) {
	r, inst, storage := benchRig(t)
	for _, tc := range []struct {
		name   string
		edit   func(*dto.AppWorkspaceCreateRequest)
		code   string
		reason string
	}{
		{"name", func(q *dto.AppWorkspaceCreateRequest) { q.Name = "Lab_1" }, messages.ErrorWorkspaceNameInvalid, ""},
		{"image", func(q *dto.AppWorkspaceCreateRequest) { q.Image = "bad image" }, messages.ErrorWorkspaceImageInvalid, ""},
		{"digest", func(q *dto.AppWorkspaceCreateRequest) { q.Image = "busybox@sha256:abc" }, messages.ErrorWorkspaceImageInvalid, ""},
		{"reserved env", func(q *dto.AppWorkspaceCreateRequest) { q.Env = map[string]string{"GPUWORKS_X": "1"} }, messages.ErrorWorkspaceRequestInvalid, "reserved"},
		{"env name", func(q *dto.AppWorkspaceCreateRequest) { q.Env = map[string]string{"1A": "1"} }, messages.ErrorWorkspaceRequestInvalid, "name"},
		{"port protocol", func(q *dto.AppWorkspaceCreateRequest) {
			q.Ports = []dto.AppWorkspacePortRequest{{Name: "x", Port: 1, Protocol: "udp"}}
		}, messages.ErrorWorkspacePortInvalid, "protocol"},
		{"port duplicate", func(q *dto.AppWorkspaceCreateRequest) {
			q.Ports = []dto.AppWorkspacePortRequest{{Name: "x", Port: 1, Protocol: "tcp"}, {Name: "y", Port: 1, Protocol: "tcp"}}
		}, messages.ErrorWorkspacePortInvalid, "duplicate"},
		{"traversal", func(q *dto.AppWorkspaceCreateRequest) {
			q.Mounts = []dto.AppWorkspaceMount{{Kind: "data", SourcePath: "../../etc", Target: "/x"}}
		}, messages.ErrorWorkspaceMountInvalid, "path"},
		{"absolute source", func(q *dto.AppWorkspaceCreateRequest) {
			q.Mounts = []dto.AppWorkspaceMount{{Kind: "data", SourcePath: "/etc", Target: "/x"}}
		}, messages.ErrorWorkspaceMountInvalid, "path"},
		{"target /proc", func(q *dto.AppWorkspaceCreateRequest) {
			q.Mounts = []dto.AppWorkspaceMount{{Kind: "data", Target: "/proc/self"}}
		}, messages.ErrorWorkspaceMountInvalid, "target"},
		{"target root", func(q *dto.AppWorkspaceCreateRequest) {
			q.Mounts = []dto.AppWorkspaceMount{{Kind: "data", Target: "/"}}
		},
			messages.ErrorWorkspaceMountInvalid, "target"},
		{"host kind", func(q *dto.AppWorkspaceCreateRequest) {
			q.Mounts = []dto.AppWorkspaceMount{{Kind: "host", SourcePath: "x", Target: "/x"}}
		}, messages.ErrorWorkspaceMountInvalid, "kind"},
		{"storage not granted", func(q *dto.AppWorkspaceCreateRequest) {
			q.Mounts = []dto.AppWorkspaceMount{{Kind: "storage", StorageID: storage, SourcePath: "datasets", Target: "/datasets", ReadOnly: true}}
		}, messages.ErrorWorkspaceMountInvalid, "not_granted"},
		{"both card forms", func(q *dto.AppWorkspaceCreateRequest) {
			q.GPUs = &dto.AppWorkspaceGPUs{Indexes: []int{0}, Rule: "count", Count: 1}
		},
			messages.ErrorWorkspaceRequestInvalid, "both_forms"},
		{"shm", func(q *dto.AppWorkspaceCreateRequest) { q.ShmSize = "lots" }, messages.ErrorWorkspaceRequestInvalid, "size"},
		{"user", func(q *dto.AppWorkspaceCreateRequest) { q.User = "root" }, messages.ErrorWorkspaceRequestInvalid, "uid"},
		{"node without workspaces", func(q *dto.AppWorkspaceCreateRequest) { q.NodeUUID = r.b.UUID }, messages.ErrorWorkspaceNodeIneligible, "agent"},
		{"lifetime", func(q *dto.AppWorkspaceCreateRequest) { q.MaxLifetimeSeconds = -1 }, messages.ErrorWorkspaceRequestInvalid, "range"},
		{"ssh user", func(q *dto.AppWorkspaceCreateRequest) { q.SSHUser = "-oProxyCommand=x" }, messages.ErrorWorkspaceSSHUserInvalid, ""},
	} {
		req := wsRequest("lab")
		tc.edit(&req)
		_, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0)
		if productCode(err) != tc.code || (tc.reason != "" && productParams(err)["reason"] != tc.reason) {
			t.Fatalf("%s: %v %v", tc.name, err, productParams(err))
		}
	}
	if list, err := r.svc.Workspaces(t.Context(), inst.ID); err != nil || len(list) != 0 {
		t.Fatalf("refused requests stored %v %v", list, err)
	}
	if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0); productCode(err) != messages.ErrorWorkspaceNameTaken || productParams(err)["name"] != "lab" {
		t.Fatalf("a taken name: %v", err)
	}
}

// Every row of storage mount grants is checked and every field at fault is
// named, with its row (1-based), its field and a reason of its own; a
// refusal writes nothing.
func TestStorageMountGrantRefusalsNameRowFieldAndReason(t *testing.T) {
	r, _, storage := benchRig(t)
	grants := []dto.AppStorageMountGrant{
		{StorageID: storage, PathPrefix: "datasets"},
		{StorageID: 0},
		{StorageID: 9999, PathPrefix: "/abs"},
		{StorageID: storage, PathPrefix: "a/../../up"},
		{StorageID: storage, PathPrefix: strings.Repeat("x", workspacePathMax+1)},
		{StorageID: storage, PathPrefix: "a\x00b"},
	}
	_, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", grants)
	var refused *storageGrantsInvalid
	if !errors.As(err, &refused) || productCode(err) != messages.ErrorAppStorageGrantInvalid {
		t.Fatalf("refusal = %v", err)
	}
	type want struct {
		row           int
		field, reason string
	}
	wants := []want{{2, "storage_id", "required"}, {3, "storage_id", "unknown_storage"}, {3, "path_prefix", "path_absolute"},
		{4, "path_prefix", "path_outside"}, {5, "path_prefix", "path_too_long"}, {6, "path_prefix", "path_invalid"}}
	if len(refused.Problems) != len(wants) {
		t.Fatalf("problems = %+v", refused.Problems)
	}
	for i, w := range wants {
		p := refused.Problems[i]
		if p.Code != messages.ErrorAppStorageGrantInvalid || p.Params["row"] != w.row || p.Params["field"] != w.field || p.Params["reason"] != w.reason || p.Message == "" {
			t.Fatalf("problem %d = %+v, want %+v", i, p, w)
		}
	}
	if refused.Problems[1].Params["storage_id"] != uint(9999) || refused.Problems[4].Params["max"] != workspacePathMax {
		t.Fatalf("params = %+v %+v", refused.Problems[1].Params, refused.Problems[4].Params)
	}
	if params := productParams(err); params["row"] != 2 || params["reason"] != "required" {
		t.Fatalf("the error names %v, want the first problem", params)
	}
	if got := r.svc.storageMountsDTO("workbench"); len(got) != 0 {
		t.Fatalf("a refusal wrote grants: %+v", got)
	}
	// The same storage path twice is kept once.
	got, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{{StorageID: storage, PathPrefix: "d"}, {StorageID: storage, PathPrefix: "./d/"}})
	if err != nil || len(got) != 1 {
		t.Fatalf("duplicate rows = %+v %v", got, err)
	}
}

// A storage beyond the app's own data is mounted only within a path an
// administrator granted; a read-only grant mounts read-only only.
func TestStorageMountsNeedAGrant(t *testing.T) {
	r, inst, storage := benchRig(t)
	if _, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{{StorageID: 9999}}); productCode(err) != messages.ErrorAppStorageGrantInvalid ||
		productParams(err)["reason"] != "unknown_storage" {
		t.Fatalf("an unknown storage: %v", err)
	}
	if _, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{{StorageID: storage, PathPrefix: "../x"}}); productCode(err) != messages.ErrorAppStorageGrantInvalid {
		t.Fatalf("a climbing prefix: %v", err)
	}
	got, err := r.svc.SetStorageMountGrants(t.Context(), "workbench", []dto.AppStorageMountGrant{{StorageID: storage, PathPrefix: "datasets", ReadOnly: true}})
	if err != nil || len(got) != 1 || got[0].PathPrefix != "datasets" || !got[0].ReadOnly {
		t.Fatalf("grants = %+v %v", got, err)
	}
	mount := func(rel string, ro bool) dto.AppWorkspaceCreateRequest {
		req := wsRequest("ds-" + strings.ReplaceAll(rel, "/", "-"))
		req.Mounts = []dto.AppWorkspaceMount{{Kind: "storage", StorageID: storage, SourcePath: rel, Target: "/datasets", ReadOnly: ro}}
		return req
	}
	if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, mount("datasets/imagenet", false), 0); productCode(err) != messages.ErrorWorkspaceMountInvalid ||
		productParams(err)["reason"] != "read_only" {
		t.Fatalf("writing under a read-only grant: %v", err)
	}
	if _, err := r.svc.CreateWorkspace(t.Context(), inst.ID, mount("models", true), 0); productCode(err) != messages.ErrorWorkspaceMountInvalid ||
		productParams(err)["reason"] != "not_granted" {
		t.Fatalf("outside the grant: %v", err)
	}
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, mount("datasets/imagenet", true), 0)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := r.bodyOf(t, ws.ID); len(b.Mounts) != 1 || b.Mounts[0].StorageID != storage || b.Mounts[0].Rel != "datasets/imagenet" || !b.Mounts[0].ReadOnly {
		t.Fatalf("storage mount body = %+v", b.Mounts)
	}
	entry, err := r.svc.catalogEntry(mustApp(t, r, "workbench"))
	if err != nil || len(entry.StorageMounts) != 1 {
		t.Fatalf("catalog grants = %+v %v", entry.StorageMounts, err)
	}
}

func mustApp(t *testing.T, r *rig, name string) approw.App {
	t.Helper()
	app, err := r.st.AppByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// The platform API's scope is the calling instance: another instance's
// workspace is not found for any operation.
func TestWorkspacesAreScopedToTheirInstance(t *testing.T) {
	r, inst, storage := benchRig(t)
	other := r.create(t, dto.AppInstanceCreateRequest{App: "workbench", StorageID: storage, NodeUUID: r.a.UUID})
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]error{}
	_, checks["get"] = r.svc.Workspace(t.Context(), other.ID, ws.ID)
	_, checks["stop"] = r.svc.StopWorkspace(t.Context(), other.ID, ws.ID)
	_, checks["start"] = r.svc.StartWorkspace(t.Context(), other.ID, ws.ID, dto.AppWorkspaceStartRequest{})
	checks["delete"] = r.svc.DeleteWorkspace(t.Context(), other.ID, ws.ID)
	_, checks["snapshot"] = r.svc.SnapshotWorkspace(t.Context(), other.ID, ws.ID, dto.AppWorkspaceSnapshotRequest{Name: "s"})
	_, checks["stats"] = r.svc.WorkspaceStats(t.Context(), other.ID, ws.ID)
	_, _, checks["entry"] = r.svc.WorkspaceEntryFor(other.ID, ws.ID, "web")
	_, _, checks["tunnel"] = r.svc.WorkspaceTunnelTarget(other.ID, ws.ID, "ssh")
	for name, err := range checks {
		if productCode(err) != messages.ErrorWorkspaceNotFound {
			t.Fatalf("%s across instances: %v", name, err)
		}
	}
	if list, err := r.svc.Workspaces(t.Context(), other.ID); err != nil || len(list) != 0 {
		t.Fatalf("the other instance lists %v %v", list, err)
	}
	if _, err := r.svc.Workspace(t.Context(), inst.ID, ws.ID); err != nil {
		t.Fatalf("its own: %v", err)
	}
}

// A start may wait for busy cards: it waits holding nothing, is claimed
// once the card is free, and stops again when the wait runs out; a running
// workspace past its max lifetime is stopped with a reason.
func TestWorkspaceWaitsAndLifetime(t *testing.T) {
	r, inst, _ := benchRig(t)
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "probe", NodeUUID: r.a.UUID, GPUIndexes: []int{1}}, 0); err != nil {
		t.Fatal(err)
	}
	req := wsRequest("waits", 1)
	req.Wait = &dto.AppJobRunWait{TimeoutSeconds: 60}
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0)
	if err != nil || ws.State != proto.WorkspaceWaiting || len(ws.GPUIndexes) != 0 || ws.Wait == nil || ws.Wait.Reason == nil ||
		ws.Wait.Reason.Code != messages.ErrorWorkspaceCardsBusy {
		t.Fatalf("waiting = %+v %v", ws, err)
	}
	if _, ok := r.bodyOf(t, ws.ID); ok {
		t.Fatal("a waiting workspace that never ran is sent to its node")
	}
	r.svc.passWorkspaces(time.Now())
	if got := r.workspace(t, ws.ID); got.State != proto.WorkspaceWaiting {
		t.Fatalf("claimed while the card is busy: %+v", got)
	}
	r.svc.passWorkspaces(time.Now().Add(2 * time.Minute))
	if got := r.workspace(t, ws.ID); got.Desired != proto.WorkspaceDesiredStopped || got.Failure == nil ||
		got.Failure.Code != proto.ErrorWorkspaceWaitTimeout {
		t.Fatalf("after its wait = %+v", got)
	}

	life := wsRequest("short", 2)
	life.MaxLifetimeSeconds = 60
	short, err := r.svc.CreateWorkspace(t.Context(), inst.ID, life, 0)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.bodyOf(t, short.ID)
	r.reportWS(t, r.a, short, proto.WorkspaceRunning, b.Generation, b.Binding)
	if got := r.workspace(t, short.ID); got.StopsAt == nil {
		t.Fatalf("no stop time: %+v", got)
	}
	r.svc.passWorkspaces(time.Now())
	if got := r.workspace(t, short.ID); got.Desired != proto.WorkspaceDesiredRunning {
		t.Fatalf("stopped before its lifetime: %+v", got)
	}
	r.svc.passWorkspaces(time.Now().Add(2 * time.Minute))
	got := r.workspace(t, short.ID)
	if got.Desired != proto.WorkspaceDesiredStopped || got.Failure == nil || got.Failure.Code != proto.ErrorWorkspaceLifetime || got.Failure.Params["seconds"] != "60" || len(got.GPUIndexes) != 0 {
		t.Fatalf("past its lifetime = %+v", got)
	}
}

// A snapshot is asked of the node with the next sequence and the cap; its
// success registers the image in the catalog as a snapshot present on
// that node; a second one is refused while the first runs.
func TestWorkspaceSnapshotRegistersItsImage(t *testing.T) {
	r, inst, _ := benchRig(t)
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.SnapshotWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceSnapshotRequest{Name: "base"}); productCode(err) != messages.ErrorWorkspaceStateConflict {
		t.Fatalf("a snapshot before its container exists: %v", err)
	}
	b, _ := r.bodyOf(t, ws.ID)
	r.reportWS(t, r.a, ws, proto.WorkspaceRunning, b.Generation, b.Binding)
	if _, err := r.svc.SnapshotWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceSnapshotRequest{Name: "base", Exclude: []string{"relative"}}); productCode(err) != messages.ErrorWorkspaceRequestInvalid {
		t.Fatalf("a relative exclude: %v", err)
	}
	got, err := r.svc.SnapshotWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceSnapshotRequest{Name: "base", Exclude: []string{"/root/.cache"}})
	if err != nil || got.Snapshot == nil || got.Snapshot.Seq != 1 || got.Snapshot.State != approw.SnapshotRunning ||
		got.Snapshot.Ref != proto.WorkspaceSnapshotRef(ws.ID, 1) || got.Snapshot.MaxBytes != approw.DefaultSnapshotMaxBytes {
		t.Fatalf("snapshot = %+v %v", got.Snapshot, err)
	}
	if body, _ := r.bodyOf(t, ws.ID); body.Snapshot == nil || body.Snapshot.Seq != 1 || !reflect.DeepEqual(body.Snapshot.Exclude, []string{"/root/.cache"}) {
		t.Fatalf("snapshot body = %+v", body.Snapshot)
	}
	if _, err := r.svc.SnapshotWorkspace(t.Context(), "", ws.ID, dto.AppWorkspaceSnapshotRequest{Name: "again"}); productCode(err) != messages.ErrorWorkspaceSnapshotRunning {
		t.Fatalf("a second snapshot: %v", err)
	}
	if err := r.st.ApplyAppWorkspaceStatuses([]approw.WorkspaceReport{{NodeID: r.a.ID, ID: ws.ID, State: proto.WorkspaceRunning, Container: true,
		Generation: b.Generation, Binding: b.Binding, Snapshot: &approw.WorkspaceSnapshotReport{Seq: 1, State: approw.SnapshotSucceeded,
			ImageID: "sha256:abc", SizeBytes: 3 << 30}}}); err != nil {
		t.Fatal(err)
	}
	done := r.workspace(t, ws.ID)
	if done.Snapshot.State != approw.SnapshotSucceeded || done.Snapshot.SizeBytes != 3<<30 || done.Snapshot.ImageID == 0 {
		t.Fatalf("done = %+v", done.Snapshot)
	}
	img, err := r.st.GetImage(done.Snapshot.ImageID)
	if err != nil || img.ImageRef != proto.WorkspaceSnapshotRef(ws.ID, 1) || img.Source != "snapshot" {
		t.Fatalf("catalog row = %+v %v", img, err)
	}
	rows, err := r.svc.WorkspaceSnapshotTasks().List(t.Context(), taskQuery())
	if err != nil || len(rows) != 1 || rows[0].Task.ID != ws.ID || rows[0].Task.Kind != "workspace_snapshot" {
		t.Fatalf("task rows = %+v %v", rows, err)
	}
}

// A node that holds workspaces is not deleted unless forced; once a forced
// delete removed it, each workspace is failed with WORKSPACE_NODE_LOST on no
// node, holding no card, with delete its only action, for its app to read
// until it deletes it or the retention runs out; an offline node shows on
// the workspace, which keeps its state.
func TestNodeDeleteAndOfflineNodes(t *testing.T) {
	r, inst, _ := benchRig(t)
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab", 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if got := r.workspace(t, ws.ID); got.Node.Online || got.State != proto.WorkspacePending || slices.Contains(got.Actions, WorkspaceActionTerminal) {
		t.Fatalf("offline = %+v", got)
	}
	if err := r.svc.RefuseNodeWithWorkspaces(t.Context(), r.a.UUID); productCode(err) != messages.ErrorNodeHasWorkspaces || productParams(err)["count"] != 1 {
		t.Fatalf("node delete: %v", err)
	}
	if err := r.svc.NodeWorkspacesLost(t.Context(), r.a.ID, r.a.Name); err != nil {
		t.Fatal(err)
	}
	lost, err := r.svc.Workspace(t.Context(), inst.ID, ws.ID)
	if err != nil || lost.State != proto.WorkspaceFailed || lost.Failure == nil || lost.Failure.Code != proto.ErrorWorkspaceNodeLost ||
		lost.Node.UUID != "" || len(lost.GPUIndexes) != 0 || len(lost.Ports) != 0 || !slices.Equal(lost.Actions, []string{WorkspaceActionDelete}) {
		t.Fatalf("a workspace after its forced node delete = %+v %v", lost, err)
	}
	if _, err := r.svc.StartWorkspace(t.Context(), inst.ID, ws.ID, dto.AppWorkspaceStartRequest{}); productCode(err) != messages.ErrorWorkspaceStateConflict {
		t.Fatalf("start of a lost workspace: %v", err)
	}
	if _, err := r.svc.RecreateWorkspace(t.Context(), inst.ID, ws.ID, dto.AppWorkspaceRecreateRequest{DiscardChanges: true}); productCode(err) != messages.ErrorWorkspaceStateConflict {
		t.Fatalf("recreate of a lost workspace: %v", err)
	}
	// A pass within the retention keeps it; one past it deletes it.
	r.svc.passWorkspaces(time.Now())
	if _, err := r.svc.Workspace(t.Context(), "", ws.ID); err != nil {
		t.Fatalf("a lost workspace went before its retention: %v", err)
	}
	r.svc.passWorkspaces(time.Now().Add(NodeLostRetention + time.Minute))
	if _, err := r.svc.Workspace(t.Context(), "", ws.ID); productCode(err) != messages.ErrorWorkspaceNotFound {
		t.Fatalf("a lost workspace outlived its retention: %v", err)
	}
	// Its card is free again.
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "probe", NodeUUID: r.a.UUID, GPUIndexes: []int{0}}, 0); err == nil {
		t.Fatal("a job started on an offline node")
	} else if productCode(err) == messages.ErrorAppJobCardBusy {
		t.Fatalf("the card is still held: %v", err)
	}
}

// Ports open only on a running workspace, and only through the pool: no
// pool is APP_ENTRY_NOT_CONFIGURED; with one, the port is given an entry
// port that resolves back to the workspace's host port.
func TestWorkspaceHTTPPortsUseThePool(t *testing.T) {
	r, inst, _ := benchRig(t)
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.svc.WorkspaceEntryFor("", ws.ID, "web"); productCode(err) != messages.ErrorWorkspaceNotRunning {
		t.Fatalf("a port of a pending workspace: %v", err)
	}
	b, _ := r.bodyOf(t, ws.ID)
	r.reportWS(t, r.a, ws, proto.WorkspaceRunning, b.Generation, b.Binding)
	if _, _, err := r.svc.WorkspaceEntryFor("", ws.ID, "web"); productCode(err) != messages.ErrorAppEntryNotConfigured {
		t.Fatalf("no pool: %v", err)
	}
	if _, _, err := r.svc.WorkspaceEntryFor("", ws.ID, "ssh"); productCode(err) != messages.ErrorWorkspacePortProtocol {
		t.Fatalf("a tcp port through the entry: %v", err)
	}
	if _, _, err := r.svc.WorkspaceEntryFor("", ws.ID, "nope"); productCode(err) != messages.ErrorWorkspacePortNotFound {
		t.Fatalf("no such port: %v", err)
	}
	r.svc.entryPorts = []int{39001, 39002}
	target, port, err := r.svc.WorkspaceEntryFor("", ws.ID, "web")
	if err != nil || port != 39001 || !target.Workspace || target.WebPort != portOf(ws, "web").HostPort || target.Owner != inst.ID || !target.Running {
		t.Fatalf("entry = %+v %d %v", target, port, err)
	}
	if got, ok := r.svc.EntryByPort(39001); !ok || got.ID != ws.ID || got.PortName != "web" || got.Owner != inst.ID {
		t.Fatalf("entry by port = %+v %v", got, ok)
	}
	node, host, err := r.svc.WorkspaceTunnelTarget("", ws.ID, "ssh")
	if err != nil || node != r.a.UUID || host != portOf(ws, "ssh").HostPort {
		t.Fatalf("tunnel target = %s %d %v", node, host, err)
	}
	// A stop gives the entry port back.
	if _, err := r.svc.StopWorkspace(t.Context(), "", ws.ID); err != nil {
		t.Fatal(err)
	}
	if got := r.workspace(t, ws.ID); portOf(got, "web").EntryPort != 0 {
		t.Fatalf("a stopped workspace keeps its entry port: %+v", got.Ports)
	}
}

// The ssh user a create request names is kept with the workspace and read
// back into its ssh command; a request without one logs in as root.
func TestWorkspaceSSHUserIsKept(t *testing.T) {
	r, inst, _ := benchRig(t)
	req := wsRequest("lab")
	req.SSHUser = "jovyan"
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, req, 0)
	if err != nil {
		t.Fatal(err)
	}
	read := r.workspace(t, ws.ID)
	if ws.SSHUser != "jovyan" || read.SSHUser != "jovyan" || !strings.HasSuffix(read.Connect.SSHCommand, "' jovyan@"+ws.ID) {
		t.Fatalf("created %q, read %q: %q", ws.SSHUser, read.SSHUser, read.Connect.SSHCommand)
	}
	plain, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("plain"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if read := r.workspace(t, plain.ID); read.SSHUser != "root" || !strings.HasSuffix(read.Connect.SSHCommand, "' root@"+plain.ID) {
		t.Fatalf("default: %q %q", read.SSHUser, read.Connect.SSHCommand)
	}
}

// A workspace's stats carry its node's logical CPU count, the scale of
// cpu_percent (100 per CPU), and null while the node has not reported it.
func TestWorkspaceStatsCarryTheNodesCPUCount(t *testing.T) {
	r, inst, _ := benchRig(t)
	ws, err := r.svc.CreateWorkspace(t.Context(), inst.ID, wsRequest("lab"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.DB().Model(&store.Node{}).Where("id = ?", r.a.ID).Update("cpu_cores", 0).Error; err != nil {
		t.Fatal(err)
	}
	if st, err := r.svc.WorkspaceStats(t.Context(), inst.ID, ws.ID); err != nil || st.CPUCores != nil {
		t.Fatalf("unknown: %+v %v", st.CPUCores, err)
	}
	if err := r.st.DB().Model(&store.Node{}).Where("id = ?", r.a.ID).Update("cpu_cores", 64).Error; err != nil {
		t.Fatal(err)
	}
	if st, err := r.svc.WorkspaceStats(t.Context(), inst.ID, ws.ID); err != nil || st.CPUCores == nil || *st.CPUCores != 64 {
		t.Fatalf("known: %+v %v", st.CPUCores, err)
	}
}
