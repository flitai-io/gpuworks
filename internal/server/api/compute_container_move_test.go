package api

import (
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A stopped container is moved to the other node: the answer is the new one,
// and until its files are there the first one offers nothing that touches them.
func TestAContainerIsMovedOverTheAPI(t *testing.T) {
	site := newComputeContainerSite(t)
	seedAuditNode(t, site.st, "cc-node-2")
	ann, bob := site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")
	cc := site.create(ann, "train", 0, false)
	path := "/api/v1/compute-containers/" + cc.ID
	site.report(cc.ID, proto.ComputeContainerRunning)
	site.want(site.do(ann, "POST", path+"/move", `{}`), http.StatusConflict, "COMPUTE_CONTAINER_STATE_CONFLICT")
	site.want(site.do(ann, "POST", path+"/stop", ""), http.StatusOK, "")
	site.report(cc.ID, proto.ComputeContainerStopped)
	site.want(site.do(ann, "POST", path+"/move", `{"gpu":{"count":0,"node_uuid":"cc-node"}}`), http.StatusConflict, "COMPUTE_CONTAINER_NO_NODE") // it is there
	site.want(site.do(bob, "POST", path+"/move", `{}`), http.StatusNotFound, "COMPUTE_CONTAINER_NOT_FOUND")
	site.want(site.do(ann, "POST", path+"/move", `{"name":"No Such"}`), http.StatusBadRequest, "COMPUTE_CONTAINER_REQUEST_INVALID")

	rec := site.do(ann, "POST", path+"/move", `{"name":"there"}`)
	moved := site.decode(rec, http.StatusCreated)
	if moved.ID == cc.ID || moved.Name != "there" || moved.NodeUUID != "cc-node-2" || moved.State != proto.ComputeContainerMoving || strings.Join(moved.Actions, " ") != "delete edit_ports edit_ssh_keys" {
		t.Errorf("the new one is %+v", moved)
	}
	if want := `"move":{"from":"` + cc.ID + `","step":"","bytes_done":0,"bytes_total":null}`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("%s is not in %s", want, rec.Body)
	}
	old := site.decode(site.do(ann, "GET", path, ""), http.StatusOK)
	if old.MovingTo != moved.ID || old.Move != nil || strings.Join(old.Actions, " ") != "edit_ports edit_ssh_keys logs" {
		t.Errorf("the first one is %+v", old)
	}
	site.want(site.do(ann, "POST", path+"/start", `{}`), http.StatusConflict, "COMPUTE_CONTAINER_STATE_CONFLICT")
	site.want(site.do(ann, "DELETE", "/api/v1/compute-containers/"+moved.ID, ""), http.StatusNoContent, "")
	if old = site.decode(site.do(ann, "GET", path, ""), http.StatusOK); old.MovingTo != "" {
		t.Errorf("after it was given up the first one is %+v", old)
	}
}
