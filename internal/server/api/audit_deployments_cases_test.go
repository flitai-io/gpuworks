package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/lifecycle"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	auditCases["POST /api/v1/deployments"] = deploymentCreateCases()
	auditCases["POST /api/v1/deployments/preflight"] = []auditCase{deploymentPreflightCase()}
	auditCases["DELETE /api/v1/deployments/{id}"] = deploymentDeleteCases()
	auditCases["PUT /api/v1/deployments/{id}"] = deploymentEditCases()
	auditCases["POST /api/v1/deployments/{id}/catalog-template"] = deploymentCatalogTemplateCases()
	auditCases["POST /api/v1/deployments/{id}/clone"] = deploymentCloneCases()
	auditCases["PUT /api/v1/deployments/{id}/dgpu"] = deploymentDGPUCases()
	auditCases["PUT /api/v1/deployments/{id}/health-check"] = deploymentSimpleSettingCases("/health-check", `{"enabled":false,"threshold_sec":30}`)
	auditCases["POST /api/v1/deployments/{id}/image-sources/refresh"] = deploymentImageSourcesRefreshCases()
	auditCases["PUT /api/v1/deployments/{id}/node-replacement"] = deploymentSimpleSettingCases("/node-replacement", `{"after_sec":300}`)
	auditCases["PUT /api/v1/deployments/{id}/pd"] = deploymentPDCases()
	auditCases["PUT /api/v1/deployments/{id}/pd/scale"] = deploymentPDScaleCases()
	auditCases["PUT /api/v1/deployments/{id}/placement-mode"] = deploymentPlacementModeCases()
	auditCases["PUT /api/v1/deployments/{id}/replicas"] = deploymentSimpleSettingCases("/replicas", `{"replicas":2}`)
	auditCases["PUT /api/v1/deployments/{id}/requirements"] = deploymentRequirementsCases()
	auditCases["POST /api/v1/deployments/{id}/restart"] = deploymentSimpleSettingCases("/restart", `{"strategy":"all"}`)
	auditCases["PUT /api/v1/deployments/{id}/routing"] = deploymentSimpleSettingCases("/routing", `{"routing_policy":"failover"}`)
	auditCases["POST /api/v1/deployments/{id}/schedule"] = deploymentScheduleCreateCases()
	auditCases["PUT /api/v1/deployments/{id}/schedule/{sid}"] = deploymentScheduleUpdateCases()
	auditCases["DELETE /api/v1/deployments/{id}/schedule/{sid}"] = deploymentScheduleDeleteCases()
	auditCases["POST /api/v1/deployments/{id}/sleep"] = deploymentSleepCases()
	auditCases["POST /api/v1/deployments/{id}/start"] = deploymentStartCases()
	auditCases["POST /api/v1/deployments/{id}/stop"] = deploymentSimpleSettingCases("/stop", "")
	auditCases["PUT /api/v1/deployments/{id}/tokenize"] = deploymentSimpleSettingCases("/tokenize", `{"enabled":false}`)
	auditCases["POST /api/v1/deployments/{id}/units/retry"] = deploymentUnitRetryCases()
	auditCases["POST /api/v1/deployments/{id}/wake"] = deploymentWakeCases()
	auditCases["POST /api/v1/deployments/{id}/wake-on-request"] = deploymentWakeOnRequestCases()
	auditCases["DELETE /api/v1/deployments/{id}/wake-waiting"] = deploymentWakeWaitingDeleteCases()
	auditCases["PUT /api/v1/deployments/{id}/yield-policy"] = deploymentSimpleSettingCases("/yield-policy", `{"policy":"idle","idle_sec":60}`)
}

func auditTenantActor(t *testing.T, rig *tokenRig, secondTenant bool) (store.TenantID, uint) {
	t.Helper()
	if !secondTenant {
		return store.DefaultTenantID, 1
	}
	u := signInAccount(t, rig.st, "second", "ann")
	boss := tenantAdministrator(t, rig, u)
	return boss.TenantID, boss.ID
}

