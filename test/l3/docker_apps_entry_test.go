//go:build docker

package l3

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// entryBase is the path the entry serves the app below (GPUWORKS_BASE_PATH).
const entryBase = "/app/l3fake"

// entryAppCompose is the app the case imports: a resident service of the
// fake-app image that works below the base path the platform gives it, binds a
// read-write instance directory and a read-only one of the app, and reaches
// the model gateway.
const entryAppCompose = `name: l3fake
x-gpuworks:
  schema: 2
  title: {en: L3 fake app, zh: L3 假应用}
  description: {en: A container for the L3 cases, zh: L3 用例的容器}
  data: {prefer: local, allow_local: true}
services:
  web:
    image: %s
    command: ["--port", "${GPUWORKS_WEB_PORT:-8080}", "--base", "${GPUWORKS_BASE_PATH:-/}", "--data", "/data/instance"]
    environment:
      IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    volumes:
      - ${GPUWORKS_INSTANCE_DATA:-./instance}:/data/instance
      - ${GPUWORKS_APP_DATA:-./app}/shared:/data/shared:ro
    x-gpuworks:
      web: {base_path: true}
      gateway: true
`

func decodeAs[T any](t *testing.T, resp *http.Response, want int) T {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("status %d, want %d: %s", resp.StatusCode, want, raw)
	}
	var out T
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
	}
	return out
}

