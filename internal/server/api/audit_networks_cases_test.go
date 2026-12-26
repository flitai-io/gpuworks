package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	maps.Copy(auditCases, networkAuditCases)
}

func auditJSONID(fields ...string) func(*testing.T, *httptest.ResponseRecorder) string {
	return func(t *testing.T, rec *httptest.ResponseRecorder) string {
		t.Helper()
		var cur any
		if err := json.Unmarshal(rec.Body.Bytes(), &cur); err != nil {
			t.Fatalf("decode response %s: %v", rec.Body, err)
		}
		for _, field := range fields {
			m, ok := cur.(map[string]any)
			if !ok {
				t.Fatalf("expected object at %q in %s", field, rec.Body)
			}
			cur = m[field]
		}
		switch v := cur.(type) {
		case string:
			return v
		case float64:
			return fmt.Sprintf("%.0f", v)
		default:
			t.Fatalf("unexpected id %T (%v) at %v in %s", cur, cur, fields, rec.Body)
			return ""
		}
	}
}

func seedAuditNetwork(t *testing.T, st *store.Store, name, typ string, roles []string) *store.Network {
	t.Helper()
	n, err := st.CreateNetwork(&store.Network{
		Name: name, Type: typ, Roles: store.EncodeStringList(roles),
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func seedAuditNetworkNode(t *testing.T, st *store.Store, name, ip string, rdmaPorts ...proto.RDMAPort) *store.Node {
	t.Helper()
	node, err := st.RegisterNode(name, store.HashToken(name+"-tok"), name)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNodeState(node.UUID, store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	inv := &proto.NetInventory{
		Management: &proto.ManagementAddress{Interface: "eth0", IP: ip},
		Interfaces: []proto.NetInterface{
			{Name: "eth0", State: "up", Addrs: []string{ip + "/24"}},
			{Name: "eth1", State: "up", Addrs: []string{ip + "/24"}},
		},
		RDMAPorts: rdmaPorts,
	}
	if err := st.UpdateNodeStatus(node.UUID, proto.NodeStatus{Network: inv}); err != nil {
		t.Fatal(err)
	}
	return node
}

func networkObject(n *store.Network) auditCaseObject {
	return auditCaseObject{kind: "network", id: fmt.Sprint(n.ID), name: n.Name}
}

var networkAuditCases = map[string][]auditCase{
	"POST /api/v1/networks": {{
		objectID: auditJSONID("id"),
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			body := fmt.Sprintf(`{"name":"storage-eth","description":%q,"type":"host_ethernet","roles":["storage_sync"],"cidr":"10.20.0.0/16"}`, auditSentinel)
			return "/api/v1/networks", body, auditCaseObject{kind: "network", name: "storage-eth"}
		},
	}},
	"PUT /api/v1/networks/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-old", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			body := fmt.Sprintf(`{"name":"net-new","description":%q,"type":"host_ethernet","roles":["storage_sync"]}`, auditSentinel)
			return fmt.Sprintf("/api/v1/networks/%d", n.ID), body, auditCaseObject{kind: "network", id: fmt.Sprint(n.ID), name: "net-new"}
		},
	}},
	"DELETE /api/v1/networks/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-del", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			return fmt.Sprintf("/api/v1/networks/%d", n.ID), "", networkObject(n)
		},
	}},
	"POST /api/v1/networks/{id}/attachments": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-att", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			node := seedAuditNetworkNode(t, rig.st, "net-node-1", "10.20.0.1")
			return fmt.Sprintf("/api/v1/networks/%d/attachments", n.ID), fmt.Sprintf(`{"node_uuid":%q}`, node.UUID), networkObject(n)
		},
	}},
	"POST /api/v1/networks/{id}/attachments/batch": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-batch", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			node := seedAuditNetworkNode(t, rig.st, "net-batch-1", "10.20.0.2")
			return fmt.Sprintf("/api/v1/networks/%d/attachments/batch", n.ID), fmt.Sprintf(`{"node_uuids":[%q]}`, node.UUID), networkObject(n)
		},
	}},
	"DELETE /api/v1/networks/{id}/attachments/{attachmentID}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-detach", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			att, err := rig.st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: n.ID, LabelKey: "rack", LabelValue: "a"})
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/networks/%d/attachments/%d", n.ID, att.ID), "", networkObject(n)
		},
	}},
	"PUT /api/v1/networks/{id}/attachments/{attachmentID}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-ovr", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			node := seedAuditNetworkNode(t, rig.st, "net-ovr-1", "10.20.0.3")
			att, err := rig.st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: n.ID, NodeID: node.ID})
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/networks/%d/attachments/%d", n.ID, att.ID), `{"interface":"eth1","ip":"10.20.0.3"}`, networkObject(n)
		},
	}},
	"PUT /api/v1/networks/{id}/attachments/{attachmentID}/label": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-lbl", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			att, err := rig.st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: n.ID, LabelKey: "rack", LabelValue: "a"})
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/networks/%d/attachments/%d/label", n.ID, att.ID), `{"label_key":"rack","label_value":"b"}`, networkObject(n)
		},
	}},
	"POST /api/v1/networks/{id}/hcas": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-rdma", netplan.TypeHostRDMA, []string{netplan.RoleCompute})
			node := seedAuditNetworkNode(t, rig.st, "net-rdma-1", "10.30.0.1",
				proto.RDMAPort{Device: "mlx5_0", Port: 1, State: "active", LinkLayer: "InfiniBand", NetDev: "eth0"},
				proto.RDMAPort{Device: "mlx5_1", Port: 1, State: "active", LinkLayer: "InfiniBand", NetDev: "eth1"},
			)
			if _, err := rig.st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: n.ID, NodeID: node.ID}); err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/networks/%d/hcas", n.ID), fmt.Sprintf(`{"op":"remove","hca":"mlx5_1:1","node_uuid":%q}`, node.UUID), networkObject(n)
		},
	}},
	"POST /api/v1/networks/{id}/tests": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := seedAuditNetwork(t, rig.st, "net-test", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
			n1 := seedAuditNetworkNode(t, rig.st, "net-t1", "10.40.0.1")
			n2 := seedAuditNetworkNode(t, rig.st, "net-t2", "10.40.0.2")
			for _, node := range []*store.Node{n1, n2} {
				if _, err := rig.st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: n.ID, NodeID: node.ID}); err != nil {
					t.Fatal(err)
				}
			}
			return fmt.Sprintf("/api/v1/networks/%d/tests", n.ID), `{"scope":"all","kind":"tcp","pattern":"mesh","bandwidth":false}`, networkObject(n)
		},
	}},
}

