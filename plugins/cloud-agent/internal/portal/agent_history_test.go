package portal

import (
	"context"
	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type historyRuntime struct {
	cubesandbox.Provider
	output  string
	command string
}

func (h *historyRuntime) Observe(_ context.Context, scope cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{ID: id, OwnerID: scope.OwnerID, WorkspaceID: scope.WorkspaceID, AgentKind: "openclaw", StorageKind: store.StoragePVC, Known: true, Running: true}, nil
}
func (h *historyRuntime) Exec(_ context.Context, _ cubesandbox.Scope, _ string, r cubesandbox.ExecRequest) (cubesandbox.ExecResult, error) {
	h.command = r.Command
	return cubesandbox.ExecResult{Stdout: h.output}, nil
}
func TestNativeHistoryNeverSubstitutesPortalProjection(t *testing.T) {
	db, e := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.DB.Close()
	ctx := context.Background()
	u := store.User{ID: "owner", Email: "native@test", PasswordHash: []byte("hash")}
	if e = db.CreateUser(ctx, u); e != nil {
		t.Fatal(e)
	}
	if e = db.CreateWorkspace(ctx, store.Workspace{ID: "workspace", UserID: u.ID, DeploymentID: "deployment"}); e != nil {
		t.Fatal(e)
	}
	if e = db.AddMessage(ctx, "workspace", "user", "portal-only"); e != nil {
		t.Fatal(e)
	}
	if e = db.SaveLease(ctx, store.Lease{WorkspaceID: "workspace", SandboxID: "sandbox", OperationID: "operation", State: "running", BrokerExpiresAt: time.Now().Add(time.Hour).Unix()}); e != nil {
		t.Fatal(e)
	}
	runtime := &historyRuntime{output: `{"sessionKey":"agent:main:workspace","messages":[{"role":"user","content":[{"type":"text","text":"native-only"}]}]}`}
	if e = db.NewSession(ctx, auth.Hash("cookie"), u.ID, time.Now().Add(time.Hour).Unix()); e != nil {
		t.Fatal(e)
	}
	s := &Server{Auth: &auth.Service{Store: db}, Store: db, Life: &app.Lifecycle{Store: db, Runtime: runtime}}
	request := httptest.NewRequest("GET", "/api/v1/workspaces/workspace/agent-history", nil)
	request.SetPathValue("id", "workspace")
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "cookie"})
	response := httptest.NewRecorder()
	s.agentHistory(response, request, u)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "native-only") || strings.Contains(response.Body.String(), "portal-only") {
		t.Fatal("native history was substituted or unavailable")
	}
	if !strings.Contains(runtime.command, "gateway call chat.history") || !strings.Contains(runtime.command, "agent:main:workspace") {
		t.Fatal("history did not use standard Gateway session RPC")
	}
	runtime.output = "not json"
	response = httptest.NewRecorder()
	s.agentHistory(response, request, u)
	if response.Code != 502 || strings.Contains(response.Body.String(), "portal-only") {
		t.Fatal("failed native history silently fell back to portal projection")
	}
}
