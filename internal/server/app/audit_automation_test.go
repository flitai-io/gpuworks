package app

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/automation"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/lifecycle"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// TestAutomationActionsRecordSystemAuditEvents verifies that scheduled sleep,
// wake, replica scaling and residency yield actions append audit events under
// actor_kind=system, actor_name=automation in each deployment's tenant
// (ADR 0104 decision 4).
func TestAutomationActionsRecordSystemAuditEvents(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, "audit_automation"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.DB().Create(&store.Tenant{ID: 2, Slug: "second", Name: "Second"}).Error; err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("auto-node", store.HashToken("tok"), "auto-node")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateNodeStatus("auto-node", proto.NodeStatus{
		Sys:  proto.SysInfo{Hostname: "auto-node", GPUVendor: "nvidia", Framework: "cuda", MemTotalKB: 256 << 20, MemAvailKB: 200 << 20},
		GPUs: []proto.GPUInfo{{Index: 0, Name: "H100", Vendor: "nvidia", MemoryTotalBytes: 80 << 30, Healthy: true}},
	}); err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/auto", Revision: "main", Name: "org/auto", WeightBytes: 8 << 30})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.InTenant(2).CreateDeploymentWithRequirements(
		store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
		&store.Deployment{
			OwnerAccountID: 1, ModelID: model.ID, NodeID: node.ID, Name: "auto-dep", ServedName: "auto-dep",
			Engine: "vllm", Image: "vllm/vllm-openai:v0.10.0", Replicas: 1, Placement: `{"tp":1,"gpus":[0]}`,
			Sleepable: true, State: store.DeployActive,
		}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(proto.InstanceDesiredState{UUID: "auto-inst", DesiredState: "running", Sleepable: true, GPUIndexes: []int{0}})
	if _, err := st.CreateInstance(&store.Instance{
		TenantID: 2, UUID: "auto-inst", DeploymentID: dep.ID, NodeID: node.ID,
		State: proto.InstRunning, DesiredStateJSON: string(raw),
	}); err != nil {
		t.Fatal(err)
	}

	orders := &lifecycle.Orders{}
	adapter := &automationAdapter{
		store: st, orders: orders, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now,
		scale: planning.Scaling{Store: st, Resolve: network.New(st, network.StoreCatalog{Store: st}).Resolve}.ScaleScheduled,
	}
	residency := &residencyAdapter{store: st, orders: orders, now: time.Now}

	countEvents := func() int {
		var n int64
		if err := st.DB().Table("audit_events").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return int(n)
	}
	expectLatest := func(what string, prev int) {
		t.Helper()
		type row struct {
			TenantID   uint
			ActorKind  string
			ActorName  string
			Action     string
			ObjectKind string
			ObjectID   string
			ObjectName string
			Result     string
		}
		var rows []row
		if err := st.DB().Table("audit_events").Order("id").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != prev+1 {
			t.Fatalf("%s: events = %d, want %d", what, len(rows), prev+1)
		}
		got := rows[len(rows)-1]
		if got.TenantID != 2 || got.ActorKind != store.AuditActorSystem || got.ActorName != store.AuditSourceAutomation ||
			got.Action != auth.ActionDeploymentsOperate.Name() || got.ObjectKind != "deployment" ||
			got.ObjectID != fmt.Sprint(dep.ID) || got.ObjectName != dep.Name || got.Result != store.AuditResultOK {
			t.Fatalf("%s: got %+v", what, got)
		}
	}

	// 1. Scheduled sleep
	before := countEvents()
	if _, err := adapter.Sleep(dep.ID, proto.SleepLevelL1, true, nil, map[string]any{"trigger": "schedule"}); err != nil {
		t.Fatalf("automation Sleep: %v", err)
	}
	expectLatest("scheduled sleep", before)

	// 2. Scheduled wake
	before = countEvents()
	if _, err := adapter.Wake(dep.ID, true, map[string]any{"trigger": "schedule"}); err != nil {
		t.Fatalf("automation Wake: %v", err)
	}
	expectLatest("scheduled wake", before)

	// 3. Scheduled replicas
	before = countEvents()
	if err := adapter.ScaleReplicas(dep.ID, "", 2); err != nil {
		t.Fatalf("automation ScaleReplicas: %v", err)
	}
	expectLatest("scheduled replicas", before)

	// 4. Residency yield group
	before = countEvents()
	if _, _, err := residency.YieldGroup([]automation.YieldOrder{{
		DeploymentID: dep.ID, Instances: []string{"auto-inst"}, Record: map[string]any{"trigger": "preempt"},
	}}); err != nil {
		t.Fatalf("residency YieldGroup: %v", err)
	}
	expectLatest("residency yield group", before)
}
