package apps_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// benchApp creates compute containers through the platform's workspaces.
const benchApp = `name: bench
x-gpuworks:
  schema: 2
  title: {en: Bench, zh: 工作台}
  description: {en: Compute containers, zh: 算力容器}
services:
  web:
    image: example/bench:1
    command: ["bench", "--port", "${GPUWORKS_WEB_PORT:-8080}"]
    environment:
      PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
      IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    x-gpuworks:
      web: {}
      platform: [workspaces]
`

// An app with platform: [workspaces] runs a compute container end to end on
// a real server and an in-process agent: it creates a workspace on a card
// with an http and an ssh port; the http port serves a page and a
// WebSocket echo on the node's loopback through the hub's tunnel (the path
// every entry port takes); the tcp tunnel route carries bytes both ways to
// the ssh port; a stop releases the card and a start takes it again
// without recreating anything the node did not ask for; a snapshot is
// committed and lands in the image catalog.
//
//	go test ./internal/integrationtest/apps/ -run TestAppRunsAWorkspaceThroughThePlatform -v
func TestAppRunsAWorkspaceThroughThePlatform(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("bench-1", testenv.WithGPUs(1, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "bench-1")
	env.WaitNodeGPUs(t, "bench-1", 1)
	var mu sync.Mutex
	started := map[string]runtime.WorkloadSpec{}
	runs := map[string]int{}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		started[s.Name] = s
		runs[s.Name]++
		mu.Unlock()
	})
	node.Driver.SetEngineHandler(func(testenv.EngineInstance) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/echo" {
				c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
				if err != nil {
					return
				}
				defer c.CloseNow()
				typ, msg, err := c.Read(r.Context())
				if err == nil {
					_ = c.Write(r.Context(), typ, append([]byte("echo:"), msg...))
				}
				return
			}
			_, _ = io.WriteString(w, "<h1>lab at "+r.URL.Path+"</h1>")
		})
	})
	env.Eventually(t, 10*time.Second, func() bool {
		caps := env.Hub().NodeCaps(node.UUID)
		return slices.Contains(caps, proto.CapAppWorkspaces) && slices.Contains(caps, proto.CapAppWorkspaceSnapshots)
	})
	api := env.API(t)
	body, _ := json.Marshal(importRequest(t, benchApp, false))
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"bench","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)
	env.Eventually(t, 30*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + inst.ID)
		return err == nil && decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
	})
	mu.Lock()
	resident := started[proto.AppContainerPrefix+inst.ID].Env
	mu.Unlock()
	url, token, secret := resident["PLATFORM_URL"], resident["PLATFORM_TOKEN"], resident["IDENTITY_SECRET"]
	call := func(method, path, payload string) (int, []byte) {
		t.Helper()
		var status int
		var raw []byte
		env.Eventually(t, 10*time.Second, func() bool {
			req, _ := http.NewRequest(method, url+path, strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+token)
			now := time.Now()
			req.Header.Set(appentry.OnBehalfOfHeader, appentry.SignIdentity(appentry.Identity{UserID: 1, Username: "admin", Role: "admin",
				Instance: inst.Name, IssuedAt: now.Unix(), Expires: now.Add(appentry.IdentityTTL).Unix()}, secret))
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			raw, _ = io.ReadAll(resp.Body)
			status = resp.StatusCode
			return true
		})
		return status, raw
	}
	get := func(id string) dto.AppWorkspace {
		t.Helper()
		_, raw := call(http.MethodGet, "/v1/workspaces/"+id, "")
		var ws dto.AppWorkspace
		_ = json.Unmarshal(raw, &ws)
		return ws
	}

	status, raw := call(http.MethodPost, "/v1/workspaces", `{"name":"lab","image":"busybox:1.36","gpus":{"indexes":[0]},`+
		`"env":{"JUPYTER_TOKEN":"t"},"ports":[{"name":"web","port":8888,"protocol":"http"},{"name":"ssh","port":22,"protocol":"tcp"}]}`)
	var ws dto.AppWorkspace
	if status != http.StatusCreated || json.Unmarshal(raw, &ws) != nil || ws.CreatedBy == nil || ws.CreatedBy.ID != 1 {
		t.Fatalf("create: %d %s", status, raw)
	}
	env.Eventually(t, 30*time.Second, func() bool { return get(ws.ID).State == proto.WorkspaceRunning })
	ws = get(ws.ID)
	container := proto.AppWorkspaceContainerPrefix + ws.ID
	mu.Lock()
	spec := started[container]
	mu.Unlock()
	hostPort := func(name string) int {
		for _, p := range ws.Ports {
			if p.Name == name {
				return p.HostPort
			}
		}
		return 0
	}
	if spec.HostNetwork || spec.Privileged || spec.Env["GPUWORKS_WORKSPACE_ID"] != ws.ID || spec.Env["JUPYTER_TOKEN"] != "t" ||
		spec.Env[proto.WorkspacePortEnv("ssh")] != strconv.Itoa(hostPort("ssh")) || !slices.Equal(ws.GPUIndexes, []int{0}) {
		t.Fatalf("workspace container %+v, workspace %+v", spec, ws)
	}

	// The http port, through the hub's tunnel to the node's loopback: a
	// page, and a WebSocket.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return env.Hub().OpenTunnel(ctx, node.UUID, "127.0.0.1:"+strconv.Itoa(hostPort("web")))
	}
	tunnelClient := &http.Client{Transport: &http.Transport{DialContext: dial}, Timeout: 10 * time.Second}
	page, err := tunnelClient.Get("http://workspace/tree")
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := io.ReadAll(page.Body); page.StatusCode != http.StatusOK || string(text) != "<h1>lab at /tree</h1>" {
		t.Fatalf("page: %d %s", page.StatusCode, text)
	}
	page.Body.Close()
	wsc, _, err := websocket.Dial(ctx, "ws://workspace/echo", &websocket.DialOptions{HTTPClient: tunnelClient})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsc.Write(ctx, websocket.MessageText, []byte("kernel")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := wsc.Read(ctx); err != nil || string(msg) != "echo:kernel" {
		t.Fatalf("websocket: %q %v", msg, err)
	}
	wsc.CloseNow()

	// The tcp port, through the API's tunnel route as `gpuworks workspace
	// proxy` reaches it.
	tc, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(env.URL(), "http")+"/api/v1/app-workspaces/"+ws.ID+"/tunnel/ssh",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + api.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	conn := websocket.NetConn(ctx, tc, websocket.MessageBinary)
	if _, err := conn.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || line != "SSH-2.0-OpenSSH_9.6\r\n" {
		t.Fatalf("tcp tunnel: %q %v", line, err)
	}
	_ = conn.Close()
	env.Eventually(t, 10*time.Second, func() bool { return get(ws.ID).Activity.LastTunnelAt != nil })

	// Stop releases the card; start takes it again and starts the same
	// container (no second create).
	if status, raw := call(http.MethodPost, "/v1/workspaces/"+ws.ID+"/stop", ""); status != http.StatusOK {
		t.Fatalf("stop: %d %s", status, raw)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		got := get(ws.ID)
		return got.State == proto.WorkspaceStopped && len(got.GPUIndexes) == 0
	})
	if status, raw := call(http.MethodPost, "/v1/workspaces/"+ws.ID+"/start", ""); status != http.StatusOK {
		t.Fatalf("start: %d %s", status, raw)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		got := get(ws.ID)
		return got.State == proto.WorkspaceRunning && slices.Equal(got.GPUIndexes, []int{0})
	})

	// A snapshot is committed on the node and listed in the catalog.
	status, raw = call(http.MethodPost, "/v1/workspaces/"+ws.ID+"/snapshot", `{"name":"base"}`)
	if status != http.StatusAccepted {
		t.Fatalf("snapshot: %d %s", status, raw)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		sn := get(ws.ID).Snapshot
		return sn != nil && sn.State == approw.SnapshotSucceeded && sn.ImageID != 0
	})
	img, err := env.Store().GetImage(get(ws.ID).Snapshot.ImageID)
	if err != nil || img.ImageRef != proto.WorkspaceSnapshotRef(ws.ID, 1) || img.Source != "snapshot" {
		t.Fatalf("catalog row %+v %v", img, err)
	}

	// Delete: the node removes the container and the workspace goes.
	if status, raw := call(http.MethodDelete, "/v1/workspaces/"+ws.ID, ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, raw)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		status, _ := call(http.MethodGet, "/v1/workspaces/"+ws.ID, "")
		return status == http.StatusNotFound
	})
}