// Unchanged network edits, batch attachments (all-already, partial refusal,
// all-refused), no-op HCA edits, and management-network test starts follow
// ADR 0104 semantics cleanly.
func TestNetworkAuditUnchangedBatchAndManagementTest(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st, func(d *Deps) {
		d.Networks = network.New(d.Store, network.StoreCatalog{Store: d.Store})
	})

	net := seedAuditNetwork(t, st, "eth-a", netplan.TypeHostEthernet, []string{netplan.RoleStorageSync})
	n1 := seedAuditNetworkNode(t, st, "n1", "10.50.0.1")
	n2 := seedAuditNetworkNode(t, st, "n2", "10.50.0.2")
	attNode, err := st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: net.ID, NodeID: n1.ID, Interface: "eth1", IP: "10.50.0.1", HCAs: "[]"})
	if err != nil {
		t.Fatal(err)
	}
	attLbl, err := st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: net.ID, LabelKey: "rack", LabelValue: "a"})
	if err != nil {
		t.Fatal(err)
	}

	// Unchanged PUT network -> 0 events, 0 unreported.
	if rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/networks/%d", net.ID), `{"name":"eth-a","type":"host_ethernet","roles":["storage_sync"]}`); rec.Code != http.StatusOK {
		t.Fatalf("unchanged network = %d %s", rec.Code, rec.Body)
	}
	// Unchanged PUT overrides -> 0 events.
	if rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/networks/%d/attachments/%d", net.ID, attNode.ID), `{"interface":"eth1","ip":"10.50.0.1"}`); rec.Code != http.StatusOK {
		t.Fatalf("unchanged overrides = %d %s", rec.Code, rec.Body)
	}
	// Unchanged PUT label -> 0 events.
	if rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/networks/%d/attachments/%d/label", net.ID, attLbl.ID), `{"label_key":"rack","label_value":"a"}`); rec.Code != http.StatusOK {
		t.Fatalf("unchanged label = %d %s", rec.Code, rec.Body)
	}
	// Batch attach where every node is already attached -> 0 events.
	if rec := rig.do(rig.session, http.MethodPost, fmt.Sprintf("/api/v1/networks/%d/attachments/batch", net.ID), fmt.Sprintf(`{"node_uuids":[%q]}`, n1.UUID)); rec.Code != http.StatusOK {
		t.Fatalf("already attached batch = %d %s", rec.Code, rec.Body)
	}
	// No-op HCA add (port already in use) -> 0 events.
	rdma := seedAuditNetwork(t, st, "rdma-a", netplan.TypeHostRDMA, []string{netplan.RoleCompute})
	rn := seedAuditNetworkNode(t, st, "rn1", "10.51.0.1", proto.RDMAPort{Device: "mlx5_0", Port: 1, State: "active", LinkLayer: "InfiniBand", NetDev: "eth0"})
	if _, err := st.CreateNetworkAttachment(&store.NetworkAttachment{NetworkID: rdma.ID, NodeID: rn.ID}); err != nil {
		t.Fatal(err)
	}
	if rec := rig.do(rig.session, http.MethodPost, fmt.Sprintf("/api/v1/networks/%d/hcas", rdma.ID), fmt.Sprintf(`{"op":"add","hca":"mlx5_0:1","node_uuid":%q}`, rn.UUID)); rec.Code != http.StatusOK {
		t.Fatalf("noop hca add = %d %s", rec.Code, rec.Body)
	}
	if got := memory.Events(); len(got) != 0 {
		t.Fatalf("unchanged calls left %d events: %+v", len(got), got)
	}
	if got := unreported(st); got != 0 {
		t.Fatalf("unreported = %d, want 0", got)
	}

	// Partial batch attach: n2 attaches (ok), missing fails (refused), n1 is already (no event).
	if rec := rig.do(rig.session, http.MethodPost, fmt.Sprintf("/api/v1/networks/%d/attachments/batch", net.ID),
		fmt.Sprintf(`{"node_uuids":[%q,%q,"missing-%s"]}`, n1.UUID, n2.UUID, auditSentinel)); rec.Code != http.StatusOK {
		t.Fatalf("partial batch = %d %s", rec.Code, rec.Body)
	}
	// All-refused batch attach -> only refused event, 0 unreported.
	if rec := rig.do(rig.session, http.MethodPost, fmt.Sprintf("/api/v1/networks/%d/attachments/batch", net.ID),
		`{"node_uuids":["missing-only"]}`); rec.Code != http.StatusOK {
		t.Fatalf("all-refused batch = %d %s", rec.Code, rec.Body)
	}
	// Management network (id 0) test start -> ok event on network 0 "management".
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/networks/0/tests", `{"scope":"all","kind":"tcp","pattern":"mesh","bandwidth":false}`); rec.Code != http.StatusAccepted {
		t.Fatalf("management test = %d %s", rec.Code, rec.Body)
	}

	got := recorded(t, st, memory)
	if len(got) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(got), got)
	}
	if got[0].Result != auditlog.ResultOK || got[0].ObjectKind != "network" || got[0].ObjectID != fmt.Sprint(net.ID) {
		t.Errorf("event 0 = %+v", got[0])
	}
	if got[1].Result != auditlog.ResultRefused || got[1].Code != ErrorNetworkAttachmentTargetInvalid || got[1].ObjectID != fmt.Sprint(net.ID) {
		t.Errorf("event 1 = %+v", got[1])
	}
	if got[2].Result != auditlog.ResultRefused || got[2].Code != ErrorNetworkAttachmentTargetInvalid {
		t.Errorf("event 2 = %+v", got[2])
	}
	if got[3].Result != auditlog.ResultOK || got[3].ObjectKind != "network" || got[3].ObjectID != "0" || got[3].ObjectName != netplan.ManagementName {
		t.Errorf("event 3 = %+v", got[3])
	}
	if got := unreported(st); got != 0 {
		t.Errorf("unreported = %d, want 0", got)
	}
}
