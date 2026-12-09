package portal

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

type writeRuntime struct {
	cubesandbox.Provider
	writes atomic.Int32
}

func (r *writeRuntime) Observe(_ context.Context, scope cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	return cubesandbox.Sandbox{ID: id, OwnerID: scope.OwnerID, WorkspaceID: scope.WorkspaceID, AgentKind: "openclaw", StorageKind: store.StoragePVC, Known: true, Running: true}, nil
}
func (r *writeRuntime) WriteFile(context.Context, cubesandbox.Scope, string, string, []byte) error {
	r.writes.Add(1)
	return nil
}

func TestSlowPortalBodyDoesNotKeepRevokedSessionAuthority(t *testing.T) {
	for _, disable := range []bool{false, true} {
		name := "logout"
		if disable {
			name = "disabled"
		}
		t.Run(name, func(t *testing.T) {
			broker, workspace, _ := brokerFixture(t)
			if err := broker.Store.NewSession(context.Background(), auth.Hash("cookie"), workspace.UserID, time.Now().Add(time.Hour).Unix()); err != nil {
				t.Fatal(err)
			}
			runtime := &writeRuntime{}
			service := &Server{Store: broker.Store, Auth: &auth.Service{Store: broker.Store}, Life: &app.Lifecycle{Store: broker.Store, Runtime: runtime}}
			started := make(chan struct{})
			public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.Body = &observedBody{ReadCloser: r.Body, started: started}
				service.Handler().ServeHTTP(w, r)
			}))
			reader, writer := io.Pipe()
			t.Cleanup(func() { writer.Close(); reader.Close(); public.CloseClientConnections(); public.Close() })
			request, err := http.NewRequest("PUT", public.URL+"/api/v1/workspaces/workspace/file?path=/workspace/result.txt", reader)
			if err != nil {
				t.Fatal(err)
			}
			request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "cookie"})
			result := make(chan int, 1)
			go func() {
				response, err := public.Client().Do(request)
				if err != nil {
					result <- 0
					return
				}
				defer response.Body.Close()
				io.Copy(io.Discard, response.Body)
				result <- response.StatusCode
			}()
			if _, err = writer.Write([]byte("first chunk")); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("authorized body read not observed")
			}
			if disable {
				err = broker.Store.Disable(context.Background(), workspace.UserID)
			} else {
				err = broker.Store.Logout(context.Background(), auth.Hash("cookie"))
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = writer.Write([]byte(" final chunk")); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			select {
			case status := <-result:
				if status != 401 {
					t.Fatalf("revoked slow write returned %d", status)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("revoked slow request did not finish")
			}
			if runtime.writes.Load() != 0 {
				t.Fatal("revoked session wrote a workspace file")
			}
		})
	}
}
