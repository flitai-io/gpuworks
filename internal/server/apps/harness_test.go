package apps

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// fakeNodes is the hub as apps see it: which nodes are connected with which
// capabilities, and what was pushed to them. A push to a node in failPush
// fails, as one to a session that just dropped does.
type fakeNodes struct {
	mu       sync.Mutex
	online   map[string]bool
	caps     map[string][]string
	pushes   map[string][]proto.StateUpdate
	failPush map[string]bool
	progress map[string]float64
	forgot   []string
}

func newFakeNodes() *fakeNodes {
	return &fakeNodes{online: map[string]bool{}, caps: map[string][]string{}, pushes: map[string][]proto.StateUpdate{},
		failPush: map[string]bool{}, progress: map[string]float64{}}
}

func (f *fakeNodes) connect(uuid string, caps ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.online[uuid], f.caps[uuid] = true, caps
}

func (f *fakeNodes) Online(uuid string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.online[uuid]
}

func (f *fakeNodes) NodeCaps(uuid string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online[uuid] {
		return nil
	}
	return append([]string(nil), f.caps[uuid]...)
}

func (f *fakeNodes) PushToNode(uuid string, su proto.StateUpdate) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online[uuid] {
		return errors.New("node not connected: " + uuid)
	}
	if f.failPush[uuid] {
		return errors.New("session closed")
	}
	f.pushes[uuid] = append(f.pushes[uuid], su)
	return nil
}

func (f *fakeNodes) pushed(uuid string) []proto.StateUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proto.StateUpdate(nil), f.pushes[uuid]...)
}

func (f *fakeNodes) AppProgress(id string) (float64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.progress[id]
	return p, ok
}

func (f *fakeNodes) ForgetAppProgress(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.progress, id)
	f.forgot = append(f.forgot, id)
}

// rig is a service on a real in-memory store, with two registered nodes.
type rig struct {
	st    *store.Store
	bus   *bus.Bus
	nodes *fakeNodes
	svc   *Service
	a, b  *store.Node
	// plans records each planned pull; planErr fails them.
	plans   []string
	planErr error
	// ready is each node's storage report so far: a report is the node's
	// whole list.
	ready map[uint][]proto.StorageStatus
	// planner plans the ranks of runs over several nodes.
	planner *fakePlanner
}

// fakePlanner is the network as runs over several nodes see it: every node
// at 10.0.0.<id> on one Ethernet compute network (rdma: a host RDMA one),
// unless err refuses the group (as nodes on different networks are);
// vendorless names nodes whose cards' vendor runs no multi-node jobs. calls
// counts the plans.
type fakePlanner struct {
	mu         sync.Mutex
	err        error
	rdma       bool
	vendorless map[uint]bool
	calls      int
}

func (p *fakePlanner) PlanRanks(nodeIDs []uint, withCards bool) ([]RankPlan, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	out := make([]RankPlan, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		plan := RankPlan{NodeID: id, Address: fmt.Sprintf("10.0.0.%d", id),
			Env: map[string]string{"NCCL_SOCKET_IFNAME": "eth1", "GLOO_SOCKET_IFNAME": "eth1", "NCCL_IB_DISABLE": "1"}}
		if p.rdma {
			plan.Env = map[string]string{"NCCL_SOCKET_IFNAME": "eth1", "NCCL_IB_DISABLE": "0", "NCCL_NET": "IB", "NCCL_IB_HCA": "mlx5_0:1"}
			plan.DockerArgs = []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}
		}
		out = append(out, plan)
	}
	return out, nil
}

func (p *fakePlanner) NetworkGroups(nodeIDs []uint) ([]NetworkGroup, map[uint]RankNode, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	info := map[uint]RankNode{}
	for _, id := range nodeIDs {
		info[id] = RankNode{Groups: []string{"network-7", "management"}, VendorOK: !p.vendorless[id]}
	}
	return []NetworkGroup{{Key: "network-7", Name: "rdma-a", Type: "host_rdma"}, {Key: "management", Name: "management", Type: "host_ethernet"}}, info, nil
}