func seedAuditNode(t *testing.T, st *store.Store, uuid string) *store.Node {
	t.Helper()
	n, err := st.RegisterNode(uuid, store.HashToken("tok-"+uuid), uuid)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateNodeStatus(uuid, proto.NodeStatus{
		Sys: proto.SysInfo{Hostname: uuid, CPUCores: 64, GPUVendor: "nvidia", Framework: "cuda", GPUDriver: "570.00", NvidiaDriver: "570.00", MemTotalKB: 256 << 20, MemAvailKB: 200 << 20},
		GPUs: []proto.GPUInfo{{
			Index: 0, Name: "NVIDIA H100", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
			MemoryTotalBytes: 80 << 30, Healthy: true,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func seedAuditModel(t *testing.T, st *store.Store, sourceID string) *store.Model {
	t.Helper()
	m, err := st.UpsertModel(&store.Model{
		Source: "huggingface", SourceID: sourceID, Revision: "main", Name: sourceID,
		WeightBytes: 8 << 30,
		Meta:        `{"model_type":"qwen3","num_hidden_layers":2,"hidden_size":256,"num_attention_heads":8,"num_key_value_heads":8,"max_position_embeddings":2048}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetModelInferenceConfig(m.ID, `["chat"]`, `["text"]`); err != nil {
		t.Fatal(err)
	}
	return m
}

func seedAuditDeployment(t *testing.T, st *store.Store, tenant store.TenantID, ownerID uint, node *store.Node, model *store.Model, mutate func(*store.Deployment)) *store.Deployment {
	t.Helper()
	dep := &store.Deployment{
		TenantID: tenant, OwnerAccountID: ownerID, ModelID: model.ID, NodeID: node.ID,
		Name: "demo-dep", ServedName: "demo-dep", Engine: "vllm", Image: "vllm/vllm-openai:v0.10.0",
		Replicas: 1, Placement: `{"tp":1,"gpus":[0]}`, Sleepable: true, State: store.DeployActive,
	}
	if mutate != nil {
		mutate(dep)
	}
	created, err := st.InTenant(tenant).CreateDeploymentWithRequirements(fixtureAudit(), dep, nil)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func deploymentObject(dep *store.Deployment) auditCaseObject {
	return auditCaseObject{kind: "deployment", id: fmt.Sprint(dep.ID), name: dep.Name, tenant: dep.TenantID}
}

func deploymentCreateCases() []auditCase {
	direct := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "create-node")
				model := seedAuditModel(t, rig.st, "org/create-model")
				body := fmt.Sprintf(`{"name":"web-dep","served_name":"web-dep","model_id":%d,"node_uuid":%q,"engine":"vllm","image":"vllm/vllm-openai:v0.10.0","placement":{"tp":1,"gpus":[0]}}`, model.ID, node.UUID)
				return "/api/v1/deployments", body, auditCaseObject{kind: "deployment", name: "web-dep", tenant: tenant}
			},
			objectID: jsonFieldID("id"),
		}
	}
	fromTemplate := func(label string, tenantID store.TenantID, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "tmpl-node")
				fixture := deploymentFlatFixture()
				if err := rig.st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
					t.Fatal(err)
				}
				tmpl, err := rig.st.InferenceModelByModelID(fixture.ModelID)
				if err != nil {
					t.Fatal(err)
				}
				body := fmt.Sprintf(`{"name":"tmpl-dep","served_name":"tmpl-dep","template_id":%d,"template_spec_source":"upstream","template_spec_name":"fp8-balanced","node_uuid":%q,"placement":{"tp":1,"gpus":[0]}}`, tmpl.ID, node.UUID)
				return "/api/v1/deployments", body, auditCaseObject{kind: "deployment", name: "tmpl-dep", tenant: tenant}
			},
			objectID: jsonFieldID("id"),
			also:     []auditCaseObject{{kind: "model", name: "Acme/Deploy-FP8", tenant: tenantID}},
			alsoIDs: func(t *testing.T, st *store.Store, rec *httptest.ResponseRecorder) []string {
				var body struct {
					ModelID uint `json:"model_id"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				return []string{fmt.Sprint(body.ModelID)}
			},
		}
	}
	return []auditCase{
		direct("default tenant", false),
		direct("second tenant", true),
		fromTemplate("from template registering model (default tenant)", store.DefaultTenantID, false),
		fromTemplate("from template registering model (second tenant)", 2, true),
	}
}

func deploymentPreflightCase() auditCase {
	return auditCase{
		storage:     "default tenant",
		afterEffect: true,
		deps: func(d *Deps) {
			d.Online = func(string) bool { return true }
			d.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
				switch method {
				case proto.RPCNetBenchStart:
					return json.RawMessage(`{"port":29500}`), nil
				case proto.RPCNetProbe:
					return json.RawMessage(`{"reachable":true,"rtt_ms_p50":0.5,"rtt_ms_p99":1.0}`), nil
				default:
					return json.RawMessage(`{}`), nil
				}
			}
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			seedAuditNode(t, rig.st, "pf-a")
			seedAuditNode(t, rig.st, "pf-b")
			for _, pair := range [][2]string{{"pf-a", "10.0.0.1"}, {"pf-b", "10.0.0.2"}} {
				if err := rig.st.UpdateNodeStatus(pair[0], proto.NodeStatus{
					Sys:     proto.SysInfo{Hostname: pair[0], GPUVendor: "nvidia", Framework: "cuda"},
					GPUs:    []proto.GPUInfo{{Index: 0, Name: "H100", Vendor: "nvidia", MemoryTotalBytes: 80 << 30, Healthy: true}},
					Network: testManagement(pair[1]),
				}); err != nil {
					t.Fatal(err)
				}
			}
			return "/api/v1/deployments/preflight", `{"node_uuids":["pf-a","pf-b"],"port":29500}`, auditCaseObject{}
		},
	}
}

func deploymentDeleteCases() []auditCase {
	one := func(label string, secondTenant, force bool) auditCase {
		return auditCase{
			storage: label,
			deps: func(d *Deps) {
				d.NodeSync = nodeSyncCallbacks{full: func(string) error { return nil }}
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "del-node"), seedAuditModel(t, rig.st, "org/del-model"), nil)
				path := fmt.Sprintf("/api/v1/deployments/%d", dep.ID)
				if force {
					path += "?force=true"
				}
				return path, "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{
		one("default tenant", false, false),
		one("second tenant", true, false),
		one("force delete", false, true),
	}
}

func deploymentEditCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "edit-node"), seedAuditModel(t, rig.st, "org/edit-model"), nil)
				rec := rig.do(rig.session, http.MethodGet, fmt.Sprintf("/api/v1/deployments/%d/draft", dep.ID), "")
				if rec.Code != http.StatusOK {
					t.Fatalf("draft = %d %s", rec.Code, rec.Body)
				}
				var draft dto.DeploymentDraft
				if err := json.Unmarshal(rec.Body.Bytes(), &draft); err != nil {
					t.Fatal(err)
				}
				draft.Deployment.Name = "renamed-dep"
				raw, err := json.Marshal(dto.DeploymentEditRequest{
					BaseRevision: draft.Revision, Deployment: draft.Deployment, Apply: string(store.EditApplyNone),
				})
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d", dep.ID), string(raw), auditCaseObject{kind: "deployment", id: fmt.Sprint(dep.ID), name: "renamed-dep", tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

type stubCatalogTemplates struct{}

func (stubCatalogTemplates) Export(context.Context, uint, []string, bool, bool) (dto.CatalogTemplateExport, error) {
	return dto.CatalogTemplateExport{YAML: "model_id: acme/demo\n"}, nil
}

func deploymentCatalogTemplateCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage:     label,
			afterEffect: true,
			deps:        func(d *Deps) { d.CatalogTemplates = stubCatalogTemplates{} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "cat-node"), seedAuditModel(t, rig.st, "org/cat-model"), nil)
				return fmt.Sprintf("/api/v1/deployments/%d/catalog-template", dep.ID), `{}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentCloneCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "clone-node"), seedAuditModel(t, rig.st, "org/clone-model"), nil)
				return fmt.Sprintf("/api/v1/deployments/%d/clone", dep.ID), `{"name":"cloned-dep"}`, auditCaseObject{kind: "deployment", name: "cloned-dep", tenant: tenant}
			},
			objectID: jsonFieldID("id"),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentDGPUCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "dgpu-node")
				gpuIdx := 0
				if err := rig.st.UpdateNodeStatus(node.UUID, proto.NodeStatus{
					Sys: proto.SysInfo{
						Hostname: node.UUID, Arch: "amd64", GPUVendor: "nvidia", Framework: "cuda",
						GPUDriver: "570.00", NvidiaDriver: "570.00", RuntimeDriver: "docker",
						MemTotalKB: 256 << 20, MemAvailKB: 200 << 20,
						PartitionSafetyProtocol: 1,
						PartitionAssets:         []proto.AssetReport{{Backend: accelerator.BackendNVIDIALogical, Root: "/assets", Files: []string{"libvgpu.so", "libvruntime.so"}}},
						PartitionProbes:         []proto.PartitionProbeResult{{Backend: accelerator.BackendNVIDIALogical, GPUIndex: &gpuIdx, Status: proto.PartitionProbePassed}},
					},
					GPUs: []proto.GPUInfo{{
						Index: 0, Name: "NVIDIA H100", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
						MemoryTotalBytes: 80 << 30, Healthy: true,
					}},
				}); err != nil {
					t.Fatal(err)
				}
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, node, seedAuditModel(t, rig.st, "org/dgpu-model"), func(d *store.Deployment) {
					d.VRAMLimitBytes = 20 << 30
					d.PartitionBackend = accelerator.BackendNVIDIALogical
				})
				return fmt.Sprintf("/api/v1/deployments/%d/dgpu", dep.ID), `{"vram_limit_gib":24}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentImageSourcesRefreshCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				fixture := deploymentFlatFixture()
				fixture.Specs[0].ImageSources = `["docker.io/vllm/vllm-openai:latest","quay.io/vllm/vllm-openai:latest"]`
				if err := rig.st.ReconcileInferenceCatalog([]store.InferenceModel{fixture}); err != nil {
					t.Fatal(err)
				}
				tmpl, err := rig.st.InferenceModelByModelID(fixture.ModelID)
				if err != nil {
					t.Fatal(err)
				}
				snap, err := (deploy.CatalogSelection{
					TemplateID: tmpl.ID, SpecSource: "upstream", SpecName: "fp8-balanced",
					Image: "vllm/vllm-openai:latest", ImageSources: []string{"docker.io/vllm/vllm-openai:latest"},
				}).Encode()
				if err != nil {
					t.Fatal(err)
				}
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "img-node"), seedAuditModel(t, rig.st, "org/img-model"), func(d *store.Deployment) {
					d.TemplateID, d.TemplateSpecSource, d.TemplateSpecName = tmpl.ID, "upstream", "fp8-balanced"
					d.Image = "vllm/vllm-openai:latest"
					d.CatalogSelectionSnapshot = string(snap)
				})
				return fmt.Sprintf("/api/v1/deployments/%d/image-sources/refresh", dep.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentPDCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				na := seedAuditNode(t, rig.st, "pd-a")
				nb := seedAuditNode(t, rig.st, "pd-b")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, na, seedAuditModel(t, rig.st, "org/pd-model"), func(d *store.Deployment) {
					d.NodeIDs = fmt.Sprintf("[%d,%d]", na.ID, nb.ID)
					d.Placement = `{"pd":{"mode":"vllm-nixl","roles":{"prefill":{"tp":1,"units":[{"node_uuid":"pd-a"}]},"decode":{"tp":1,"units":[{"node_uuid":"pd-b"}]}}}}`
				})
				return fmt.Sprintf("/api/v1/deployments/%d/pd", dep.ID), `{"fallback":"decode"}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentPDScaleCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				na := seedAuditNode(t, rig.st, "pds-a")
				nb := seedAuditNode(t, rig.st, "pds-b")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, na, seedAuditModel(t, rig.st, "org/pd-scale-model"), func(d *store.Deployment) {
					d.NodeIDs = fmt.Sprintf("[%d,%d]", na.ID, nb.ID)
					d.Placement = `{"pd":{"mode":"vllm-nixl-ucx","roles":{"prefill":{"tp":1,"units":[{"node_uuid":"pds-a"}]},"decode":{"tp":1,"units":[{"node_uuid":"pds-b"}]}}}}`
				})
				return fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID), `{"roles":{"prefill":{"from":1,"to":0}}}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentPlacementModeCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				na := seedAuditNode(t, rig.st, "pm-a")
				nb := seedAuditNode(t, rig.st, "pm-b")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, na, seedAuditModel(t, rig.st, "org/pm-model"), func(d *store.Deployment) {
					d.NNodes = 2
					d.NodeIDs = fmt.Sprintf("[%d,%d]", na.ID, nb.ID)
					d.Placement = `{"tp":1,"pp":2,"units":[{"node_uuid":"pm-a","followers":[{"node_uuid":"pm-b"}]}]}`
				})
				return fmt.Sprintf("/api/v1/deployments/%d/placement-mode", dep.ID), `{"mode":"auto"}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentRequirementsCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "req-node"), seedAuditModel(t, rig.st, "org/req-model"), nil)
				return fmt.Sprintf("/api/v1/deployments/%d/requirements", dep.ID), `{"placement_strategy":"binpack"}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentSimpleSettingCases(suffix, body string) []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "set-node"), seedAuditModel(t, rig.st, "org/set-model"), nil)
				return fmt.Sprintf("/api/v1/deployments/%d%s", dep.ID, suffix), body, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentScheduleCreateCases() []auditCase {
	return deploymentSimpleSettingCases("/schedule", `{"action":"replicas","weekdays":[1],"time":"08:00","timezone":"UTC","replicas":2}`)
}

func deploymentScheduleUpdateCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "sc-node"), seedAuditModel(t, rig.st, "org/sc-model"), nil)
				sc := &store.LifecycleSchedule{DeploymentID: dep.ID, Action: store.ScheduleActionReplicas, Weekdays: 2, Minute: 480, Timezone: "UTC", Replicas: 2, Enabled: true}
				if err := rig.st.CreateLifecycleSchedule(fixtureAudit(), sc); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d/schedule/%d", dep.ID, sc.ID), `{"action":"replicas","weekdays":[2],"time":"09:00","timezone":"UTC","replicas":3}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentScheduleDeleteCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "scd-node"), seedAuditModel(t, rig.st, "org/scd-model"), nil)
				sc := &store.LifecycleSchedule{DeploymentID: dep.ID, Action: store.ScheduleActionReplicas, Weekdays: 2, Minute: 480, Timezone: "UTC", Replicas: 2, Enabled: true}
				if err := rig.st.CreateLifecycleSchedule(fixtureAudit(), sc); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d/schedule/%d", dep.ID, sc.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentSleepCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Orders = &lifecycle.Orders{} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "slp-node"), seedAuditModel(t, rig.st, "org/slp-model"), nil)
				return fmt.Sprintf("/api/v1/deployments/%d/sleep?level=1", dep.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentStartCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, seedAuditNode(t, rig.st, "st-node"), seedAuditModel(t, rig.st, "org/st-model"), func(d *store.Deployment) {
					d.State = store.DeployStopped
				})
				return fmt.Sprintf("/api/v1/deployments/%d/start", dep.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentUnitRetryCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "retry-node")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, node, seedAuditModel(t, rig.st, "org/retry-model"), nil)
				raw, _ := json.Marshal(proto.InstanceDesiredState{UUID: "failed-1", DesiredState: "running", GPUIndexes: []int{0}})
				if _, err := rig.st.CreateInstance(&store.Instance{
					TenantID: tenant, UUID: "failed-1", DeploymentID: dep.ID, NodeID: node.ID,
					State: proto.InstFailed, DesiredStateJSON: string(raw),
				}); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d/units/retry", dep.ID), `{"role":"","index":0}`, deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentWakeCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Orders = &lifecycle.Orders{}; d.Online = func(string) bool { return true } },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "wk-node")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, node, seedAuditModel(t, rig.st, "org/wk-model"), func(d *store.Deployment) {
					d.DesiredSleep = proto.SleepLevelL1
				})
				raw, _ := json.Marshal(proto.InstanceDesiredState{UUID: "slp-1", DesiredState: "running", Sleepable: true, DesiredSleep: proto.SleepLevelL1, GPUIndexes: []int{0}})
				if _, err := rig.st.CreateInstance(&store.Instance{
					TenantID: tenant, UUID: "slp-1", DeploymentID: dep.ID, NodeID: node.ID,
					State: proto.InstRunning, DesiredStateJSON: string(raw), SleepHeld: true,
				}); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d/wake", dep.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentWakeOnRequestCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Orders = &lifecycle.Orders{} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "wor-node")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, node, seedAuditModel(t, rig.st, "org/wor-model"), func(d *store.Deployment) {
					d.DesiredSleep = proto.SleepLevelL1
				})
				raw, _ := json.Marshal(proto.InstanceDesiredState{UUID: "held-1", DesiredState: "running", Sleepable: true, DesiredSleep: proto.SleepLevelL1, GPUIndexes: []int{0}})
				if _, err := rig.st.CreateInstance(&store.Instance{
					TenantID: tenant, UUID: "held-1", DeploymentID: dep.ID, NodeID: node.ID,
					State: proto.InstRunning, DesiredStateJSON: string(raw), SleepHeld: true,
				}); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d/wake-on-request", dep.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func deploymentWakeWaitingDeleteCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Orders = &lifecycle.Orders{} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				node := seedAuditNode(t, rig.st, "ww-node")
				dep := seedAuditDeployment(t, rig.st, tenant, ownerID, node, seedAuditModel(t, rig.st, "org/ww-model"), nil)
				now := time.Now().UTC()
				raw, _ := json.Marshal(proto.InstanceDesiredState{UUID: "wait-1", DesiredState: "running", Sleepable: true, DesiredSleep: proto.SleepLevelL1, GPUIndexes: []int{0}})
				if _, err := rig.st.CreateInstance(&store.Instance{
					TenantID: tenant, UUID: "wait-1", DeploymentID: dep.ID, NodeID: node.ID,
					State: proto.InstRunning, DesiredStateJSON: string(raw), WakeWaitingSince: &now,
				}); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/deployments/%d/wake-waiting", dep.ID), "", deploymentObject(dep)
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

