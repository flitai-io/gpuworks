package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

// Without a catalog resolver, a manual two-VF deployment used to pass the
// server only to be refused by the device grant. Test the same request on
// whole cards and leave both kinds available for automatic placement.
func TestKunlunNativeVFShape(t *testing.T) {
	st, model := kunlunRankStore(t, "vf-shape", []struct{ uuid, vendor, card, archID string }{{"mixed", "kunlunxin", "P800 OAM", "kl3"}})
	cards := []proto.GPUInfo{}
	for _, index := range []int{8, 9, 10, 11} {
		g := proto.GPUInfo{Index: index, UUID: fmt.Sprintf("gpu-%d", index), Name: "P800 OAM", Vendor: "kunlunxin", ArchID: "kl3", MemoryTotalBytes: 96 << 30, Healthy: true, PCIeBDF: fmt.Sprintf("0000:%02x:00.0", index)}
		if index < 10 {
			g.Name, g.PhysicalFunctionBDF, g.MemoryTotalBytes = "P800 OAM VF", "0000:07:00.0", 24<<30
		}
		cards = append(cards, g)
	}
	if err := st.UpdateNodeStatus("mixed", proto.NodeStatus{
		Sys:  proto.SysInfo{OS: "linux", Arch: "amd64", RuntimeDriver: "docker", GPUVendor: "kunlunxin", Framework: "xre"},
		GPUs: cards,
	}); err != nil {
		t.Fatal(err)
	}
	router, token := kunlunRouter(t, st)
	send := func(path, placement, mode string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"name":"native-test","model_id":%d,"engine":"vllm","image":"example/kunlun:v1","node_uuid":"mixed","target_vendor":"kunlunxin","placement_mode":%q,"placement":%s}`, model.ID, mode, placement)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"evaluate", "deployments"} {
		rec := send(path, `{"tp":2,"gpus":[8,9]}`, "manual")
		var result struct {
			OK   *bool  `json:"ok"`
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		rejected := rec.Code == http.StatusOK && result.OK != nil && !*result.OK
		if path == "deployments" {
			rejected = rec.Code == http.StatusBadRequest && result.Code == "DEPLOYMENT_NEVER_FITS"
		}
		if !rejected || !strings.Contains(rec.Body.String(), "single-device") {
			t.Errorf("%s accepted VF TP2 or refused for the wrong reason: %d %.950s", path, rec.Code, rec.Body)
		}
	}
	if deps, err := st.ListDeployments(); err != nil || len(deps) != 0 {
		t.Fatalf("persisted %d deployments: %v", len(deps), err)
	}
	for _, tc := range []struct {
		placement, mode string
		want            []int
	}{
		{`{"tp":1,"gpus":[8]}`, "manual", []int{8}},
		{`{"tp":2,"gpus":[10,11]}`, "manual", []int{10, 11}},
		{`{"tp":2}`, "auto", []int{10, 11}},
	} {
		rec := send("evaluate", tc.placement, tc.mode)
		var res struct {
			OK   bool `json:"ok"`
			Plan struct {
				Plan struct {
					GPUs []int `json:"gpus"`
				} `json:"plan"`
			} `json:"plan"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || !res.OK || !slices.Equal(res.Plan.Plan.GPUs, tc.want) {
			t.Errorf("%s/%s got %v: %d %.950s", tc.mode, tc.placement, res.Plan.Plan.GPUs, rec.Code, rec.Body)
		}
	}
}