// A real server and a real docker node run a resident app from import to
// removal, and its web interface is reached the way a browser does: through
// the server's /app/<name>/ entry and the agent's tunnel to the container's
// web port on the node, with the console's session cookie kept from the app
// and a signed identity for it; the app reaches the server's /v1 gateway
// through the node-local endpoint with its own key; the data directories are
// bound from a local storage (the read-only one created by the agent); stop,
// start and removal reach the real container.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppWebReachableThroughTheServerEntry -v
func TestDockerAppWebReachableThroughTheServerEntry(t *testing.T) {
	requireDocker(t)
	image := buildFakeAppImage(t)
	storageDir := scratchDir(t, "gwapps-l3-entry-", true)

	env := testenv.New(t)
	env.UseAppPorts()
	// The agent shares the daemon with whatever else runs on it; its sweeps
	// act only on the app containers of this server's instances.
	owned := func(name string) bool {
		id, ok := strings.CutPrefix(name, proto.AppContainerPrefix)
		if !ok {
			return false
		}
		_, err := env.Store().AppInstanceByID(id)
		return err == nil
	}
	node := env.AddNode("apps-docker", testenv.WithDriver(&ownedDocker{Driver: dockerdrv.New(), owned: owned}))
	env.WaitNodeOnline(t, "apps-docker")
	env.Eventually(t, 15*time.Second, func() bool {
		for _, c := range env.Hub().NodeCaps(node.UUID) {
			if c == proto.CapApps {
				return true
			}
		}
		return false
	})
	api := env.API(t)
	t.Cleanup(func() {
		if keepOnFailure(t) {
			t.Log("GPUWORKS_KEEP_ON_FAILURE=1: keeping app containers")
			return
		}
		rows, _ := env.Store().ListAppInstances()
		for _, row := range rows {
			removeContainer(proto.AppContainerPrefix + row.ID)
		}
	})

	body, _ := json.Marshal(map[string]any{"name": "apps-l3-local", "type": "local", "path": storageDir, "enabled": true, "all_nodes": true})
	resp, err := api.PostJSON("/api/v1/storages", body)
	if err != nil {
		t.Fatal(err)
	}
	var storage struct{ ID uint }
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create storage: %d %s", resp.StatusCode, raw)
	}
	_ = json.NewDecoder(resp.Body).Decode(&storage)
	resp.Body.Close()
	nodeRow, err := env.Store().NodeByUUID(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		states, _ := env.Store().StorageNodeStates(storage.ID)
		for _, s := range states {
			if s.NodeID == nodeRow.ID && s.State == proto.StorageStateReady && s.Writable {
				return true
			}
		}
		return false
	})

	body, _ = json.Marshal(dto.AppImportRequest{Compose: fmt.Sprintf(entryAppCompose, image), Grants: []string{"console_origin", "gateway"}})
	resp, err = api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	imported := decodeAs[dto.AppImportResult](t, resp, http.StatusCreated)
	if imported.App.EntryMode != "path" || !imported.App.Gateway {
		t.Fatalf("imported = %+v", imported.App)
	}
	body, _ = json.Marshal(map[string]any{"app": "l3fake", "node_uuid": node.UUID, "storage_id": storage.ID})
	resp, err = api.PostJSON("/api/v1/app-instances", body)
	if err != nil {
		t.Fatal(err)
	}
	app := decodeAs[dto.AppInstance](t, resp, http.StatusCreated)
	if app.EntryPath != "/app/l3fake/" || app.WebPort == 0 || app.GatewayPort == 0 {
		t.Fatalf("created = %+v", app)
	}
	container := proto.AppContainerPrefix + app.ID

	detail := func() dto.AppInstanceDetail {
		resp, err := api.Get("/api/v1/app-instances/" + app.ID)
		if err != nil {
			t.Fatal(err)
		}
		return decodeAs[dto.AppInstanceDetail](t, resp, http.StatusOK)
	}
	waitState := func(state string, gen int64) {
		t.Helper()
		var last dto.AppInstanceDetail
		ok := env.EventuallyNoFail(90*time.Second, func() bool {
			last = detail()
			return last.State == state && last.Generation >= gen
		})
		if !ok {
			t.Fatalf("the app did not reach %s at generation %d: %+v", state, gen, last.AppInstance)
		}
	}
	waitState(proto.AppRunning, 1)

	// The console's login sets the session cookie a browser sends to /app/.
	login, err := http.Post(env.URL()+"/api/v1/auth/login", "application/json",
		bytes.NewBufferString(`{"username":"admin","password":"`+testenv.AdminPassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	var session *http.Cookie
	for _, c := range login.Cookies() {
		if c.Name == "gpuworks_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("login set no session cookie: %v", login.Cookies())
	}
	get := func(path string, cookies ...*http.Cookie) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, env.URL()+path, nil)
		req.Header.Set("Accept", "text/html")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, string(raw)
	}

	t.Run("container_in_the_host_network_with_the_data_directories_bound", func(t *testing.T) {
		info := inspectContainer(t, container)
		if !info.State.Running || info.HostConfig.NetworkMode != "host" || info.Config.Labels["ai.gpuworks.app-id"] != app.ID {
			t.Fatalf("container = %+v", info)
		}
		base := filepath.Join(storageDir, filepath.FromSlash(proto.AppDataRel("l3fake")))
		real, err := filepath.EvalSymlinks(base)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{
			filepath.Join(real, app.ID):   true,  // read-write
			filepath.Join(real, "shared"): false, // read-only, created by the agent
		}
		for _, m := range info.Mounts {
			if rw, ok := want[m.Source]; ok && rw == m.RW {
				delete(want, m.Source)
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing mounts %v in %+v", want, info.Mounts)
		}
		if _, err := os.Stat(filepath.Join(real, app.ID, "fake-app.marker")); err != nil {
			t.Fatalf("the app did not write into its instance directory: %v", err)
		}
		if got := appCall(t, app.WebPort, entryBase+"/write?dir="+q("/data/shared")); got.OK == nil || *got.OK {
			t.Fatalf("write into the read-only directory = %+v", got)
		}
	})

	t.Run("entry_serves_the_app_below_its_path_for_a_logged_in_user", func(t *testing.T) {
		resp, _ := get("/app/l3fake/")
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=") {
			t.Fatalf("without a session: %d %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		resp, page := get("/app/l3fake/board", session, &http.Cookie{Name: "board_view", Value: "grid"})
		if resp.StatusCode != http.StatusOK || !strings.Contains(page, "fake-app page path=/app/l3fake/board") {
			t.Fatalf("app page: %d %s", resp.StatusCode, page)
		}
		// The app saw its own cookie and not the console's session.
		if !strings.Contains(page, "cookies=[board_view=grid]") || strings.Contains(page, "gpuworks_session") {
			t.Fatalf("cookies the app saw: %s", page)
		}
		// The identity it was sent verifies with the secret it started with.
		secret := appEnvAt(t, app.WebPort, entryBase)["IDENTITY_SECRET"]
		start := strings.Index(page, "identity=[")
		if len(secret) != 64 || start < 0 {
			t.Fatalf("identity secret %q, page %s", secret, page)
		}
		header := page[start+len("identity=["):]
		header = header[:strings.Index(header, "]")]
		identity, err := appentry.VerifyIdentity(header, secret, time.Now())
		if err != nil || identity.Username != "admin" || identity.Role != "admin" || identity.Instance != "l3fake" {
			t.Fatalf("identity %+v, %v", identity, err)
		}
	})

	t.Run("the_app_reaches_the_servers_gateway_with_its_own_key", func(t *testing.T) {
		resp, err := api.PostJSON("/api/v1/app-instances/"+app.ID+"/gateway-key/reveal", nil)
		if err != nil {
			t.Fatal(err)
		}
		key := decodeAs[dto.AppGatewayKey](t, resp, http.StatusOK).Key
		if key == "" {
			t.Fatal("no gateway key")
		}
		settings := appEnvAt(t, app.WebPort, entryBase)
		if settings["OPENAI_API_KEY"] != key || settings["OPENAI_BASE_URL"] != fmt.Sprintf("http://127.0.0.1:%d/v1", app.GatewayPort) {
			t.Fatalf("the app's gateway settings = %q %q", settings["OPENAI_BASE_URL"], settings["OPENAI_API_KEY"])
		}
		got := appCall(t, app.WebPort, entryBase+"/gateway/get?path="+q("/models"))
		if got.Status != http.StatusOK || !strings.Contains(got.Body, `"object":"list"`) {
			t.Fatalf("models through the node-local gateway = %+v", got)
		}
		got = appCall(t, app.WebPort, entryBase+"/gateway/get?path="+q("/models")+"&key=gpw-wrong")
		if got.Status != http.StatusUnauthorized {
			t.Fatalf("models with a wrong key = %+v", got)
		}
	})

	t.Run("stop_start_and_removal_reach_the_container", func(t *testing.T) {
		resp, err := api.PostJSON("/api/v1/app-instances/"+app.ID+"/stop", nil)
		if err != nil {
			t.Fatal(err)
		}
		decodeAs[struct{}](t, resp, http.StatusNoContent)
		waitState(proto.AppStopped, 1)
		if containerExists(container) {
			t.Fatal("the stopped app's container is still there")
		}
		if resp, body := get("/app/l3fake/board", session); resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "not running") {
			t.Fatalf("entry of a stopped app = %d %s, want 503 saying it is not running", resp.StatusCode, body)
		}

		resp, err = api.PostJSON("/api/v1/app-instances/"+app.ID+"/start", nil)
		if err != nil {
			t.Fatal(err)
		}
		decodeAs[struct{}](t, resp, http.StatusNoContent)
		waitState(proto.AppRunning, 2)
		env.Eventually(t, 30*time.Second, func() bool {
			resp, page := get("/app/l3fake/board", session)
			return resp.StatusCode == http.StatusOK && strings.Contains(page, "fake-app page")
		})

		resp, err = api.Delete("/api/v1/app-instances/" + app.ID)
		if err != nil {
			t.Fatal(err)
		}
		decodeAs[struct{}](t, resp, http.StatusNoContent)
		env.Eventually(t, 60*time.Second, func() bool { return !containerExists(container) })
		if resp, body := get("/app/l3fake/board", session); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("entry of a removed app = %d %s, want 404", resp.StatusCode, body)
		}
		if _, err := os.Stat(filepath.Join(storageDir, filepath.FromSlash(proto.AppDataRel("l3fake")), app.ID, "fake-app.marker")); err != nil {
			t.Fatalf("the instance data was removed with the instance: %v", err)
		}
	})
}
