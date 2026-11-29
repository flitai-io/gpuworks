package cubesandbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestHermesContextRejectedBeforeRuntimeAllocation(t *testing.T) {
	c := &Client{}
	_, err := c.Create(context.Background(), CreateRequest{Scope: Scope{OwnerID: "owner", WorkspaceID: "workspace"}, OperationID: "op", TemplateID: "hermes-template", Deployment: Deployment{AgentKind: "hermes", ContextWindow: 16384}})
	if err == nil || !strings.Contains(err.Error(), "context") {
		t.Fatalf("incompatible model was not rejected: %v", err)
	}
}

func TestAgentMetadataRoutesGatewayAndPinnedWorkspaceWithoutWake(t *testing.T) {
	for _, kind := range []string{"", "hermes", "unsupported"} {
		t.Run(kind, func(t *testing.T) {
			c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/sandboxes" {
					t.Error("read-only metadata inspection attempted mutation")
					w.WriteHeader(500)
					return
				}
				body := strings.Replace(owned("paused"), `"operation_id":"op1"`, `"operation_id":"op1","agent_kind":"`+kind+`"`, 1)
				w.Write([]byte(body))
			})
			v, err := c.Observe(context.Background(), Scope{"w1", "u1"}, "s1")
			if err != nil {
				t.Fatal(err)
			}
			script, err := c.workspaceScript(context.Background(), Scope{"w1", "u1"}, "s1", atomicFiles)
			switch kind {
			case "":
				if err != nil || v.AgentKind != "openclaw" || !strings.Contains(v.GatewayURL, "18789-") || !strings.Contains(script, "['root','.openclaw','workspace']") {
					t.Fatal("legacy layout changed")
				}
			case "hermes":
				if err != nil || !strings.Contains(v.GatewayURL, "8642-") || !strings.Contains(script, "['root','.hermes','workspace']") || strings.Contains(script, ".openclaw") {
					t.Fatal("Hermes crossed legacy volume")
				}
			default:
				if err == nil {
					t.Fatal("unknown agent layout accepted")
				}
			}
		})
	}
}

func TestCreateClassifiesOnlyDefiniteAPIRejectionsAsNotCreated(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 422, 408, 409, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					w.Write([]byte("[]"))
					return
				}
				w.WriteHeader(status)
			})
			_, err := c.Create(context.Background(), CreateRequest{Scope: Scope{"w1", "u1"}, OperationID: "same-op", TemplateID: "t1"})
			var rejected *NotCreatedError
			var unknown *UnknownOutcomeError
			definite := status == 400 || status == 401 || status == 403 || status == 404 || status == 422
			if errors.As(err, &rejected) != definite || errors.As(err, &unknown) == definite {
				t.Fatalf("incorrect status classification %d: %v", status, err)
			}
		})
	}
}
