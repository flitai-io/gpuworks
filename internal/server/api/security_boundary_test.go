package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"gopkg.in/yaml.v3"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestContainerHostAccessLockedByServerConfig(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, admin := roleTestToken(t, st, "admin")
	router := Router(Deps{Store: st, AuthSigner: signer}) // default AllowContainerHostAccess == false

	// Enabling container_host_access through API is refused with actionable error.
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/security/settings", strings.NewReader(`{"container_host_access":true}`))
	req.Header.Set("Authorization", "Bearer "+admin)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorContainerHostAccessLockedByServerConfig) || !strings.Contains(rec.Body.String(), "allow_container_host_access") {
		t.Fatalf("locked patch = %d %s, want 403 %s", rec.Code, rec.Body.String(), messages.ErrorContainerHostAccessLockedByServerConfig)
	}

	// Even if a legacy DB row has container_host_access=true, effective GET reports false
	// while server.yaml's allow_container_host_access is false.
	if err := st.SetSecurityPolicy(store.SecurityPolicy{ContainerHostAccess: true}); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/security/settings", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get = %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		ContainerHostAccess      bool   `json:"container_host_access"`
		AllowContainerHostAccess bool   `json:"allow_container_host_access"`
		WebTermMaxMode           string `json:"webterm_max_mode"`
		ConsoleUpgrade           string `json:"console_upgrade"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ContainerHostAccess || got.AllowContainerHostAccess || got.WebTermMaxMode != serverconfig.WebTermModeHost || got.ConsoleUpgrade != serverconfig.ConsoleUpgradeSignedOnly {
		t.Fatalf("unexpected effective security settings: %+v", got)
	}
}

func TestWebTermMaxModeAndInstantKillSwitch(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node := &store.Node{UUID: "node-term-1", Name: "gpu-1", RuntimeDriver: "docker"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	signer, admin := roleTestToken(t, st, "admin")

	t.Run("container_only_blocks_host_with_clear_error", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			Server:     StaticServerSettings{WebTermMode: serverconfig.WebTermModeContainer},
			NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermContainer} },
			Terminal:   mgr,
			OpenTerminal: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
		})
		// Host terminal refused with actionable code and server.yaml guidance.
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal?target=host", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermRestrictedByServerConfig) || !strings.Contains(rec.Body.String(), "webterm_max_mode") {
			t.Fatalf("host terminal under container mode = %d %s", rec.Code, rec.Body.String())
		}

		// Preflight reports max_mode=container, host_allowed=false, container_allowed=true.
		req = httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal/settings", nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("preflight = %d %s", rec.Code, rec.Body.String())
		}
		var pf map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &pf); err != nil {
			t.Fatal(err)
		}
		if pf["max_mode"] != "container" || pf["host_allowed"] != false || pf["container_allowed"] != true || pf["can_open"] != true || pf["host_reason_code"] != messages.ErrorWebTermRestrictedByServerConfig {
			t.Fatalf("unexpected preflight: %+v", pf)
		}
	})

	t.Run("off_blocks_host_and_container_terminals", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			Server:     StaticServerSettings{WebTermMode: serverconfig.WebTermModeOff},
			NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermContainer} },
			Terminal:   mgr,
			OpenTerminal: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
		})
		for _, target := range []string{"host", "container&ref=ctr-1"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+node.UUID+"/terminal?target="+target, nil)
			req.Header.Set("Authorization", "Bearer "+admin)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermRestrictedByServerConfig) {
				t.Fatalf("terminal target=%s under off = %d %s", target, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("kill_switch_and_admin_disconnect_end_live_sessions", func(t *testing.T) {
		mgr := webterm.New(st.WebTermRepo())
		peerReady := make(chan net.Conn, 2)
		router := Router(Deps{
			Store:      st,
			AuthSigner: signer,
			NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermContainer} },
			Terminal:   mgr,
			OpenTerminal: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				a, b := net.Pipe()
				peerReady <- b
				return a, nil
			},
		})
		srv := httptest.NewServer(router)
		defer srv.Close()

		openLive := func() (*websocket.Conn, net.Conn) {
			t.Helper()
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/nodes/" + node.UUID + "/terminal?target=host"
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
				HTTPHeader: http.Header{"Authorization": {"Bearer " + admin}},
			})
			if err != nil {
				t.Fatalf("dial terminal ws: %v", err)
			}
			peer := <-peerReady
			t.Cleanup(func() { _ = peer.Close(); _ = ws.CloseNow() })
			return ws, peer
		}

		// 1. Turning off kill switch immediately disconnects active session with TERMINAL_DISABLED_BY_POLICY.
		ws1, _ := openLive()
		putReq, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/settings/terminal", strings.NewReader(`{"enabled":false}`))
		putReq.Header.Set("Authorization", "Bearer "+admin)
		resp, err := http.DefaultClient.Do(putReq)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("disable terminal setting = %v %v", resp, err)
		}
		_ = resp.Body.Close()

		readCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		typ, msg, err := ws1.Read(readCtx)
		if err != nil || typ != websocket.MessageText || !strings.Contains(string(msg), messages.ErrorTerminalDisabledByPolicy) {
			t.Fatalf("expected TERMINAL_DISABLED_BY_POLICY exit frame, got typ=%v msg=%q err=%v", typ, string(msg), err)
		}

		// Re-enable terminal and verify manual disconnect endpoint.
		if err := st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true}`); err != nil {
			t.Fatal(err)
		}
		ws2, _ := openLive()
		// Find active session id via list endpoint.
		listReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/terminal/sessions?limit=5", nil)
		listReq.Header.Set("Authorization", "Bearer "+admin)
		listResp, err := http.DefaultClient.Do(listReq)
		if err != nil || listResp.StatusCode != http.StatusOK {
			t.Fatalf("list sessions = %v %v", listResp, err)
		}
		var listBody struct {
			Items []struct {
				ID     uint `json:"id"`
				Active bool `json:"active"`
			} `json:"items"`
		}
		if err := json.NewDecoder(listResp.Body).Decode(&listBody); err != nil {
			t.Fatal(err)
		}
		_ = listResp.Body.Close()
		var activeID uint
		for _, item := range listBody.Items {
			if item.Active {
				activeID = item.ID
				break
			}
		}
		if activeID == 0 {
			t.Fatalf("no active terminal session found: %+v", listBody.Items)
		}
		discReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/v1/terminal/sessions/%d/disconnect", srv.URL, activeID), nil)
		discReq.Header.Set("Authorization", "Bearer "+admin)
		discResp, err := http.DefaultClient.Do(discReq)
		if err != nil || discResp.StatusCode != http.StatusOK {
			t.Fatalf("disconnect = %v %v", discResp, err)
		}
		_ = discResp.Body.Close()

		readCtx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel2()
		typ, msg, err = ws2.Read(readCtx2)
		if err != nil || typ != websocket.MessageText || !strings.Contains(string(msg), messages.ErrorTerminalDisconnectedByAdmin) {
			t.Fatalf("expected TERMINAL_DISCONNECTED_BY_ADMIN exit frame, got typ=%v msg=%q err=%v", typ, string(msg), err)
		}
	})
}