// TestDeploymentDryRunAndNoOpLeaveNoAuditEvent verifies that dry_run=1 and
// unchanged edit/delete/start/dgpu/cancel requests leave zero audit events and
// zero unreported counts (ADR 0104 decision 3 & rev 5).
func TestDeploymentDryRunAndNoOpLeaveNoAuditEvent(t *testing.T) {
	run := newAuditCaseRun(t, "POST /api/v1/deployments", auditCase{
		deps: func(d *Deps) { d.Online = func(string) bool { return true } },
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node := seedAuditNode(t, rig.st, "noop-node")
			model := seedAuditModel(t, rig.st, "org/noop-model")
			body := fmt.Sprintf(`{"name":"noop-dep","served_name":"noop-dep","model_id":%d,"node_uuid":%q,"engine":"vllm","image":"vllm/vllm-openai:v0.10.0","placement":{"tp":1,"gpus":[0]}}`, model.ID, node.UUID)
			return "/api/v1/deployments", body, auditCaseObject{kind: "deployment", name: "noop-dep", tenant: store.DefaultTenantID}
		},
	})
	st, rig := run.st, run.rig
	createRec := run.send()
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", createRec.Code, createRec.Body)
	}
	depID := jsonFieldID("id")(t, createRec)
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/deployments/"+depID+"/draft", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("draft = %d %s", rec.Code, rec.Body)
	}
	var draft dto.DeploymentDraft
	if err := json.Unmarshal(rec.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	// dry_run=1 with a change writes nothing and leaves no event.
	dryDraft := draft
	dryDraft.Deployment.Name = "preview-only"
	dryBody, _ := json.Marshal(dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: dryDraft.Deployment})
	before, missed := len(auditRows(t, st)), unreported(st)
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/deployments/"+depID+"?dry_run=1", string(dryBody)); rec.Code != http.StatusOK {
		t.Fatalf("dry_run = %d %s", rec.Code, rec.Body)
	}
	if len(auditRows(t, st)) != before || unreported(st) != missed {
		t.Fatalf("dry_run left events=%d unreported=%d", len(auditRows(t, st))-before, unreported(st)-missed)
	}
	// No-op edit writes nothing and leaves no event.
	noopBody, _ := json.Marshal(dto.DeploymentEditRequest{BaseRevision: draft.Revision, Deployment: draft.Deployment, Apply: string(store.EditApplyNone)})
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/deployments/"+depID, string(noopBody)); rec.Code != http.StatusOK {
		t.Fatalf("noop edit = %d %s", rec.Code, rec.Body)
	}
	if len(auditRows(t, st)) != before || unreported(st) != missed {
		t.Fatalf("noop edit left events=%d unreported=%d body=%s", len(auditRows(t, st))-before, unreported(st)-missed, rec.Body.String())
	}
	// Starting an already-active deployment writes nothing and leaves no event.
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/deployments/"+depID+"/start", ""); rec.Code != http.StatusOK {
		t.Fatalf("noop start = %d %s", rec.Code, rec.Body)
	}
	if len(auditRows(t, st)) != before || unreported(st) != missed {
		t.Fatalf("noop start left events=%d unreported=%d", len(auditRows(t, st))-before, unreported(st)-missed)
	}
}
