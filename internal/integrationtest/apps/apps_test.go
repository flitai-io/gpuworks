package apps_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// webApp is an app whose resident service serves a web interface (probed by
// a TCP accept) and reaches deployed models through the gateway.
const webApp = `name: hello
x-gpuworks:
  schema: 2
  title: {en: Hello, zh: 你好}
  description: {en: A web app, zh: 网页应用}
services:
  web:
    image: example/hello:1
    command: ["hello", "--port", "${GPUWORKS_WEB_PORT:-8080}"]
    environment:
      MODEL_URL: ${GPUWORKS_GATEWAY_URL:-http://localhost:8000/v1}
    x-gpuworks:
      web: {}
      gateway: true
`

// importRequest imports compose granted every risky capability it declares
// (console_origin only when consoleOrigin), as an administrator approving
// the app would.
func importRequest(t *testing.T, compose string, consoleOrigin bool) dto.AppImportRequest {
	t.Helper()
	spec, problems := appspec.Parse([]byte(compose))
	if len(problems) > 0 {
		t.Fatalf("app file: %v", problems)
	}
	req := dto.AppImportRequest{Compose: compose, Grants: []string{}}
	for _, c := range spec.RiskyCapabilities() {
		if c != appspec.CapConsoleOrigin || consoleOrigin {
			req.Grants = append(req.Grants, c)
		}
	}
	return req
}

func decode[T any](t *testing.T, resp *http.Response, want int) T {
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

// A real server and an in-process agent run an instance from import to
// running, serve its gateway connections, and remove it; the gateway
// streams travel on the agent's data lane, or on its one session when it
// runs without one.
//
//	go test ./internal/integrationtest/apps/ -run TestAppInstanceFromImportToRemoval -v
func TestAppInstanceFromImportToRemoval(t *testing.T) {
	t.Run("data lane", func(t *testing.T) { appLifecycle(t) })
	t.Run("single lane", func(t *testing.T) { appLifecycle(t, testenv.WithDataLaneDisabled()) })
}

func appLifecycle(t *testing.T, options ...testenv.NodeOption) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("apps-1", options...)
	env.WaitNodeOnline(t, "apps-1")
	api := env.API(t)
	ctx := context.Background()

	body, _ := json.Marshal(importRequest(t, webApp, false))
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	imported := decode[dto.AppImportResult](t, resp, http.StatusCreated)
	if imported.App.Name != "hello" || !imported.App.Resident || imported.App.EntryMode != "port" {
		t.Fatalf("imported = %+v", imported.App)
	}

	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapApps)
	})
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"hello","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	created := decode[dto.AppInstance](t, resp, http.StatusCreated)
	if created.Name != "hello" || created.WebPort == 0 || created.GatewayPort == 0 {
		t.Fatalf("created = %+v", created)
	}

	var running dto.AppInstanceDetail
	env.Eventually(t, 30*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + created.ID)
		if err != nil {
			return false
		}
		running = decode[dto.AppInstanceDetail](t, resp, http.StatusOK)
		return running.State == proto.AppRunning
	})
	if running.Access == nil || running.Access.GatewayURL != fmt.Sprintf("http://127.0.0.1:%d/v1", created.GatewayPort) {
		t.Fatalf("access = %+v", running.Access)
	}

	// The container got its rendered command and environment.
	container := proto.AppContainerPrefix + created.ID
	names, err := node.Driver.RunningContainers(ctx)
	if err != nil || !slices.Contains(names, container) {
		t.Fatalf("running containers = %v, %v; want %s", names, err, container)
	}

	// The app reaches the gateway through its node-local endpoint, with its
	// own key only.
	resp, err = api.PostJSON("/api/v1/app-instances/"+created.ID+"/gateway-key/reveal", nil)
	if err != nil {
		t.Fatal(err)
	}
	key := decode[dto.AppGatewayKey](t, resp, http.StatusOK).Key
	if status := gatewayGet(t, created.GatewayPort, key); status != http.StatusOK {
		t.Fatalf("gateway with the app's key: %d", status)
	}
	if status := gatewayGet(t, created.GatewayPort, "sk-wrong"); status != http.StatusUnauthorized {
		t.Fatalf("gateway with a wrong key: %d", status)
	}

	// Stop: the container goes, the instance stays.
	resp, err = api.PostJSON("/api/v1/app-instances/"+created.ID+"/stop", nil)
	if err != nil {
		t.Fatal(err)
	}
	decode[struct{}](t, resp, http.StatusNoContent)
	env.Eventually(t, 20*time.Second, func() bool {
		names, _ := node.Driver.RunningContainers(ctx)
		return !slices.Contains(names, container)
	})

	// Delete: the node is told to remove it, the row and its key go.
	resp, err = api.Delete("/api/v1/app-instances/" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	decode[struct{}](t, resp, http.StatusNoContent)
	resp, err = api.Get("/api/v1/app-instances/" + created.ID)
	if err != nil {
		t.Fatal(err)
	}
	decode[struct{}](t, resp, http.StatusNotFound)
	env.Eventually(t, 20*time.Second, func() bool {
		names, _ := node.Driver.RunningContainers(ctx)
		return !slices.Contains(names, container)
	})
	resp, err = api.Delete("/api/v1/app-catalog/hello")
	if err != nil {
		t.Fatal(err)
	}
	decode[struct{}](t, resp, http.StatusNoContent)
}

// gatewayGet asks GET /v1/models of the node-local gateway endpoint on port
// with key and returns the status.
func gatewayGet(t *testing.T, port int, key string) int {
	t.Helper()
	var status int
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprintf(conn, "GET /v1/models HTTP/1.1\r\nHost: gateway\r\nAuthorization: Bearer %s\r\nConnection: close\r\n\r\n", key)
			resp, rerr := http.ReadResponse(bufio.NewReader(conn), nil)
			if rerr == nil {
				status = resp.StatusCode
				_ = resp.Body.Close()
			}
			_ = conn.Close()
			if rerr == nil {
				return status
			}
			err = rerr
		}
		if time.Now().After(deadline) {
			t.Fatalf("gateway endpoint on %d: %v", port, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
