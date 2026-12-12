package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/appindex"
)

// An embedded app apps.lock marks "preinstall": false is, on a fresh
// server, not installed and on the available list of the repository
// builtin as installable: the literal entry, with nothing installed and
// the install action at its version; installing it from there answers as
// a built-in app.
func TestAnEmbeddedAppNotPreinstalledIsOfferedOnTheWire(t *testing.T) {
	r := newAppsRig(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes", "compose.yaml"), []byte(notesAt("1.0.0")), 0o644); err != nil {
		t.Fatal(err)
	}
	files, _, err := appindex.Build(dir, appindex.BuildOptions{Known: accelerator.KnownVendors(), Now: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	files[appindex.LockFileName] = []byte(`{"index":"gpuworks-app-references","serial":1,"apps":[{"name":"notes","version":"1.0.0","compose_sha256":"` +
		sha256Hex(notesAt("1.0.0")) + `","preinstall":false}]}`)
	svc := r.deps.Apps.(appsWithEntry).Service
	if err := svc.SetEmbedded(files); err != nil {
		t.Fatal(err)
	}
	if err := svc.SeedBuiltin(t.Context()); err != nil {
		t.Fatal(err)
	}
	rec := r.do(r.session, http.MethodGet, "/api/v1/app-catalog", "")
	if rec.Code != http.StatusOK || !jsonHasTotal(t, rec.Body.Bytes(), 0) {
		t.Fatalf("catalog: %d %s", rec.Code, rec.Body)
	}
	rec = r.do(r.session, http.MethodGet, "/api/v1/app-catalog/available", "")
	var list struct {
		Items  []json.RawMessage `json:"items"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list.Items) != 1 || len(list.Errors) != 0 {
		t.Fatalf("available: %d %s", rec.Code, rec.Body)
	}
	want := `{"repository":"builtin","name":"notes","title":{"en":"Notes","zh":"笔记"},"description":{"en":"N","zh":"记"},"installed":null,` +
		`"versions":[{"version":"1.0.0","requires":"","installable":true,"reason":null,"capabilities":[],"changelog":{"en":"","zh":""},` +
		`"released_at":"2026-12-02T00:00:00Z","images":[{"ref":"example/notes:1.0.0","digest":"","sources":[],"size_bytes":0}]}],` +
		`"action":"install","target":"1.0.0"}`
	if string(list.Items[0]) != want {
		t.Fatalf("available entry:\n%s\nwant\n%s", list.Items[0], want)
	}
	rec = r.do(r.session, http.MethodPost, "/api/v1/app-catalog/install", `{"repository":"builtin","app":"notes","grants":[]}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", rec.Code, rec.Body)
	}
	var installed struct {
		App struct {
			Source  string `json:"source"`
			Version string `json:"version"`
		} `json:"app"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &installed); err != nil || installed.App.Source != "builtin" || installed.App.Version != "1.0.0" {
		t.Fatalf("install: %s", rec.Body)
	}
}

func jsonHasTotal(t *testing.T, body []byte, total int) bool {
	t.Helper()
	var v struct {
		Total *int `json:"total"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Total == nil {
		return false
	}
	return *v.Total == total
}
