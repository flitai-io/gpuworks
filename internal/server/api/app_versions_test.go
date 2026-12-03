package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The version and repository routes are for administrators.
func TestAppVersionRoutesNeedAnAdministrator(t *testing.T) {
	r := newAppsRig(t)
	for _, route := range [][2]string{
		{http.MethodGet, "/api/v1/app-catalog/available"},
		{http.MethodPost, "/api/v1/app-catalog/install"},
		{http.MethodGet, "/api/v1/app-catalog/notes/versions"},
		{http.MethodPost, "/api/v1/app-catalog/notes/rollback"},
		{http.MethodGet, "/api/v1/app-repositories"},
		{http.MethodPost, "/api/v1/app-repositories"},
		{http.MethodDelete, "/api/v1/app-repositories/lab"},
		{http.MethodPost, "/api/v1/app-repositories/lab/refresh"},
		{http.MethodPost, "/api/v1/app-repositories/official/upload"},
	} {
		if rec := r.do("", route[0], route[1], ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d", route[0], route[1], rec.Code)
		}
		if rec := r.do(r.viewer, route[0], route[1], ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ErrorAdministratorRequired) {
			t.Errorf("%s %s as a viewer: %d %s", route[0], route[1], rec.Code, rec.Body)
		}
	}
}

func notesAt(version string) string {
	return "name: notes\nx-gpuworks:\n  schema: 2\n  version: \"" + version + "\"\n  title: {en: Notes, zh: 笔记}\n  description: {en: N, zh: 记}\n" +
		"services:\n  web:\n    image: example/notes:" + version + "\n    x-gpuworks:\n      web: {}\n"
}

