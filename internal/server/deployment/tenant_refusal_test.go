package deployment

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Run with the tag the server's tests take, as make test does:
//
//	CGO_ENABLED=0 go test -tags tenantguard -run 'TestTenantRefusal' ./internal/server/deployment/

type explainedRefusal struct{ error }

func (explainedRefusal) Diagnostics() string { return "gpu-host-17 has no HAMi" }

// A refusal over a node keeps its Kind, code and node name for another
// tenant's caller, and loses the addresses, networks, paths and storages at
// every depth (the agent's probe output among them, and the other node's
// network where COMPUTE_NETWORK_MISMATCH names it, not an expected type
// elsewhere), a detail that spells one of them, and the cause that carries
// diagnostics. Its English text goes only when it spells one of the dropped
// values; a refusal without a code never keeps its text; the causes the API answers 503 by pass through.
func TestTenantRefusal(t *testing.T) {
	read := func(err error) string {
		t.Helper()
		var product *messages.ProductError
		if !errors.As(err, &product) {
			return fmt.Sprintf("kind %d, no code: %s", KindOf(err), err)
		}
		params, _ := json.Marshal(product.Params())
		return fmt.Sprintf("kind %d, %s %s: %s", KindOf(err), product.Code(), params, err)
	}
	nested := invalid(fmt.Errorf("plan: %w", messages.WrapProductError("DEPLOYMENT_NEVER_FITS", "gpu-host-17 cannot fit it",
		map[string]any{"node": "gpu-host-17", "pool": 3, "detail": "dial 10.0.0.1 refused", "reason_params": map[string]any{"node": "gpu-host-17", "backend": "hami", "address": "10.0.0.1"},
			"holders": []map[string]any{{"deployment": "mine", "storage": "models-nfs"}}},
		explainedRefusal{errors.New("probe on gpu-host-17 failed")})))
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"nested": {nested, `kind 1, DEPLOYMENT_NEVER_FITS {"holders":[{"deployment":"mine"}],"node":"gpu-host-17","pool":3,"reason_params":{"backend":"hami","node":"gpu-host-17"}}: gpu-host-17 cannot fit it`},
		"spelled": {invalid(messages.NewProductError("STORAGE_UNAVAILABLE_ON_NODE", "storage models-nfs is not usable on node gpu-host-17",
			map[string]any{"storage": "models-nfs", "storage_id": 4, "node": "gpu-host-17"})), `kind 1, STORAGE_UNAVAILABLE_ON_NODE {"node":"gpu-host-17"}: ` + tenantRefusalText},
		"standalone": {invalid(messages.NewProductError("NODE_SHORT", "node gpu-host-17 lacks 40 GiB", map[string]any{"node": "gpu-host-17", "storage_id": 4})),
			`kind 1, NODE_SHORT {"node":"gpu-host-17"}: node gpu-host-17 lacks 40 GiB`},
		"clean": {conflict(messages.NewProductError("SERVED_NAME_IN_USE", "served name chat is used by mine", map[string]any{"served_name": "chat", "deployment": "mine", "deployment_id": 4})),
			`kind 2, SERVED_NAME_IN_USE {"deployment":"mine","deployment_id":4,"served_name":"chat"}: served name chat is used by mine`},
		"network mismatch": {invalid(messages.NewProductError("COMPUTE_NETWORK_MISMATCH", "node gpu-host-18 is on compute network ib-east, gpu-host-17 on ib-west",
			map[string]any{"node": "gpu-host-18", "network": "ib-east", "other": "gpu-host-17", "expected": "ib-west"})),
			`kind 1, COMPUTE_NETWORK_MISMATCH {"node":"gpu-host-18","other":"gpu-host-17"}: ` + tenantRefusalText},
		"expected elsewhere": {invalid(messages.NewProductError("FIELD_TYPE", "tp must be a number", map[string]any{"field": "tp", "expected": "number"})),
			`kind 1, FIELD_TYPE {"expected":"number","field":"tp"}: tp must be a number`},
		"probe detail": {invalid(messages.NewProductError("PARTITION_PROBE_FAILED", "partition backend hami is unavailable: probe failed: ld.so: /opt/hami/libvgpu.so missing",
			map[string]any{"node": "gpu-host-19", "backend": "HAMi", "reason_code": "PARTITION_PROBE_FAILED", "probe_detail": "ld.so: /opt/hami/libvgpu.so missing"})),
			`kind 1, PARTITION_PROBE_FAILED {"backend":"HAMi","node":"gpu-host-19","reason_code":"PARTITION_PROBE_FAILED"}: ` + tenantRefusalText},
		"rank transport invalid": {invalid(messages.NewProductError(messages.ErrorRankTransportEnvInvalid, `rank 0 on gpu-host-17: BKCL_RDMA_NICS names "eth9" outside selected rails (ens1f0, ens1f1)`,
			map[string]any{"node": "gpu-host-17", "env": "BKCL_RDMA_NICS", "netdev": "eth9", "available": "ens1f0, ens1f1"})),
			`kind 1, RANK_TRANSPORT_ENV_INVALID {"env":"BKCL_RDMA_NICS","netdev":"eth9","node":"gpu-host-17"}: ` + tenantRefusalText},
		"empty code": {invalid(messages.NewProductError("", "node gpu-host-17 mounts /data/models", nil)), "kind 1, no code: " + tenantRefusalText},
		"codeless":   {conflict(errors.New("download writer at 10.0.0.1 must acknowledge")), "kind 2, no code: " + tenantRefusalText},
		"internal":   {fmt.Errorf("load node gpu-host-17: %w", errors.New("disk")), "kind 0, no code: " + tenantRefusalText},
	} {
		got := tenantRefusal(c.err)
		if read(got) != c.want {
			t.Errorf("%s: %s\nwant %s", name, read(got), c.want)
		}
		var explained interface{ Diagnostics() string }
		if errors.As(got, &explained) {
			t.Errorf("%s: the refusal still carries diagnostics %q", name, explained.Diagnostics())
		}
	}
	for _, cause := range []error{store.ErrBusinessWritesClosed, store.ErrStaleSchedulingGeneration} {
		err := internal(fmt.Errorf("node gpu-host-17: %w", cause))
		if got := tenantRefusal(err); got != err {
			t.Errorf("%v: tenantRefusal = %v, want it unchanged", cause, got)
		}
	}
}

