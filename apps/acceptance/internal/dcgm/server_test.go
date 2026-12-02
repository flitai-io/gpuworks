package dcgm

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// newServer serves files from a map, counting requests, and answers 404
// for anything else (as NVIDIA's repository does).
func newServer(t *testing.T, files map[string]string, calls *int) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
