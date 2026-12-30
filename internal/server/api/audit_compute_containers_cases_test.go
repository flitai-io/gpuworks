package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const testPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl laptop"

func init() {
	auditCases["POST /api/v1/compute-containers"] = []auditCase{{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			openComputeContainerNode(t, rig.st)
			return "/api/v1/compute-containers", `{"name":"train","image":"ubuntu:24.04","env":{"A":"` + auditSentinel + `"},"web_password":"` + auditSentinel + `","gpu":{"count":0}}`,
				auditCaseObject{kind: "compute_container", name: "train"}
		},
		objectID: answeredID,
	}}
	auditCases["POST /api/v1/compute-containers/image-program"] = []auditCase{{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			var node store.Node
			if err := rig.st.DB().First(&node, openComputeContainerNode(t, rig.st)).Error; err != nil {
				t.Fatal(err)
			}
			return "/api/v1/compute-containers/image-program", `{"image":"ubuntu:24.04"}`, auditCaseObject{kind: "node", id: node.UUID, name: node.Hostname}
		},
	}}
	for route, c := range map[string]struct{ state, suffix, body string }{
		"DELETE /api/v1/compute-containers/{id}":                 {proto.ComputeContainerRunning, "", ""},
		"POST /api/v1/compute-containers/{id}/start":             {proto.ComputeContainerStopped, "/start", `{}`},
		"POST /api/v1/compute-containers/{id}/stop":              {proto.ComputeContainerRunning, "/stop", ""},
		"POST /api/v1/compute-containers/{id}/restart":           {proto.ComputeContainerRunning, "/restart", ""},
		"POST /api/v1/compute-containers/{id}/images":            {proto.ComputeContainerRunning, "/images", `{"name":"saved"}`},
		"POST /api/v1/compute-containers/{id}/move":              {proto.ComputeContainerStopped, "/move", `{}`},
		"POST /api/v1/compute-containers/{id}/keep":              {proto.ComputeContainerRunning, "/keep", `{"hours":12}`},
		"POST /api/v1/compute-containers/{id}/ports":             {proto.ComputeContainerRunning, "/ports", `{"port":7860}`},
		"PATCH /api/v1/compute-containers/{id}/ports/{port}":     {proto.ComputeContainerRunning, "/ports/8888", `{"visibility":"public"}`},
		"DELETE /api/v1/compute-containers/{id}/ports/{port}":    {proto.ComputeContainerRunning, "/ports/8888", ""},
		"POST /api/v1/compute-containers/{id}/ports/{port}/open": {proto.ComputeContainerRunning, "/ports/8888/open", ""},
		"PUT /api/v1/compute-containers/{id}/network":            {proto.ComputeContainerRunning, "/network", `{"mode":"internet"}`},
		"PUT /api/v1/compute-containers/{id}/ssh-keys":           {proto.ComputeContainerRunning, "/ssh-keys", `{"ssh_key_ids":[]}`},
		"GET /api/v1/compute-containers/{id}/terminal":           {proto.ComputeContainerRunning, "/terminal", ""},
	} {
		// The caller is the site's administrator: the second case changes
		// another tenant's container, and the event is that tenant's.
		for _, second := range []bool{false, true} {
			auditCases[route] = append(auditCases[route], auditCase{
				storage: map[bool]string{false: "default tenant", true: "second tenant"}[second],
				send:    map[bool]func(*testing.T, auditCaseRun) (*httptest.ResponseRecorder, string){true: sendTerminalWebSocket}[c.suffix == "/terminal"],
				request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
					computeContainerDoors(rig)
					site := rig.session
					tenant, owner := auditTenantActor(t, rig, second)
					if c.suffix == "/network" { // which only the site's administrator sets
						rig.session = site
					}
					cc := seedComputeContainer(t, rig.st, tenant, owner, openComputeContainerNode(t, rig.st), "train")
					reportComputeContainer(t, rig.st, cc, proto.ComputeContainerRunning)
					if c.suffix == "/keep" { // offered to an idle container
						since := time.Now().UTC().Add(-time.Hour)
						if err := rig.st.SetComputeContainersIdleAcrossTenants(map[string]*time.Time{cc.ID: &since}); err != nil {
							t.Fatal(err)
						}
					}
					if c.state == proto.ComputeContainerStopped {
						stopped, err := rig.st.InTenant(tenant).StopComputeContainer(cc.ID, "", "")
						if err != nil {
							t.Fatal(err)
						}
						reportComputeContainer(t, rig.st, stopped, proto.ComputeContainerStopped)
					}
					if c.suffix == "/move" {
						seedAuditNode(t, rig.st, "cc-node-2")
					}
					return "/api/v1/compute-containers/" + cc.ID + c.suffix, c.body, auditCaseObject{kind: "compute_container", id: cc.ID, name: "train", tenant: tenant}
				},
			})
		}
	}

	volume := func(t *testing.T, rig *tokenRig) (string, auditCaseObject) {
		v, err := rig.st.AuditedComputeContainers(fixtureAudit()).InTenant(store.DefaultTenantID).CreateComputeContainerVolume(ccrow.Volume{UserID: 1, Name: "data", StorageID: computeContainerStorage(t, rig.st)}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return "/api/v1/compute-container-volumes/" + v.ID, auditCaseObject{kind: "compute_container_volume", id: v.ID, name: "data"}
	}
	auditCases["POST /api/v1/compute-container-volumes"] = []auditCase{{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/compute-container-volumes", fmt.Sprintf(`{"name":"data","storage_id":%d}`, computeContainerStorage(t, rig.st)), auditCaseObject{kind: "compute_container_volume", name: "data"}
		},
		objectID: answeredID,
	}}
	auditCases["PATCH /api/v1/compute-container-volumes/{id}"] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		path, obj := volume(t, rig)
		return path, `{"limit_bytes":1073741824}`, obj
	}}}
	auditCases["DELETE /api/v1/compute-container-volumes/{id}"] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		path, obj := volume(t, rig)
		return path, "", obj
	}}}

	auditCases["POST /api/v1/compute-container-volumes/{id}/restore"] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		path, obj := volume(t, rig)
		err := rig.st.AuditedComputeContainers(fixtureAudit()).InTenant(store.DefaultTenantID).TrashComputeContainerVolume(obj.id, time.Now().Add(time.Hour))
		return path + "/restore", prepared(t, `{}`, err), obj
	}}}

	for _, second := range []bool{false, true} {
		const route = "DELETE /api/v1/compute-container-images/{id}"
		auditCases[route] = append(auditCases[route], auditCase{
			storage: map[bool]string{false: "default tenant", true: "second tenant"}[second],
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, owner := auditTenantActor(t, rig, second)
				image := seedSavedImage(t, rig.st, seedComputeContainer(t, rig.st, tenant, owner, openComputeContainerNode(t, rig.st), "train"))
				id := fmt.Sprint(image.ID)
				return "/api/v1/compute-container-images/" + id, "", auditCaseObject{kind: "compute_container_image", id: id, name: "saved", tenant: tenant}
			},
		})
		const push = "POST /api/v1/compute-container-images/{id}/push"
		auditCases[push] = append(auditCases[push], auditCase{
			storage: map[bool]string{false: "default tenant", true: "second tenant"}[second],
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, owner := auditTenantActor(t, rig, second)
				image := seedSavedImage(t, rig.st, seedComputeContainer(t, rig.st, tenant, owner, openComputeContainerNode(t, rig.st), "train"))
				policy := rig.st.ComputeContainerPolicy()
				policy.ImageRepository = "registry.example.com/saved"
				if err := rig.st.AuditedComputeContainers(fixtureAudit()).SetComputeContainerPolicy(policy); err != nil {
					t.Fatal(err)
				}
				id := fmt.Sprint(image.ID)
				return "/api/v1/compute-container-images/" + id + "/push", "", auditCaseObject{kind: "compute_container_image", id: id, name: "saved", tenant: tenant}
			},
		})
	}

	auditCases["PUT /api/v1/compute-container-policy"] = []auditCase{{request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
		return "/api/v1/compute-container-policy", `{"open":"all"}`, auditCaseObject{kind: "setting", id: string(store.SettingComputeContainers), name: string(store.SettingComputeContainers)}
	}}}
	dirBody := func(t *testing.T, rig *tokenRig) string {
		return fmt.Sprintf(`{"name":"datasets","storage_id":%d,"path":"datasets","read_only":true}`, computeContainerStorage(t, rig.st))
	}
	auditCases["POST /api/v1/compute-container-shared-dirs"] = []auditCase{{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/compute-container-shared-dirs", dirBody(t, rig), auditCaseObject{kind: "compute_container_shared_dir", name: "datasets"}
		},
		objectID: answeredID,
	}}
	dir := func(t *testing.T, rig *tokenRig) (string, auditCaseObject) {
		d, err := rig.st.AuditedComputeContainers(fixtureAudit()).SaveComputeContainerSharedDir(ccrow.SharedDir{Name: "datasets", StorageID: computeContainerStorage(t, rig.st), Rel: "datasets"})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("/api/v1/compute-container-shared-dirs/%d", d.ID), auditCaseObject{kind: "compute_container_shared_dir", id: fmt.Sprint(d.ID), name: "datasets"}
	}
	auditCases["PUT /api/v1/compute-container-shared-dirs/{id}"] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		path, obj := dir(t, rig)
		return path, dirBody(t, rig), obj
	}}}
	auditCases["DELETE /api/v1/compute-container-shared-dirs/{id}"] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		path, obj := dir(t, rig)
		return path, "", obj
	}}}

	for route, body := range map[string]string{
		"PUT /api/v1/users/{id}/compute-container-quota":    `{"max_gpus":8,"max_compute_containers":10}`,
		"DELETE /api/v1/users/{id}/compute-container-quota": "",
	} {
		auditCases[route] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			own := &ccrow.Quota{MaxCards: 1, MaxComputeContainers: 1}
			if err := rig.st.AuditedComputeContainers(fixtureAudit()).InTenant(store.DefaultTenantID).SetComputeContainerQuota(1, own); err != nil {
				t.Fatal(err)
			}
			return "/api/v1/users/1/compute-container-quota", body, adminObject
		}}}
	}
	auditCases["POST /api/v1/ssh-keys"] = []auditCase{{
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/ssh-keys", `{"public_key":"` + testPublicKey + `"}`, auditCaseObject{kind: "ssh_key", name: "laptop"}
		},
		objectID: answeredID,
	}}
	auditCases["DELETE /api/v1/ssh-keys/{id}"] = []auditCase{{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		rec := rig.do(rig.session, "POST", "/api/v1/ssh-keys", `{"public_key":"`+testPublicKey+`"}`)
		id := answeredID(t, rec)
		return "/api/v1/ssh-keys/" + id, "", auditCaseObject{kind: "ssh_key", id: id, name: "laptop"}
	}}}
}

// answeredID is the id of what a request created.
func answeredID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		ID any `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == nil {
		t.Fatalf("no id in %s: %v", rec.Body, err)
	}
	return fmt.Sprint(out.ID)
}

// openComputeContainerNode adds a node with a card and opens the site's nodes to
// compute containers.
func openComputeContainerNode(t *testing.T, st *store.Store) uint {
	t.Helper()
	p := ccrow.DefaultPolicy()
	p.Open = ccrow.OpenAll
	if err := st.AuditedComputeContainers(fixtureAudit()).SetComputeContainerPolicy(p); err != nil {
		t.Fatal(err)
	}
	return seedAuditNode(t, st, "cc-node").ID
}

// computeContainerStorage is a shared storage, made once.
func computeContainerStorage(t *testing.T, st *store.Store) uint {
	t.Helper()
	list, err := st.ListStorages()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.Name == "cc-nas" {
			return s.ID
		}
	}
	s := &store.Storage{Name: "cc-nas", Type: proto.StorageNFS, Path: "/mnt/cc-nas"}
	if err := st.DB().Create(s).Error; err != nil {
		t.Fatal(err)
	}
	return s.ID
}