func TestTenantRankTransportInvalidHidesRailsAndIPs(t *testing.T) {
	ifaces := map[string][]proto.NetInterface{
		"node-a": {
			{Name: "ens1f0", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.10/24"}},
			{Name: "ens1f1", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.11/24"}},
		},
		"node-b": {
			{Name: "enp8s0f0", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.20/24"}},
			{Name: "enp8s0f1", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.21/24"}},
		},
	}
	ports := map[string][]proto.RDMAPort{
		"node-a": {
			{Device: "mlx5_0", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "ens1f0"},
			{Device: "mlx5_1", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "ens1f1"},
		},
		"node-b": {
			{Device: "mlx5_0", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "enp8s0f0"},
			{Device: "mlx5_1", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "enp8s0f1"},
		},
	}
	svc, model := setupMultiNodeHostRDMA(t, "kunlunxin", ports, ifaces)
	req := dto.DeployRequest{
		Name: "tenant-kunlun", ModelID: model.ID, Engine: "sglang",
		TargetVendor: "kunlunxin", Image: "example/kunlun:sglang",
		NNodes: 2, NodeUUIDs: []string{"node-a", "node-b"},
		Placement:          &placement.Document{TP: degree(4), PP: degree(1)},
		ContainerOverrides: map[string]any{"env": map[string]any{"BKCL_RDMA_NICS": "eth99"}},
	}

	// Non-default tenant evaluate strips available and does not leak host NICs or compute IPs.
	eval, err := svc.Evaluate(t.Context(), store.TenantID(2), dto.EvaluateRequest{DeployRequest: req})
	if err != nil {
		t.Fatalf("evaluate error: %v", err)
	}
	if eval.OK || len(eval.Errors) == 0 || eval.Errors[0].Code != messages.ErrorRankTransportEnvInvalid {
		t.Fatalf("evaluate = OK:%v errors:%+v, want %s", eval.OK, eval.Errors, messages.ErrorRankTransportEnvInvalid)
	}
	if _, leaked := eval.Errors[0].Params["available"]; leaked {
		t.Fatalf("evaluate leaked available param: %+v", eval.Errors[0].Params)
	}
	if eval.Errors[0].Params["node"] != "node-a" {
		t.Fatalf("evaluate error node = %v, want node-a", eval.Errors[0].Params["node"])
	}
	errJSON, _ := json.Marshal(eval.Errors)
	for _, secret := range []string{"ens1f0", "ens1f1", "enp8s0f0", "enp8s0f1", "198.51.100.10", "198.51.100.20"} {
		if strings.Contains(string(errJSON), secret) {
			t.Fatalf("evaluate errors leaked %q: %s", secret, errJSON)
		}
	}

	// Non-default tenant create refusal strips available and scrubs the English text.
	_, err = svc.Create(t.Context(), Caller{Tenant: store.TenantID(2), Account: 9}, req)
	var product *messages.ProductError
	if !errors.As(err, &product) || product.Code() != messages.ErrorRankTransportEnvInvalid {
		t.Fatalf("create err = %v, want %s", err, messages.ErrorRankTransportEnvInvalid)
	}
	if _, leaked := product.Params()["available"]; leaked {
		t.Fatalf("create refusal leaked available param: %+v", product.Params())
	}
	if product.Params()["node"] != "node-a" {
		t.Fatalf("create refusal node = %v, want node-a", product.Params()["node"])
	}
	if product.Error() != tenantRefusalText {
		t.Fatalf("create refusal text = %q, want %q", product.Error(), tenantRefusalText)
	}
	for _, secret := range []string{"ens1f0", "ens1f1", "enp8s0f0", "enp8s0f1", "198.51.100.10", "198.51.100.20"} {
		if strings.Contains(product.Error(), secret) {
			t.Fatalf("create refusal text leaked %q: %s", secret, product.Error())
		}
	}

	// Non-default tenant distributed edit refusal (PUT /api/v1/deployments/{id})
	// must also scrub available rails and raw English prose, while default-tenant
	// edits preserve available rails for platform operators.
	autoReq := req
	autoReq.ContainerOverrides = nil
	autoReq.Name = "tenant-kunlun-edit"
	created, err := svc.Create(t.Context(), Caller{Tenant: store.TenantID(2), Account: 9}, autoReq)
	if err != nil {
		t.Fatalf("create auto-populated deployment: %v", err)
	}
	storedDep, err := svc.d.Store.GetDeployment(created.ID)
	if err != nil {
		t.Fatalf("get stored deployment: %v", err)
	}
	eng, err := deploy.SelectEngine(storedDep.Engine)
	if err != nil {
		t.Fatalf("select engine: %v", err)
	}
	nodeA, err := svc.d.Store.NodeWithGPUs("node-a")
	if err != nil {
		t.Fatalf("load node-a: %v", err)
	}
	runEdit := func(dep *store.Deployment, editReq dto.DeployRequest) error {
		t.Helper()
		launch, err := svc.MaterializeEditedLaunch(eng.Name(), &editReq, dep, model, deploy.CatalogSelection{}, nodeA, deploy.LaunchConfig{})
		if err != nil {
			t.Fatalf("materialize edited launch: %v", err)
		}
		return svc.PreflightDistributedEdit(t.Context(), dep, &editReq, eng, launch, deploy.CatalogSelection{}, model)
	}
	badEditReq := req
	badEditReq.Name = storedDep.Name
	editErr := runEdit(storedDep, badEditReq)
	var editProduct *messages.ProductError
	if !errors.As(editErr, &editProduct) || editProduct.Code() != messages.ErrorRankTransportEnvInvalid {
		t.Fatalf("tenant edit err = %v, want %s", editErr, messages.ErrorRankTransportEnvInvalid)
	}
	if _, leaked := editProduct.Params()["available"]; leaked {
		t.Fatalf("tenant edit refusal leaked available param: %+v", editProduct.Params())
	}
	if editProduct.Params()["node"] != "node-a" {
		t.Fatalf("tenant edit refusal node = %v, want node-a", editProduct.Params()["node"])
	}
	if editProduct.Error() != tenantRefusalText {
		t.Fatalf("tenant edit refusal text = %q, want %q", editProduct.Error(), tenantRefusalText)
	}
	for _, secret := range []string{"ens1f0", "ens1f1", "enp8s0f0", "enp8s0f1", "198.51.100.10", "198.51.100.20"} {
		if strings.Contains(editProduct.Error(), secret) {
			t.Fatalf("tenant edit refusal text leaked %q: %s", secret, editProduct.Error())
		}
	}

	// Default-tenant edit retains available rails for platform administrators.
	adminDep := *storedDep
	adminDep.TenantID = store.DefaultTenantID
	adminEditReq := req
	adminEditReq.Name = storedDep.Name
	adminErr := runEdit(&adminDep, adminEditReq)
	var adminProduct *messages.ProductError
	if !errors.As(adminErr, &adminProduct) || adminProduct.Code() != messages.ErrorRankTransportEnvInvalid {
		t.Fatalf("default-tenant edit err = %v, want %s", adminErr, messages.ErrorRankTransportEnvInvalid)
	}
	if got, _ := adminProduct.Params()["available"].(string); got != "ens1f0, ens1f1" {
		t.Fatalf("default-tenant edit available = %q, want %q", got, "ens1f0, ens1f1")
	}
}

func TestKunlunUnitSuggestRejectsHeterogeneousNICsAndScrubsTenant(t *testing.T) {
	ifaces := map[string][]proto.NetInterface{
		"node-a": {
			{Name: "ens1f0", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.10/24"}},
			{Name: "ens1f1", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.11/24"}},
		},
		"node-b": {
			{Name: "ens1f0", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.12/24"}},
			{Name: "ens1f1", State: "up", SpeedMbps: 200000, Addrs: []string{"198.51.100.13/24"}},
		},
	}
	ports := map[string][]proto.RDMAPort{
		"node-a": {
			{Device: "mlx5_0", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "ens1f0"},
			{Device: "mlx5_1", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "ens1f1"},
		},
		"node-b": {
			{Device: "mlx5_0", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "ens1f0"},
			{Device: "mlx5_1", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: "ens1f1"},
		},
	}
	svc, model := setupMultiNodeHostRDMA(t, "kunlunxin", ports, ifaces)
	st := svc.d.Store
	netSvc := network.New(st, network.StoreCatalog{Store: st})
	nets, err := st.ListNetworks()
	if err != nil || len(nets) == 0 {
		t.Fatalf("list networks: %v (len=%d)", err, len(nets))
	}
	rdmaNetID := nets[0].ID

	addNode := func(uuid, mgmtIP, nic0, nic1, ip0, ip1 string) {
		t.Helper()
		if _, err := st.RegisterNode(uuid, store.HashToken("token"), uuid); err != nil {
			t.Fatal(err)
		}
		inv := testManagement(mgmtIP)
		inv.CrossHostDevices = map[string]bool{"/dev/xdrdrv": true}
		inv.Interfaces = append(inv.Interfaces,
			proto.NetInterface{Name: nic0, State: "up", SpeedMbps: 200000, Addrs: []string{ip0}},
			proto.NetInterface{Name: nic1, State: "up", SpeedMbps: 200000, Addrs: []string{ip1}},
		)
		inv.RDMAPorts = []proto.RDMAPort{
			{Device: "mlx5_0", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: nic0},
			{Device: "mlx5_1", Port: 1, State: "ACTIVE", LinkLayer: "Ethernet", RateGbps: 200, NetDev: nic1},
		}
		if err := st.UpdateNodeStatus(uuid, proto.NodeStatus{
			Sys:     proto.SysInfo{Hostname: uuid, OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"},
			Network: inv,
			GPUs: []proto.GPUInfo{
				{Index: 0, Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true},
				{Index: 1, Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := netSvc.Attach(rdmaNetID, network.AttachmentSpec{NodeUUID: uuid}); err != nil {
			t.Fatal(err)
		}
	}
	// Heterogeneous pair (different NIC names) + compatible pair (matching NIC names).
	addNode("node-c", "192.0.2.12", "enp8s0f0", "enp8s0f1", "198.51.100.20/24", "198.51.100.21/24")
	addNode("node-d", "192.0.2.13", "enp8s0f0", "enp8s0f1", "198.51.100.22/24", "198.51.100.23/24")
	addNode("node-e", "192.0.2.14", "ens1f0", "ens1f1", "198.51.100.30/24", "198.51.100.31/24")
	addNode("node-f", "192.0.2.15", "ens1f0", "ens1f1", "198.51.100.32/24", "198.51.100.33/24")

	createReq := dto.DeployRequest{
		Name: "kunlun-suggest-tenant", ModelID: model.ID, Engine: "sglang",
		TargetVendor: "kunlunxin", Image: "example/kunlun:sglang",
		NNodes: 2, NodeUUIDs: []string{"node-a", "node-b"},
		Placement:          &placement.Document{TP: degree(4), PP: degree(1)},
		ContainerOverrides: map[string]any{"env": map[string]any{"BKCL_RDMA_NICS": "ens1f0,ens1f1"}},
	}
	tenantDep, err := svc.Create(t.Context(), Caller{Tenant: store.TenantID(2), Account: 9}, createReq)
	if err != nil {
		t.Fatalf("create tenant deployment: %v", err)
	}
	adminReq := createReq
	adminReq.Name = "kunlun-suggest-admin"
	adminDep, err := svc.Create(t.Context(), Caller{Tenant: store.DefaultTenantID, Account: 1}, adminReq)
	if err != nil {
		t.Fatalf("create admin deployment: %v", err)
	}

	suggestFor := func(tenant store.TenantID, depID uint, listed []dto.UnitInput) *UnitProposal {
		t.Helper()
		s, err := NewUnitSuggestions(UnitSuggestionDeps{
			Read:     st.InTenant(tenant),
			Store:    st,
			Networks: netSvc,
			Trials:   LaunchTrials{Store: st, Networks: netSvc},
			Online:   func(string) bool { return true },
		}).Of(depID)
		if err != nil {
			t.Fatalf("UnitSuggestions.Of: %v", err)
		}
		proposal, err := s.Propose(t.Context(), listed)
		if err != nil {
			t.Fatalf("UnitSuggestion.Propose returned error (expected skip or unit_no_fit): %v", err)
		}
		return proposal
	}

	// 1. With node-a/node-b already listed, node-c/node-d fail rail env validation
	// and are skipped cleanly instead of aborting with 500; node-e/node-f are proposed.
	proposal := suggestFor(store.TenantID(2), tenantDep.ID, []dto.UnitInput{listedUnit("node-a", "node-b")})
	if proposal.Reason != nil || len(proposal.Ranks) != 2 {
		t.Fatalf("proposal = %+v, want 2 compatible ranks", proposal)
	}
	gotUUIDs := map[string]bool{proposal.Ranks[0].Node.UUID: true, proposal.Ranks[1].Node.UUID: true}
	if !gotUUIDs["node-e"] || !gotUUIDs["node-f"] {
		t.Fatalf("proposed nodes = %v, want node-e and node-f", gotUUIDs)
	}

	// 2. When only heterogeneous node-c/node-d remain, non-default tenant receives
	// unit_no_fit with RANK_TRANSPORT_ENV_INVALID and params.available scrubbed.
	onlyHetero := []dto.UnitInput{listedUnit("node-a", "node-b"), listedUnit("node-e", "node-f")}
	tenantNoFit := suggestFor(store.TenantID(2), tenantDep.ID, onlyHetero)
	if tenantNoFit.Reason == nil || tenantNoFit.Reason.Code != "unit_no_fit" {
		t.Fatalf("tenant no-fit reason = %+v, want unit_no_fit", tenantNoFit.Reason)
	}
	firstReason, ok := tenantNoFit.Reason.Params["first_reason"].(*dto.ScheduleReason)
	if !ok || firstReason == nil || firstReason.Code != messages.ErrorRankTransportEnvInvalid {
		t.Fatalf("tenant first_reason = %#v, want %s", tenantNoFit.Reason.Params["first_reason"], messages.ErrorRankTransportEnvInvalid)
	}
	if _, leaked := firstReason.Params["available"]; leaked {
		t.Fatalf("tenant suggest unit_no_fit leaked available param: %+v", firstReason.Params)
	}
	if firstReason.Params["env"] != "BKCL_RDMA_NICS" || firstReason.Params["netdev"] != "ens1f0" {
		t.Fatalf("tenant first_reason params = %+v, want env=BKCL_RDMA_NICS netdev=ens1f0", firstReason.Params)
	}

	// 3. Default tenant keeps params.available for platform operators.
	adminNoFit := suggestFor(store.DefaultTenantID, adminDep.ID, onlyHetero)
	if adminNoFit.Reason == nil || adminNoFit.Reason.Code != "unit_no_fit" {
		t.Fatalf("admin no-fit reason = %+v, want unit_no_fit", adminNoFit.Reason)
	}
	adminFirst, ok := adminNoFit.Reason.Params["first_reason"].(*dto.ScheduleReason)
	if !ok || adminFirst == nil || adminFirst.Code != messages.ErrorRankTransportEnvInvalid {
		t.Fatalf("admin first_reason = %#v, want %s", adminNoFit.Reason.Params["first_reason"], messages.ErrorRankTransportEnvInvalid)
	}
	if got, _ := adminFirst.Params["available"].(string); got != "enp8s0f0, enp8s0f1" {
		t.Fatalf("admin first_reason available = %q, want %q", got, "enp8s0f0, enp8s0f1")
	}
}