func newRig(t *testing.T) *rig {
	t.Helper()
	b := bus.New()
	st, err := store.Open("file:"+t.Name()+"?mode=memory&cache=shared", b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	box, err := auth.NewSecretbox("apps-test-master-secret-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
	r := &rig{st: st, bus: b, nodes: newFakeNodes(), planner: &fakePlanner{vendorless: map[uint]bool{}}}
	if r.a, err = st.RegisterNode("node-a", store.HashToken("ta"), "host-a"); err != nil {
		t.Fatal(err)
	}
	if r.b, err = st.RegisterNode("node-b", store.HashToken("tb"), "host-b"); err != nil {
		t.Fatal(err)
	}
	r.svc = New(Options{Store: st, Nodes: r.nodes, Bus: b, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		IdentitySecret: func(id string) string { return "identity-" + id },
		RunTokens: func(id string) RunTokens {
			return RunTokens{Gateway: "sk-gwjob-" + id, Apps: "gwapps_" + id, Platform: "gwplat_" + id}
		},
		RDMADockerArgs: []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"},
		Ranks:          r.planner,
		Images:         st,
		PlanPull: func(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error) {
			r.plans = append(r.plans, image)
			if r.planErr != nil {
				return nil, r.planErr
			}
			out := []proto.ImagePullCandidate{{Ref: image}}
			// As the planner does: the image first, each other reference once.
			seen := map[string]bool{image: true}
			for _, c := range copies {
				if !seen[c] {
					seen[c] = true
					out = append(out, proto.ImagePullCandidate{Ref: c})
				}
			}
			return out, nil
		}})
	return r
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// grantsFor are the grants an administrator gives a file: every risky
// capability it declares, console_origin only when consoleOrigin.
func grantsFor(t *testing.T, compose string, consoleOrigin bool) []string {
	t.Helper()
	spec, problems := appspec.Parse([]byte(compose))
	if len(problems) > 0 {
		return nil
	}
	var out []string
	for _, c := range spec.RiskyCapabilities() {
		if c != appspec.CapConsoleOrigin || consoleOrigin {
			out = append(out, c)
		}
	}
	return out
}

// install imports a fixture app, granted what it declares (console_origin
// only when consoleOrigin).
func (r *rig) install(t *testing.T, name string, consoleOrigin bool) dto.AppImportResult {
	t.Helper()
	compose := fixture(t, name)
	res, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: compose, Grants: grantsFor(t, compose, consoleOrigin)})
	if err != nil || len(problems) > 0 {
		t.Fatalf("import %s: %v %v", name, problems, err)
	}
	return res
}

// sharedStorage creates a shared storage ready and writable on node.
func (r *rig) sharedStorage(t *testing.T, name string, node *store.Node, enabled bool) uint {
	t.Helper()
	row, err := r.st.CreateStorage(&store.Storage{Name: name, Type: proto.StorageSharedDir, Enabled: true, AllNodes: true, Path: "/mnt/" + name}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.ready == nil {
		r.ready = map[uint][]proto.StorageStatus{}
	}
	r.ready[node.ID] = append(r.ready[node.ID], proto.StorageStatus{ID: row.ID, State: proto.StorageStateReady, Path: row.Path, Writable: true})
	if err := r.st.ApplyStorageStatus(node.ID, proto.StorageStatusReport{Storages: r.ready[node.ID]}); err != nil {
		t.Fatal(err)
	}
	if !enabled {
		off := false
		if _, err := r.st.UpdateStorage(row.ID, store.StoragePatch{Enabled: &off}); err != nil {
			t.Fatal(err)
		}
	}
	return row.ID
}

func productCode(err error) string {
	var p interface{ Code() string }
	if errors.As(err, &p) {
		return p.Code()
	}
	return ""
}

// versioned is compose naming version (x-gpuworks.version).
func versioned(compose, version string) string {
	if version == "" {
		return compose
	}
	return strings.Replace(compose, "  schema: 2\n", "  schema: 2\n  version: \""+version+"\"\n", 1)
}

// indexOf is the index of the compose files (each names its version), as
// gpuworks app index build writes it.
func indexOf(t *testing.T, composes map[string]string) appindex.MemFS {
	t.Helper()
	dir := t.TempDir()
	for name, compose := range composes {
		writeApp(t, dir, name, compose)
	}
	files, _, err := appindex.Build(dir, appindex.BuildOptions{Known: accelerator.KnownVendors()})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// writeApp writes an app directory below dir.
func writeApp(t *testing.T, dir, name, compose string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
}

// seed embeds the index of composes in the service and seeds it, as a
// server's start does.
func (r *rig) seed(t *testing.T, composes map[string]string) error {
	t.Helper()
	if err := r.svc.SetEmbedded(indexOf(t, composes)); err != nil {
		t.Fatal(err)
	}
	return r.svc.SeedBuiltin(t.Context())
}

// connect brings node online, in the store and on the hub, with caps.
func (r *rig) connect(t *testing.T, node *store.Node, caps ...string) {
	t.Helper()
	if err := r.st.SetNodeState(node.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	r.nodes.connect(node.UUID, caps...)
}
