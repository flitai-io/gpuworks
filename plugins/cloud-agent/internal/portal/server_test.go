package portal

import (
	"bytes"
	"context"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortalAccountSessionRevocationAndWorkspaceOwnership(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	s := &Server{Store: db, Auth: &auth.Service{Store: db}}
	handler := s.Handler()
	call := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/api/v1/me", "", nil); w.Code != 401 {
		t.Fatalf("anonymous me: %d", w.Code)
	}
	creds := `{"email":"user@example.test","password":"password"}`
	for _, path := range []string{"/api/v1/register", "/v1/admin/accounts"} {
		if w := call("POST", path, creds, nil); w.Code/100 == 2 {
			t.Fatalf("public portal accepted account creation at %s", path)
		}
	}
	created := httptest.NewRecorder()
	s.Admin().ServeHTTP(created, httptest.NewRequest("POST", "/v1/admin/accounts", strings.NewReader(creds)))
	if created.Code != 201 {
		t.Fatalf("administrative account creation: %d %s", created.Code, created.Body.String())
	}
	w := call("POST", "/api/v1/login", creds, nil)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie missing security attributes")
	}
	cookie := cookies[0]
	w = call("GET", "/api/v1/me", "", cookie)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"user@example.test"`) || strings.Contains(w.Body.String(), "password") {
		t.Fatalf("me contract: %d %s", w.Code, w.Body.String())
	}
	if e = db.CreateUser(context.Background(), store.User{ID: "another-owner", Email: "other@example.test", PasswordHash: []byte("hash")}); e != nil {
		t.Fatal(e)
	}
	if e = db.CreateWorkspace(context.Background(), store.Workspace{ID: "other-workspace", UserID: "another-owner", DeploymentID: "deployment"}); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/workspaces/other-workspace", "/api/v1/workspaces/other-workspace/files", "/api/v1/workspaces/other-workspace/export"} {
		if w = call("GET", path, "", cookie); w.Code != 404 {
			t.Fatalf("cross-owner route %s: %d", path, w.Code)
		}
	}
	r := httptest.NewRequest("POST", "/api/v1/logout", strings.NewReader(`{}`))
	r.Header.Set("Origin", "https://attacker.test")
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin mutation accepted")
	}
	if w = call("POST", "/api/v1/logout", `{}`, cookie); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w = call("GET", "/api/v1/me", "", cookie); w.Code != 401 {
		t.Fatal("old cookie remained valid after logout")
	}
}
