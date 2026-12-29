package api

import (
	"encoding/json"
	"fmt"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/lifecycle"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	auditCases["POST /api/v1/instances/{uuid}/restart"] = instanceCases("/restart", false)
	auditCases["POST /api/v1/instances/{uuid}/sleep"] = instanceCases("/sleep?level=1", false)
	auditCases["POST /api/v1/instances/{uuid}/wake"] = instanceCases("/wake", true)
}

func instanceObject(in *store.Instance) auditCaseObject {
	return auditCaseObject{kind: "instance", id: in.UUID, tenant: in.TenantID}
}

func instanceCases(suffix string, sleeping bool) []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps: func(d *Deps) {
				d.Orders = &lifecycle.Orders{}
				d.Online = func(string) bool { return true }
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "inst-node")
				model := seedAuditModel(t, rig.st, "org/inst-model")
				dep := &store.Deployment{
					TenantID: tenant, OwnerAccountID: ownerID, ModelID: model.ID, NodeID: node.ID,
					Name: "inst-dep", ServedName: "inst-dep", Engine: "vllm", Image: "vllm/vllm-openai:v0.10.0",
					Replicas: 1, Placement: `{"tp":1,"gpus":[0]}`, Sleepable: true, State: store.DeployActive,
				}
				if sleeping {
					dep.DesiredSleep = proto.SleepLevelL1
				}
				dep, err := rig.st.InTenant(tenant).CreateDeploymentWithRequirements(fixtureAudit(), dep, nil)
				if err != nil {
					t.Fatal(err)
				}
				spec := proto.InstanceDesiredState{
					UUID: "inst-1", DesiredState: "running", Sleepable: true,
					GPUIndexes: []int{0},
				}
				state := proto.InstRunning
				if sleeping {
					spec.DesiredSleep = proto.SleepLevelL1
					spec.SleepMode = proto.SleepModeWait
				}
				rawSpec, _ := json.Marshal(spec)
				inst, err := rig.st.CreateInstance(&store.Instance{
					TenantID: tenant, UUID: "inst-1", DeploymentID: dep.ID, NodeID: node.ID,
					State: state, DesiredStateJSON: string(rawSpec), SleepHeld: sleeping,
				})
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/instances/%s%s", inst.UUID, suffix), "", instanceObject(inst)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}
