package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

// A new data volume is a disk that cannot grow over its limit and cannot be
// made smaller, unless the request or the site's policy says otherwise.
func TestANewVolumeHoldsItsLimitUnlessToldOtherwise(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	storage := computeContainerStorage(t, site.st)
	const path, gib = "/api/v1/compute-container-volumes", int64(1) << 30
	create := func(name, more string, status int, want string) string {
		t.Helper()
		rec := site.do(ann, "POST", path, fmt.Sprintf(`{"name":%q,"storage_id":%d%s}`, name, storage, more))
		if rec.Code != status || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("%s = %d %s, want %d with %s", name, rec.Code, rec.Body, status, want)
		}
		if status != http.StatusCreated {
			return ""
		}
		return path + "/" + answeredID(t, rec)
	}
	resize := func(volume string, limit int64, status int, want string) {
		t.Helper()
		if rec := site.do(ann, "PATCH", volume, fmt.Sprintf(`{"limit_bytes":%d}`, limit)); rec.Code != status || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("to %d = %d %s, want %d with %s", limit, rec.Code, rec.Body, status, want)
		}
	}
	disk := create("usual", `,"limit_bytes":2147483648`, http.StatusCreated, `"enforced":true,"min_limit_bytes":2147483648`)
	resize(disk, 3*gib, http.StatusOK, `"min_limit_bytes":3221225472`)
	resize(disk, 2*gib, http.StatusBadRequest, `"reason":"shrinks"`)
	soft := create("soft", `,"limit_bytes":2147483648,"hard_limit":false`, http.StatusCreated, `"enforced":false,"min_limit_bytes":0`)
	resize(soft, gib, http.StatusOK, `"limit_bytes":1073741824`)
	create("tiny", `,"limit_bytes":1024`, http.StatusBadRequest, `"reason":"range"`)

	if rec := site.do(site.session, "PUT", "/api/v1/compute-container-policy", `{"volume_hard_limit":false}`); rec.Code != http.StatusOK {
		t.Fatalf("policy = %d %s", rec.Code, rec.Body)
	}
	create("later", "", http.StatusCreated, `"enforced":false`)
	create("asked", `,"hard_limit":true`, http.StatusCreated, `"enforced":true`)
}
