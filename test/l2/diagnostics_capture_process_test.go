//go:build multiproc

package l2

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/integrationtest/fleet"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// The shipped server and agent exercise the rolling read wire and the manual
// session wire. A separate fake engine serves ordinary chat through the real
// gateway so the downloaded archives contain actual captured exchanges.
func TestDiagnosticsRollingAndManualCaptureAcrossProcesses(t *testing.T) {
	h := newStreamHarness(t)
	call := func(method, path string, body any, status int) []byte {
		t.Helper()
		var wire []byte
		if body != nil {
			var err error
			wire, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		resp, data := authedDo(t, method, h.base, h.adminToken, path, wire)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: HTTP %d: %.300s", method, path, resp.StatusCode, data)
		}
		return data
	}
	const policyURL = "/api/v1/diagnostics/background-policy"
	var policy dto.BackgroundDebugPolicy
	if err := json.Unmarshal(call(http.MethodGet, policyURL, nil, 200), &policy); err != nil {
		t.Fatal(err)
	}
	if !policy.Enabled || policy.RetentionMinutes != 60 || policy.ServerMaxMiB != 100 || policy.AgentMaxMiB != 30 {
		t.Fatalf("initial recording policy: %+v", policy)
	}
	client, err := fleet.Login(h.base, "admin", "multiproc-password")
	if err != nil {
		t.Fatal(err)
	}
	engine, err := client.CreateNode("diagnostics-engine")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	modelDir := filepath.Join(root, "model")
	startFleetGroup(t, buildBinary(t, "./test/l2/cmd/fleet-host"), h.base, root, modelDir, "", []fleetRosterEntry{{Name: "diagnostics-engine", UUID: engine.UUID, Token: engine.Token}})
	waitNodeWithCards(t, h.base, h.adminToken, engine.UUID)
	modelID, err := client.RegisterLocalModel(engine.UUID, modelDir, "qwen3-diagnostics")
	if err != nil {
		t.Fatal(err)
	}
	var deployment struct {
		ID uint `json:"id"`
	}
	wire := call(http.MethodPost, "/api/v1/deployments", map[string]any{"model_id": modelID, "node_uuid": engine.UUID, "served_name": "diagnostics-engine", "quick_params": map[string]any{"max_model_len": 512}}, 201)
	if err := json.Unmarshal(wire, &deployment); err != nil || deployment.ID == 0 {
		t.Fatalf("deployment: %s", wire)
	}
	waitGatewayInstancesRunning(t, client, 1, 5*time.Minute)
	key := apiKey(t, h.base, h.adminToken, "diagnostics-e2e")
	chat := func(prompt string) string {
		t.Helper()
		data, err := json.Marshal(map[string]any{"model": "diagnostics-engine", "messages": []map[string]string{{"role": "user", "content": prompt}}})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, h.base+"/v1/chat/completions", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var reply struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil || resp.StatusCode != http.StatusOK || len(reply.Choices) != 1 || reply.Choices[0].Message.Content == "" {
			t.Fatalf("chat HTTP %d, response %+v, %v", resp.StatusCode, reply, err)
		}
		return reply.Choices[0].Message.Content
	}
	archive := func(blob []byte) map[string]string {
		t.Helper()
		gz, err := gzip.NewReader(bytes.NewReader(blob))
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		out := map[string]string{}
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				return out
			}
			if err != nil {
				t.Fatal(err)
			}
			_, name, _ := strings.Cut(hdr.Name, "/")
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			out[name] = string(data)
		}
	}
	bundle := func(body map[string]any) map[string]string {
		t.Helper()
		body["doctor"] = false
		var b dto.DiagnosticsBundle
		if err := json.Unmarshal(call(http.MethodPost, "/api/v1/diagnostics/bundles", body, 202), &b); err != nil {
			t.Fatal(err)
		}
		url := "/api/v1/diagnostics/bundles/" + b.ID
		end := time.Now().Add(time.Minute)
		for b.State == "running" && time.Now().Before(end) {
			time.Sleep(100 * time.Millisecond)
			if err := json.Unmarshal(call(http.MethodGet, url, nil, 200), &b); err != nil {
				t.Fatal(err)
			}
		}
		if b.State != "ready" {
			t.Fatalf("bundle: %+v", b)
		}
		return archive(call(http.MethodGet, url+"/download", nil, 200))
	}
	doctor := func() {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, h.base+"/api/v1/nodes/"+h.node.UUID+"/doctor", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+h.adminToken)
		req.Header.Set("Content-Type", "application/json")
		// Let the server's two-minute doctor RPC finish before the client times out.
		resp, err := (&http.Client{Timeout: 2*time.Minute + 10*time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			data, _ := io.ReadAll(resp.Body)
			t.Fatalf("node doctor HTTP %d: %.300s", resp.StatusCode, data)
		}
	}
	doctor()
	selected := bundle(map[string]any{"node_uuids": []string{h.node.UUID}})
	agentDebug := "nodes/" + h.node.UUID + "/debug/rolling.log"
	if !strings.Contains(selected[agentDebug], "collecting host sysinfo") {
		t.Fatalf("agent DEBUG missing before any manual session: %s", selected["manifest.json"])
	}
	t.Logf("default policy retained %d Agent DEBUG bytes before any manual session", len(selected[agentDebug]))
	ids := []uint{deployment.ID}
	requestScope := func() []uint {
		t.Helper()
		end := time.Now().UTC()
		url := "/api/v1/diagnostics/request-scope?from=" + end.Add(-time.Hour).Format(time.RFC3339Nano) + "&to=" + end.Format(time.RFC3339Nano)
		var scope dto.DiagnosticsRequestScope
		if err := json.Unmarshal(call(http.MethodGet, url, nil, 200), &scope); err != nil {
			t.Fatal(err)
		}
		return scope.DeploymentIDs
	}
	reply := chat("private-before-session")
	if got := requestScope(); len(got) != 0 {
		t.Fatalf("background retention reported request bodies for %v", got)
	}
	pre := bundle(map[string]any{"deployment_ids": ids, "node_uuids": []string{}, "include_request_bodies": true})
	for name, body := range pre {
		if strings.Contains(name, "/requests/") || strings.Contains(body, "private-before-session") || strings.Contains(body, reply) {
			t.Fatalf("background retention captured a prompt in %s", name)
		}
	}
	const sessionURL = "/api/v1/diagnostics/debug-session"
	var session dto.DebugSessionState
	wire = call(http.MethodPost, sessionURL, map[string]any{"node_uuids": []string{h.node.UUID}, "deployment_ids": ids}, 201)
	if err := json.Unmarshal(wire, &session); err != nil || session.Session == nil || len(session.Session.Nodes) != 1 || session.Session.Nodes[0].UUID != h.node.UUID || session.Session.Nodes[0].State != "collecting" {
		t.Fatalf("explicit manual node: %s", wire)
	}
	chat("private-during-session")
	scoped := bundle(map[string]any{"deployment_ids": ids, "node_uuids": []string{}})
	if !strings.Contains(scoped["debug/rolling/server.log"], "proxy response body copied") {
		t.Fatalf("rolling gateway record: %s", scoped["manifest.json"])
	}
	for name, data := range scoped {
		if strings.HasPrefix(name, "nodes/") || strings.Contains(name, "/requests/") || strings.Contains(data, "private-during-session") || strings.Contains(data, reply) {
			t.Fatalf("unselected node or raw request in ordinary bundle: %s", name)
		}
	}
	t.Logf("deployment-only bundle retained %d Server DEBUG bytes", len(scoped["debug/rolling/server.log"]))
	call(http.MethodPut, policyURL, map[string]any{"enabled": false, "retention_minutes": 60, "server_max_mib": 100, "agent_max_mib": 30}, 200)
	doctor()
	chat("private-after-background-disable")
	call(http.MethodDelete, sessionURL, nil, 200)
	sid := session.Session.ID
	manual := archive(call(http.MethodGet, sessionURL+"/"+sid+"/download", nil, 200))
	assertRaw := func(files map[string]string) {
		t.Helper()
		seen := map[string]int{}
		prefix := "debug/" + sid + "/requests/"
		for name, data := range files {
			if strings.Contains(name, "/requests/") && !strings.HasPrefix(name, prefix) {
				t.Fatalf("unexpected request file %s", name)
			}
			if strings.Contains(data, "private-before-session") || strings.Contains(data, "private-after-session") {
				t.Fatalf("request outside manual capture leaked into %s", name)
			}
			if strings.Contains(data, reply) != strings.HasPrefix(name, prefix) {
				t.Fatalf("expected reply only in captured exchanges, file %s", name)
			}
			for _, prompt := range []string{"private-during-session", "private-after-background-disable"} {
				if strings.Contains(data, prompt) {
					if !strings.HasPrefix(name, prefix) {
						t.Fatalf("raw exchange in technical log %s", name)
					}
					seen[prompt]++
				}
			}
		}
		if seen["private-during-session"] != 1 || seen["private-after-background-disable"] != 1 {
			t.Fatalf("manual session exchanges missing or duplicated: %v", seen)
		}
	}
	if !strings.Contains(manual["nodes/"+h.node.UUID+"/debug/"+sid+".log"], "collecting host sysinfo") {
		t.Fatal("manual agent stopped recording when global policy turned off")
	}
	for name := range manual {
		if strings.Contains(name, "/rolling") || strings.HasSuffix(name, "/agent.log") {
			t.Fatalf("unrelated %s in session archive", name)
		}
	}
	assertRaw(manual)
	chat("private-after-session")
	if got := requestScope(); len(got) != 1 || got[0] != deployment.ID {
		t.Fatalf("reported request scope %v, want deployment %d", got, deployment.ID)
	}
	export := bundle(map[string]any{"deployment_ids": ids, "node_uuids": []string{}, "include_request_bodies": true})
	assertRaw(export)
	if !strings.Contains(export["debug/rolling/server.log"], "proxy response body copied") {
		t.Fatalf("stopping background recording lost retained history: %s", export["manifest.json"])
	}
}