// Versions and rollback on the wire: the list newest first with what each
// move would be; a rollback by version answers as an import; the
// validation and lookup failures have their codes and statuses.
func TestAppVersionsAndRollbackOnTheWire(t *testing.T) {
	r := newAppsRig(t)
	for _, v := range []string{"1.0.0", "1.1.0"} {
		if rec := r.do(r.session, http.MethodPost, "/api/v1/app-catalog", importBody(notesAt(v), false)); rec.Code/100 != 2 {
			t.Fatalf("import %s: %d %s", v, rec.Code, rec.Body)
		}
	}
	rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog/notes/versions", "")
	var list struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || list.Total != 2 ||
		list.Items[0]["version"] != "1.1.0" || list.Items[0]["current"] != true || list.Items[1]["kind"] != "downgrade" {
		t.Fatalf("versions: %d %s", rec.Code, rec.Body)
	}
	for _, key := range []string{"id", "version", "digest", "origin", "repository", "installed_at", "current", "instances", "kind", "downgrade_refused"} {
		if _, ok := list.Items[0][key]; !ok {
			t.Fatalf("version entry lacks %s: %s", key, rec.Body)
		}
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog/notes/rollback", `{"version":"1.0.0"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"version":"1.0.0"`) {
		t.Fatalf("rollback: %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{http.MethodPost, "/api/v1/app-catalog/notes/rollback", `{}`, http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-catalog/notes/rollback", `{"version":"9.0.0"}`, http.StatusNotFound, "APP_VERSION_NOT_KEPT"},
		{http.MethodPost, "/api/v1/app-catalog/nothing/rollback", `{"version":"1.0.0"}`, http.StatusNotFound, "APP_NOT_INSTALLED"},
		{http.MethodGet, "/api/v1/app-catalog/nothing/versions", "", http.StatusNotFound, "APP_NOT_INSTALLED"},
		{http.MethodPost, "/api/v1/app-catalog/install", `{"app":"notes","grants":[]}`, http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-catalog/install", `{"repository":"lab","grants":[]}`, http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-catalog/install", `{"repository":"lab","app":"notes"}`, http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-catalog/install", `{"repository":"lab","app":"notes","grants":[]}`, http.StatusNotFound, "APP_REPOSITORY_NOT_FOUND"},
		{http.MethodPost, "/api/v1/app-catalog/preview", `{"repository":"lab"}`, http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-catalog/preview", `{"repository":"lab","app":"notes"}`, http.StatusNotFound, "APP_REPOSITORY_NOT_FOUND"},
		{http.MethodPost, "/api/v1/app-repositories", `{"name":"Lab","url":"https://x/index.json"}`, http.StatusBadRequest, "APP_REPOSITORY_INVALID"},
		{http.MethodPost, "/api/v1/app-repositories", `{"name":"lab","url":"file:///etc/passwd"}`, http.StatusBadRequest, "APP_REPOSITORY_INVALID"},
		{http.MethodDelete, "/api/v1/app-repositories/official", "", http.StatusNotFound, "APP_REPOSITORY_NOT_FOUND"},
		{http.MethodPost, "/api/v1/app-repositories/nothing/refresh", "", http.StatusNotFound, "APP_REPOSITORY_NOT_FOUND"},
		{http.MethodPost, "/api/v1/app-repositories/official/upload", `{"bundle":""}`, http.StatusBadRequest, "FIELD_INVALID"},
		{http.MethodPost, "/api/v1/app-repositories/official/upload", `{"bundle":"bm90IGEgYnVuZGxl"}`, http.StatusBadRequest, "APP_INDEX_BUNDLE"},
	} {
		rec := r.do(r.session, c.method, c.path, c.body)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%s %s %s = %d %s, want %d %s", c.method, c.path, c.body, rec.Code, rec.Body, c.status, c.code)
		}
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// bundle is the upload body of a gzip-compressed tar of files.
func bundle(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(data))
	}
	_ = tw.Close()
	_ = gz.Close()
	body, _ := json.Marshal(map[string][]byte{"bundle": buf.Bytes()})
	return string(body)
}

// The official repository takes an uploaded bundle; it is then listed with
// its apps, what it offers shows on the available list, and a path outside
// the bundle is refused with its code.
func TestOfficialBundleUploadOnTheWire(t *testing.T) {
	r := newAppsRig(t)
	rec := r.do(r.session, http.MethodPost, "/api/v1/app-repositories/official/upload", bundle(t, map[string]string{
		"index.json": "{}", "../escape": "x",
	}))
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "APP_INDEX_PATH" {
		t.Fatalf("traversal: %d %s", rec.Code, rec.Body)
	}
	compose := notesAt("2.0.0")
	sum := sha256Hex(compose)
	index := `{"format":1,"serial":4,"generated_at":"2026-12-01T00:00:00Z","apps":[{"name":"notes","title":{"en":"Notes","zh":"笔记"},` +
		`"description":{"en":"N","zh":"记"},"versions":[{"version":"2.0.0","schema":2,"requires":{},` +
		`"compose":{"path":"notes/2.0.0/compose.yaml","sha256":"` + sum + `"},"images":[{"ref":"example/notes:2.0.0","sources":[]}],` +
		`"capabilities":[],"changelog":{"en":"","zh":""},"released_at":"2026-12-01T00:00:00Z"}]}]}`
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-repositories/official/upload", bundle(t, map[string]string{
		"index.json": index, "notes/2.0.0/compose.yaml": compose,
	}))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"official","kind":"official","url":"","serial":4,`) ||
		!strings.Contains(rec.Body.String(), `"apps":1,"cached":true,"error":null`) {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-catalog/available", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"repository":"official","name":"notes"`) ||
		!strings.Contains(rec.Body.String(), `"installed":null`) || !strings.Contains(rec.Body.String(), `"errors":[]`) {
		t.Fatalf("available: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog/install", `{"repository":"official","app":"notes","version":"2.0.0","grants":[]}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"origin":"index","repository":"official"`) {
		t.Fatalf("install: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-repositories", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("repositories: %d %s", rec.Code, rec.Body)
	}
}
