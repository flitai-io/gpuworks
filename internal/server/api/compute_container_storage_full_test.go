package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// With less free on a storage than the site's reserve no data volume is made or
// grown on it and no container that uses one starts; stopping, shrinking and
// containers without a volume go on. Lowering the reserve lets them start.
func TestAStorageDownToItsReserveTakesNoMoreFiles(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	storage := computeContainerStorage(t, site.st)
	const containers, volumes, gib = "/api/v1/compute-containers", "/api/v1/compute-container-volumes", int64(1) << 30
	node, err := site.st.NodeByUUID("cc-node")
	if err != nil {
		t.Fatal(err)
	}
	if err := site.st.DB().Model(&store.Storage{}).Where("id = ?", storage).Update("all_nodes", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := site.st.DB().Create(&store.StorageNodeState{StorageID: storage, NodeID: node.ID, State: proto.StorageStateReady, Path: "/data", Writable: true}).Error; err != nil {
		t.Fatal(err)
	}
	free := func(bytes int64) {
		t.Helper()
		usage := fmt.Sprintf(`[{"kind":"storage","storage_id":%d,"path":"/data","total_bytes":%d,"available_bytes":%d}]`, storage, 100*gib, bytes)
		if err := site.st.DB().Model(&store.Node{}).Where("uuid = ?", "cc-node").Update("path_usage", usage).Error; err != nil {
			t.Fatal(err)
		}
	}
	container := func(name, volume string) string {
		return fmt.Sprintf(`{"name":%q,"image":"ubuntu:24.04","gpu":{"count":0},"volume":%s}`, name, volume)
	}
	fresh := func(name string) string {
		return fmt.Sprintf(`{"name":%q,"storage_id":%d,"limit_bytes":%d,"hard_limit":false}`, name, storage, 2*gib)
	}

	free(11 * gib)
	cc := site.decode(site.do(ann, "POST", containers, container("train", fresh("data"))), http.StatusCreated)
	site.report(cc.ID, proto.ComputeContainerRunning)

	free(9 * gib) // the reserve is 10 GiB by default
	const full, nowhere = "COMPUTE_CONTAINER_STORAGE_FULL", "COMPUTE_CONTAINER_NO_NODE"
	data := volumes + "/" + cc.Volume.ID
	site.want(site.do(ann, "POST", volumes, fresh("more")), http.StatusConflict, full)
	site.want(site.do(ann, "PATCH", data, fmt.Sprintf(`{"limit_bytes":%d}`, 3*gib)), http.StatusConflict, full)
	site.want(site.do(site.session, "PATCH", data, `{"limit_bytes":0}`), http.StatusConflict, full)
	site.want(site.do(ann, "PATCH", data, fmt.Sprintf(`{"limit_bytes":%d}`, gib)), http.StatusOK, "")
	site.want(site.do(ann, "POST", containers, container("other", fresh("other"))), http.StatusConflict, nowhere)
	site.want(site.do(ann, "POST", containers, container("bare", "null")), http.StatusCreated, "")

	site.want(site.do(ann, "POST", containers+"/"+cc.ID+"/stop", ""), http.StatusOK, "")
	site.report(cc.ID, proto.ComputeContainerStopped)
	rec := site.do(ann, "POST", containers+"/"+cc.ID+"/start", `{}`)
	if site.want(rec, http.StatusConflict, nowhere); !strings.Contains(rec.Body.String(), `"reason":"storage_full"`) {
		t.Errorf("started on it: %s", rec.Body)
	}
	site.want(site.do(site.session, "PATCH", "/api/v1/storages/settings", fmt.Sprintf(`{"reserve_free_bytes":%d}`, 5*gib)), http.StatusOK, "")
	site.want(site.do(ann, "POST", containers+"/"+cc.ID+"/start", `{}`), http.StatusOK, "")
	site.want(site.do(ann, "GET", "/api/v1/storages?space=full", ""), http.StatusBadRequest, "LIST_FILTER_INVALID")
}