func TestConsoleUpgradeOffBlockedWithGuidance(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, admin := roleTestToken(t, st, "admin")
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		Server:     StaticServerSettings{ConsoleUpgradeMode: serverconfig.ConsoleUpgradeOff},
	})
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/updates/server", `{}`},
		{"/api/v1/updates/server/upload", `not-a-tar`},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorConsoleUpgradeDisabledByServerConfig) || !strings.Contains(rec.Body.String(), "console_upgrade") {
			t.Fatalf("POST %s under console_upgrade=off = %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestUntrustedUserTemplateBlockedByServerConfig(t *testing.T) {
	h, st := automaticPlacementFixture(t)
	// Default server config: allow_container_host_access == false.
	h.d.Server = StaticServerSettings{}

	seedSpec := func(id, source, dockerArg string) uint {
		t.Helper()
		model := store.InferenceModel{
			ModelID:      id,
			DisplayTitle: id,
			Source:       source,
			Specs: []store.InferenceSpecRow{{
				Name:          "default",
				Source:        source,
				Engine:        "vllm",
				Scenario:      "throughput",
				Image:         "example/vllm:test",
				Quantization:  "bf16",
				WeightBytes:   1 << 30,
				WeightSources: `[{"provider":"huggingface","repo_id":"` + id + `","revision":"main"}]`,
				GPUs:          `{"vendor":"nvidia"}`,
				Args:          `[]`,
				DockerArgs:    fmt.Sprintf(`[%q]`, dockerArg),
			}},
		}
		if err := st.DB().Create(&model).Error; err != nil {
			t.Fatal(err)
		}
		return model.ID
	}

	userTplID := seedSpec("custom/priv-model", "user", "--privileged")
	upstreamTplID := seedSpec("builtin/trusted-model", "upstream", "--ipc=host")

	post := func(name string, templateID uint) (int, map[string]any) {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"served_name":%q,"engine":"vllm","image":"example/vllm:test","node_uuid":"auto-big","quick_params":{},"template_id":%d,"template_spec_name":"default"}`, name, name, templateID)
		rec := httptest.NewRecorder()
		h.createDeployment(rec, asDeploymentCaller(httptest.NewRequest(http.MethodPost, "/api/v1/deployments", strings.NewReader(body))))
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("body is not JSON: %s", rec.Body)
		}
		return rec.Code, out
	}

	// Custom user template introducing --privileged is refused under allow_container_host_access: false.
	code, out := post("blocked-user-tpl", userTplID)
	params, _ := out["params"].(map[string]any)
	if code != http.StatusBadRequest || out["code"] != messages.ErrorDockerArgHostAccessRefused || params["locked_by"] != "server_config" || !strings.Contains(fmt.Sprint(out["error"]), "allow_container_host_access") {
		t.Fatalf("user template create = %d %v, want 400 %s with locked_by=server_config", code, out, messages.ErrorDockerArgHostAccessRefused)
	}

	// Built-in upstream template with --ipc=host remains unaffected.
	code, out = post("allowed-upstream-tpl", upstreamTplID)
	if code != http.StatusCreated {
		t.Fatalf("upstream template create = %d %v, want 201", code, out)
	}
}

func TestUnsignedOfficialCatalogUploadBlockedByServerConfig(t *testing.T) {
	run := newOfficialCatalogRun(t)

	// An unmodified republished official catalog succeeds even when allow_container_host_access is false.
	cleanArchive, _ := republishedCatalog(t)
	rec := run.do(http.MethodPost, "/api/v1/inference-templates/official", cleanArchive)
	if rec.Code != http.StatusOK {
		t.Fatalf("clean official upload = %d %s, want 200", rec.Code, rec.Body.String())
	}

	// An uploaded catalog that introduces a new --privileged docker_arg is refused under allow_container_host_access: false.
	injected := false
	tamperedArchive, _ := editedCatalog(t, func(name string, data []byte) []byte {
		if injected || !strings.HasSuffix(name, "/model.yaml") {
			return data
		}
		var doc map[string]any
		if err := yaml.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		specs, ok := doc["specs"].([]any)
		if !ok || len(specs) == 0 {
			return data
		}
		first, ok := specs[0].(map[string]any)
		if !ok {
			return data
		}
		first["docker_args"] = []string{"--privileged"}
		injected = true
		out, err := yaml.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return out
	})
	if !injected {
		t.Fatal("failed to inject --privileged into any model.yaml")
	}

	rec = run.do(http.MethodPost, "/api/v1/inference-templates/official", tamperedArchive)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorContainerHostAccessLockedByServerConfig) || !strings.Contains(rec.Body.String(), "allow_container_host_access") {
		t.Fatalf("tampered official upload under default ceiling = %d %s, want 403 %s", rec.Code, rec.Body.String(), messages.ErrorContainerHostAccessLockedByServerConfig)
	}

	// Once allow_container_host_access: true is set in server.yaml, the same upload is allowed.
	run.deps.Server = StaticServerSettings{ContainerHostAccessAllow: true}
	run.router = Router(run.deps)
	rec = run.do(http.MethodPost, "/api/v1/inference-templates/official", tamperedArchive)
	if rec.Code != http.StatusOK {
		t.Fatalf("tampered official upload with allow_container_host_access=true = %d %s, want 200", rec.Code, rec.Body.String())
	}
}
