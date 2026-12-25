package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	auditCases["POST /api/v1/benchmarks"] = benchmarkCreateCases()
	auditCases["DELETE /api/v1/benchmarks/{id}"] = benchmarkDeleteCases()
	auditCases["POST /api/v1/benchmarks/{id}/cancel"] = benchmarkCancelCases()
	auditCases["POST /api/v1/benchmarks/datasets/import"] = benchmarkDatasetImportCases()
	auditCases["POST /api/v1/benchmarks/models"] = benchmarkModelsCases()
	auditCases["POST /api/v1/benchmarks/probe"] = benchmarkProbeCases()
	auditCases["POST /api/v1/benchmarks/tokenizers/import"] = benchmarkTokenizerImportCases()
}

func benchmarkModelsServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"demo-model"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func benchmarkCreateCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			depsT: func(t *testing.T, d *Deps) {
				box, err := auth.NewSecretbox("audit-bench-test")
				if err != nil {
					t.Fatal(err)
				}
				d.AISecretbox = box
				d.Outside = OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}}
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				srv := benchmarkModelsServer(t)
				body := fmt.Sprintf(`{"name":"bench-run","target_kind":"external","base_url":%q,"api_key":%q,"model":"demo-model","load_origin":"server","mode":"grid","search":{"concurrency":1}}`, srv.URL, auditSentinel)
				return "/api/v1/benchmarks", body, auditCaseObject{kind: "benchmark", name: "bench-run", tenant: tenant}
			},
			objectID: jsonFieldID("id"),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func benchmarkDeleteCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Outside = OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				run, err := rig.st.InTenant(tenant).CreateBenchmarkRun(fixtureAudit(), &store.BenchmarkRun{
					CreatedBy: ownerID, Name: "bench-done", TargetKind: "external", BaseURL: "http://example.invalid",
					Model: "m", LoadOrigin: "server", Mode: "grid", State: "done",
				}, store.BenchmarkConflictStart)
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/benchmarks/%d", run.ID), "", auditCaseObject{kind: "benchmark", id: fmt.Sprint(run.ID), name: run.Name, tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func benchmarkCancelCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			deps:    func(d *Deps) { d.Outside = OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				run, err := rig.st.InTenant(tenant).CreateBenchmarkRun(fixtureAudit(), &store.BenchmarkRun{
					CreatedBy: ownerID, Name: "bench-queued", TargetKind: "external", BaseURL: "http://example.invalid",
					Model: "m", LoadOrigin: "server", Mode: "grid", State: "queued",
				}, store.BenchmarkConflictStart)
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Sprintf("/api/v1/benchmarks/%d/cancel", run.ID), "", auditCaseObject{kind: "benchmark", id: fmt.Sprint(run.ID), name: run.Name, tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func benchmarkDatasetImportCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage:     label,
			afterEffect: true,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				body := `{"prompt":"hello ` + auditSentinel + `","output_tokens":16}` + "\n"
				return "/api/v1/benchmarks/datasets/import", body, auditCaseObject{tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func benchmarkModelsCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage:     label,
			afterEffect: true,
			deps:        func(d *Deps) { d.Outside = OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				srv := benchmarkModelsServer(t)
				body := fmt.Sprintf(`{"node_uuid":"server","url":%q,"api_key":%q}`, srv.URL, auditSentinel)
				return "/api/v1/benchmarks/models", body, auditCaseObject{tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func benchmarkProbeCases() []auditCase {
	def := auditCase{
		storage:     "default tenant via node",
		afterEffect: true,
		deps: func(d *Deps) {
			d.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCBenchProbe {
					return json.RawMessage(`{"data":[{"id":"demo-model"}]}`), nil
				}
				return json.RawMessage(`{}`), nil
			}
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/benchmarks/probe", fmt.Sprintf(`{"node_uuid":"n1","url":"http://127.0.0.1:8000","api_key":%q}`, auditSentinel), auditCaseObject{}
		},
	}
	sec := auditCase{
		storage:     "second tenant via server",
		afterEffect: true,
		deps:        func(d *Deps) { d.Outside = OutsideSources{AllowPrivateHosts: []string{"127.0.0.1"}} },
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			tenant, _ := auditTenantActor(t, rig, true)
			srv := benchmarkModelsServer(t)
			return "/api/v1/benchmarks/probe", fmt.Sprintf(`{"url":%q,"api_key":%q}`, srv.URL, auditSentinel), auditCaseObject{tenant: tenant}
		},
	}
	return []auditCase{def, sec}
}

func benchmarkTokenizerImportCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage:     label,
			afterEffect: true,
			depsT: func(t *testing.T, d *Deps) {
				d.Benchmarks.ArtifactDir = t.TempDir()
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				body := `{"version":"1.0","model":{"type":"BPE","vocab":{"a":0},"merges":[]}}`
				return "/api/v1/benchmarks/tokenizers/import", body, auditCaseObject{tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}
