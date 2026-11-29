//go:build linux

package extplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/cli"
	"gpuworks.ai/gpuworks/internal/server/extpkg/layout"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/testenv/extsign"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// Build the independent module's cmd/cloud-agent first, then set
// GPUWORKS_HOSTED_AGENT_BIN to that executable when running this test.
func TestHostedAgentInstallsAndServesAdmin(t *testing.T) {
	s, id, spec := hostedAgentPackage(t)
	sv := s.boot()
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, sv.url+"/api/v1/plugins/"+id+"/logs", nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+sv.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Log(err)
			return
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		t.Logf("plugin supervision log: %s", data)
	})
	sv.install(extsign.Package(t, s.pub, spec), true)
	sv.waitPlugin(id, "running with frame", func(p dto.Plugin) bool {
		if p.State == "crashloop" || p.State == "failed" {
			t.Fatalf("plugin failed during start: %+v", p.Message)
		}
		return p.State == "running" && p.AdminIframe != nil
	})
	base := "/api/v1/x/" + id
	waitFor(t, "hosted agent configuration route", func() bool {
		status, body := sv.do("GET", base+"/config", nil)
		var config struct {
			SetupRequired bool `json:"setup_required"`
		}
		return status == http.StatusOK && json.Unmarshal(body, &config) == nil && config.SetupRequired
	})
	if status, page := sv.do("GET", base+"/ui", nil); status != http.StatusOK || !strings.Contains(string(page), "gwx/1") {
		t.Fatalf("management iframe = HTTP %d", status)
	}
	token := sv.token
	sv.token = ""
	status, _ := sv.do("GET", base+"/config", nil)
	sv.token = token
	if status != http.StatusUnauthorized {
		t.Fatalf("anonymous configuration request = HTTP %d", status)
	}
	configPath := filepath.Join(layout.New(s.dir).Data(id), "config.json")
	if err := os.WriteFile(configPath, []byte(`{"default_agent":"previous-agent"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if status, body := sv.do("POST", "/api/v1/plugins/"+id+"/restart", nil); status != http.StatusOK {
		t.Fatalf("restart = HTTP %d %s", status, body)
	}
	waitFor(t, "administrator can repair incompatible configuration after restart", func() bool {
		status, body := sv.do("GET", base+"/config", nil)
		var cfg struct {
			SetupRequired bool   `json:"setup_required"`
			Error         string `json:"error"`
		}
		return status == http.StatusOK && json.Unmarshal(body, &cfg) == nil && cfg.SetupRequired && strings.Contains(cfg.Error, "unsupported default Agent")
	})
	cube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/sandboxes" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "[]")
	}))
	defer cube.Close()
	saved := []byte(`{"default_agent":"openclaw","broker_base_url":"http://127.0.0.1:28842","idle_seconds":900,"node_id":"test","node_name":"Test","capacity_cpu":2,"capacity_memory_mib":2048,"cube":{"APIURL":"` + cube.URL + `","TemplateID":"test"}}`)
	if status, body := sv.do("PUT", base+"/config", bytes.NewReader(saved)); status != http.StatusOK {
		t.Fatalf("repair configuration = HTTP %d %s", status, body)
	}
	creds := `{"email":"customer@example.test","password":"test-customer-password"}`
	sv.token = ""
	status, _ = sv.do("POST", base+"/accounts", strings.NewReader(creds))
	sv.token = token
	if status != http.StatusUnauthorized {
		t.Fatalf("anonymous account creation = HTTP %d", status)
	}
	if status, body := sv.do("POST", base+"/accounts", strings.NewReader(creds)); status != http.StatusCreated {
		t.Fatalf("administrator account creation = HTTP %d %s", status, body)
	}
	spec.Manifest.Version = "0.4.1"
	packageBytes := extsign.Package(t, s.pub, spec)
	upgraded := make(chan int, 1)
	go func() {
		status, _ := sv.upgrade(id, packageBytes)
		upgraded <- status
	}()
	waitFor(t, "new version stays closed during its health gate", func() bool {
		p := sv.plugin(id)
		if p.Version != "0.4.1" || p.State != "running" {
			return false
		}
		status, _ := sv.do("GET", base+"/config", nil)
		return status == http.StatusServiceUnavailable
	})
	select {
	case status := <-upgraded:
		if status != http.StatusOK {
			t.Fatalf("upgrade = HTTP %d", status)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("upgrade did not finish")
	}
	waitFor(t, "new version serves saved config after activation", func() bool {
		status, body := sv.do("GET", base+"/config", nil)
		var cfg struct {
			SetupRequired bool `json:"setup_required"`
		}
		return status == http.StatusOK && json.Unmarshal(body, &cfg) == nil && !cfg.SetupRequired
	})
	if status, body := sv.do("POST", "/api/v1/plugins/"+id+"/disable", nil); status != http.StatusOK {
		t.Fatalf("maintenance preflight and disable = HTTP %d %s", status, body)
	}
}

func TestHostedAgentOfflineInstall(t *testing.T) {
	s, id, spec := hostedAgentPackage(t)
	archive := filepath.Join(t.TempDir(), "cloud-agent.gwpkg")
	if err := os.WriteFile(archive, extsign.Package(t, s.pub, spec), 0600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	flags := []string{"--data", s.dir, "--db", s.db}
	run := func(opt cli.Options, args ...string) int {
		return cli.Run(log, append(append([]string{"plugin"}, args...), flags...), io.Discard, opt)
	}
	trusted := cli.Options{PluginRoots: []extapi.PublicKey{s.root.Public}}
	verifyArgs := []string{"plugin", "verify-file", "--file", archive, "--id", id, "--version"}
	verify := func(opt cli.Options, version string) int {
		return cli.Run(log, append(verifyArgs, version), io.Discard, opt)
	}
	if result := verify(trusted, spec.Manifest.Version); result != 0 {
		t.Fatal("offline verification rejected the expected signed package")
	}
	if result := verify(trusted, "99.0.0"); result == 0 {
		t.Fatal("offline verification accepted a valid package with the wrong signed version")
	}
	if result := verify(cli.Options{}, spec.Manifest.Version); result == 0 {
		t.Fatal("offline verification accepted an untrusted package")
	}
	malformed := filepath.Join(t.TempDir(), "not-a-package.gwpkg")
	if err := os.WriteFile(malformed, []byte("ordinary text"), 0600); err != nil {
		t.Fatal(err)
	}
	if cli.Run(log, []string{"plugin", "verify-file", "--file", malformed, "--id", id, "--version", spec.Manifest.Version}, io.Discard, trusted) == 0 {
		t.Fatal("offline verification accepted a malformed archive")
	}
	if result := run(cli.Options{}, "install", "--file", archive); result == 0 {
		t.Fatal("offline CLI accepted an untrusted publisher")
	}
	if _, err := os.Stat(layout.New(s.dir).Version(id, spec.Manifest.Version)); !os.IsNotExist(err) {
		t.Fatalf("untrusted package left a version: %v", err)
	}
	if result := run(trusted, "install", "--file", archive); result != 0 {
		t.Fatalf("offline install exit status %d", result)
	}
	if result := run(trusted, "verify", id); result != 0 {
		t.Fatalf("offline verify exit status %d", result)
	}
	sv := s.boot()
	waitFor(t, "offline-installed plugin serves configuration on boot", func() bool {
		status, body := sv.do("GET", "/api/v1/x/"+id+"/config", nil)
		var state struct {
			SetupRequired bool `json:"setup_required"`
		}
		return status == http.StatusOK && json.Unmarshal(body, &state) == nil && state.SetupRequired
	})
}

func TestHostedAgentUpgradeRejectsSavedConfigBeforeHealthGate(t *testing.T) {
	s, id, candidate := hostedAgentPackage(t)
	sv := s.boot()
	sv.install(s.fakePackage(id, "0.3.0"), true)
	sv.waitPlugin(id, "previous plugin running", func(p dto.Plugin) bool { return p.State == "running" })
	config := filepath.Join(layout.New(s.dir).Data(id), "config.json")
	saved := []byte(`{"default_agent":"previous-agent"}`)
	if err := os.WriteFile(config, saved, 0600); err != nil {
		t.Fatal(err)
	}
	status, body := sv.upgrade(id, extsign.Package(t, s.pub, candidate))
	var r refusal
	if status != http.StatusUnprocessableEntity || json.Unmarshal(body, &r) != nil || r.Code != messages.ErrorPluginUpgradeRolledBack {
		t.Fatalf("upgrade with incompatible saved config = HTTP %d %s", status, body)
	}
	sv.waitPlugin(id, "previous plugin restored", func(p dto.Plugin) bool { return p.Version == "0.3.0" && p.State == "running" })
	restored, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(restored, saved) {
		t.Fatalf("saved configuration was not restored: %v", err)
	}
}

func hostedAgentPackage(t *testing.T) (*site, string, extsign.Spec) {
	t.Helper()
	binary := os.Getenv("GPUWORKS_HOSTED_AGENT_BIN")
	if binary == "" {
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatal("GPUWORKS_HOSTED_AGENT_BIN must point to a built Hosted Agent in strict mode")
		}
		t.Skip("GPUWORKS_HOSTED_AGENT_BIN does not point to a built Hosted Agent")
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	s := newSite(t)
	id := "acme_fake"
	state := layout.New(s.dir).Data(id)
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "portal.listen"), []byte("127.0.0.1:0\n"), 0600); err != nil {
		t.Fatal(err)
	}

	spec := extsign.Minimal("acme", id, "0.4.0")
	spec.Files = map[string]extsign.File{
		"bin/linux_" + runtime.GOARCH + "/cloud-agent": {Body: data, Exec: true},
	}
	spec.Manifest.Requires = map[string]int{
		extapi.CapRoutes: 1, extapi.CapHostModelCatalog: 1, extapi.CapHostChat: 1, extapi.CapMaintenance: 1,
	}
	spec.Manifest.Uses = map[string]int{extapi.CapAdminIframe: 1}
	spec.Manifest.Permissions = []string{"http:routes", "read:model_catalog", "svc:chat"}
	spec.Manifest.Routes = []extapi.RouteDecl{
		{Method: "GET", Pattern: "/config", Action: id + ".read_config", Access: extapi.RouteAdminSession, Ungated: true},
		{Method: "GET", Pattern: "/ui", Action: id + ".read_ui", Access: extapi.RouteAdminSession, Ungated: true, HTML: true},
		{Method: "POST", Pattern: "/accounts", Action: id + ".create_account", Access: extapi.RouteAdminSession, Ungated: true},
		{Method: "PUT", Pattern: "/config", Action: id + ".write_config", Access: extapi.RouteAdminSession, Ungated: true},
	}
	return s, id, spec
}
