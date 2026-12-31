package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func allowPrivileged(p *ccrow.Policy) {
	p.MaxCards = 0
	p.Privileged = ccrow.NodeChoice{Open: ccrow.OpenList, Nodes: []string{"cc-node"}}
}

func (s *computeContainerSite) setHostAccess(on bool) {
	s.t.Helper()
	if err := s.st.SetSecurityPolicy(store.SecurityPolicy{ContainerHostAccess: on}); err != nil {
		s.t.Fatal(err)
	}
}

const (
	containersPath = "/api/v1/compute-containers"
	privilegedBody = `{"name":"build","image":"docker:27","privileged":true,"gpu":{"node_uuid":"cc-node"}}`
)

func TestWhoMayCreateAPrivilegedContainer(t *testing.T) {
	site := newComputeContainerSite(t, allowPrivileged)
	lab := site.lab()
	site.want(site.do(site.session, "POST", containersPath, privilegedBody), http.StatusForbidden, "COMPUTE_CONTAINER_PRIVILEGED_OFF")
	site.setHostAccess(true)
	for name, session := range map[string]string{"a user": site.signIn(store.DefaultTenantID, "ann", "user"), "a tenant's administrator": site.signIn(lab, "boss", auth.RoleAdmin)} {
		t.Run(name, func(t *testing.T) {
			site.want(site.do(session, "POST", containersPath, privilegedBody), http.StatusForbidden, "COMPUTE_CONTAINER_PRIVILEGED_ADMIN_ONLY")
			if rec := site.do(session, "GET", containersPath+"/offers", ""); !strings.Contains(rec.Body.String(), `"privileged":null`) {
				t.Errorf("offers = %s", rec.Body)
			}
		})
	}
	for field, body := range map[string]string{
		"gpu.count":       `{"name":"b","image":"docker:27","privileged":true,"gpu":{"count":1}}`,
		"gpu.gpu_indexes": `{"name":"b","image":"docker:27","privileged":true,"gpu":{"node_uuid":"cc-node","gpu_indexes":[0]}}`,
		"size":            `{"name":"b","image":"docker:27","privileged":true,"gpu":{},"size":{"cpu_millis":1000}}`,
	} {
		rec := site.do(site.session, "POST", containersPath, body)
		site.want(rec, http.StatusBadRequest, "COMPUTE_CONTAINER_REQUEST_INVALID")
		if !strings.Contains(rec.Body.String(), fmt.Sprintf("%q", field)) {
			t.Errorf("refusal of %s = %s", field, rec.Body)
		}
	}
}

