package api

import (
	"net/http"
	"strings"
	"testing"
)

// Listings take include=result (and nothing else there); the options take
// a model choice as model=PARAM:ID and refuse another shape; a wait out of
// its bounds is refused with its code.
func TestAppJobListingIncludeAndModelChoice(t *testing.T) {
	r, id := jobsRig(t)
	for path, want := range map[string]int{
		"/api/v1/app-instances/" + id + "/job-runs?include=result":               http.StatusOK,
		"/api/v1/app-instances/" + id + "/job-runs?include=params":               http.StatusBadRequest,
		"/api/v1/app-job-runs?include=result":                                    http.StatusOK,
		"/api/v1/app-job-runs?include=all":                                       http.StatusBadRequest,
		"/api/v1/app-instances/" + id + "/job-options?job=soak&model=BASE:7":     http.StatusOK,
		"/api/v1/app-instances/" + id + "/job-options?job=soak&model=BASE":       http.StatusBadRequest,
		"/api/v1/app-instances/" + id + "/job-runs?state=waiting&include=result": http.StatusOK,
	} {
		if rec := r.do(r.session, http.MethodGet, path, ""); rec.Code != want {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-instances/"+id+"/job-runs", `{"job":"soak","gpu_indexes":[0,1],"wait":{"timeout_seconds":0}}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"APP_JOB_WAIT_INVALID"`) {
		t.Fatalf("a bad wait: %d %s", rec.Code, rec.Body)
	}
}