func TestPrivilegedOffersFollowTheSecuritySettings(t *testing.T) {
	site := newComputeContainerSite(t, allowPrivileged)
	offered := func() (out dto.ComputeContainerPrivilegedOffers) {
		t.Helper()
		var body struct {
			Privileged *dto.ComputeContainerPrivilegedOffers `json:"privileged"`
		}
		rec := site.do(site.session, "GET", containersPath+"/offers", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Privileged == nil {
			t.Fatalf("offers = %s", rec.Body)
		}
		return *body.Privileged
	}
	if got := offered(); got.HostAccess || got.UsableNodes != 0 || got.Items == nil || len(got.Items) != 0 {
		t.Errorf("offered while the settings forbid it: %+v", got)
	}
	site.setHostAccess(true)
	if got := offered(); !got.HostAccess || got.UsableNodes != 1 || len(got.Items) != 1 || got.Items[0].Nodes[0].UUID != "cc-node" {
		t.Errorf("offered %+v", got)
	}
}

func TestAPrivilegedContainerHasItsNodeAloneAndStaysStoppedOnceForbidden(t *testing.T) {
	site := newComputeContainerSite(t, allowPrivileged)
	site.setHostAccess(true)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	cc := site.decode(site.do(site.session, "POST", containersPath, privilegedBody), http.StatusCreated)
	if !cc.Privileged || cc.GPU.Count != 1 || len(cc.GPU.Indexes) != 1 {
		t.Fatalf("created %+v", cc)
	}
	path := containersPath + "/" + cc.ID
	site.want(site.do(ann, "POST", containersPath, `{"name":"cpu","image":"ubuntu:24.04","gpu":{"count":0}}`), http.StatusConflict, "COMPUTE_CONTAINER_NO_FREE_MEMORY")
	site.report(cc.ID, proto.ComputeContainerRunning)

	site.setHostAccess(false)
	if got := site.decode(site.do(site.session, "GET", path, ""), http.StatusOK); got.State != proto.ComputeContainerRunning {
		t.Fatalf("it is %s after the settings changed", got.State)
	}
	site.want(site.do(site.session, "POST", path+"/restart", ""), http.StatusForbidden, "COMPUTE_CONTAINER_PRIVILEGED_OFF")
	site.decode(site.do(site.session, "POST", path+"/stop", ""), http.StatusOK)
	site.report(cc.ID, proto.ComputeContainerStopped)
	site.want(site.do(site.session, "POST", path+"/start", `{}`), http.StatusForbidden, "COMPUTE_CONTAINER_PRIVILEGED_OFF")
	site.want(site.do(site.session, "POST", path+"/move", `{}`), http.StatusForbidden, "COMPUTE_CONTAINER_PRIVILEGED_OFF")

	site.setHostAccess(true)
	other := site.create(ann, "cpu", 0, false)
	site.want(site.do(site.session, "POST", path+"/start", `{}`), http.StatusConflict, "COMPUTE_CONTAINER_NO_FREE_MEMORY")
	site.report(other.ID, proto.ComputeContainerRunning)
	site.decode(site.do(ann, "POST", containersPath+"/"+other.ID+"/stop", ""), http.StatusOK)
	site.report(other.ID, proto.ComputeContainerStopped)
	again := site.decode(site.do(site.session, "POST", path+"/start", `{}`), http.StatusOK)
	if !again.Privileged || again.GPU.Count != 1 {
		t.Fatalf("started again as %+v", again)
	}
}

func TestAPrivilegedContainerCountsTowardItsOwnersQuota(t *testing.T) {
	most := func(cards int) func(*ccrow.Policy) {
		return func(p *ccrow.Policy) { allowPrivileged(p); p.MaxCards = cards }
	}
	twoCards := func(t *testing.T, cards int) *computeContainerSite {
		site := newComputeContainerSite(t, most(cards))
		site.setHostAccess(true)
		status := proto.NodeStatus{Sys: proto.SysInfo{Hostname: "cc-node", CPUCores: 64, GPUVendor: "nvidia", MemTotalKB: 256 << 20, MemAvailKB: 200 << 20}}
		for i := range 2 {
			status.GPUs = append(status.GPUs, proto.GPUInfo{Index: i, Name: "NVIDIA H100", Vendor: "nvidia", MemoryTotalBytes: 80 << 30, Healthy: true})
		}
		if err := site.st.UpdateNodeStatus("cc-node", status); err != nil {
			t.Fatal(err)
		}
		return site
	}
	for name, body := range map[string]string{"a node named": privilegedBody, "any node": strings.Replace(privilegedBody, `"node_uuid":"cc-node"`, `"model":"H100"`, 1)} {
		t.Run(name, func(t *testing.T) {
			site := twoCards(t, 1)
			rec := site.do(site.session, "POST", containersPath, body)
			site.want(rec, http.StatusConflict, "COMPUTE_CONTAINER_QUOTA_EXCEEDED")
			if !strings.Contains(rec.Body.String(), `"params":{"kind":"gpus","limit":1,"used":0,"want":2}`) {
				t.Errorf("answered %s", rec.Body)
			}
		})
	}
	t.Run("what it holds is used", func(t *testing.T) {
		site := twoCards(t, 2)
		cc := site.decode(site.do(site.session, "POST", containersPath, privilegedBody), http.StatusCreated)
		if cc.GPU.Count != 2 {
			t.Fatalf("it has %d cards", cc.GPU.Count)
		}
		site.want(site.do(site.session, "POST", containersPath, `{"name":"more","image":"ubuntu:24.04","gpu":{"model":"H100","count":1}}`), http.StatusConflict, "COMPUTE_CONTAINER_QUOTA_EXCEEDED")
	})
}
