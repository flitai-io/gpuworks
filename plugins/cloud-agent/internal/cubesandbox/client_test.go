package cubesandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

func fixture(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := New(Config{SDK: sdk.Config{APIURL: s.URL}, Secret: strings.Repeat("x", 32)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func owned(state string) string {
	return `[{"sandboxID":"s1","templateID":"t1","state":"` + state + `","metadata":{"workspace_id":"w1","owner_id":"u1","operation_id":"op1"}}]`
}
func TestObservationDoesNotWakeAndEnforcesOwner(t *testing.T) {
	calls := 0
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/sandboxes" {
			t.Errorf("observation invoked %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(owned("paused")))
	})
	v, err := c.Observe(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil || !v.Known || v.Running {
		t.Fatalf("observe: %+v %v", v, err)
	}
	v, err = c.Observe(context.Background(), Scope{"w1", "other"}, "s1")
	if err == nil || v.Known {
		t.Fatalf("cross-owner observation was accepted: %+v %v", v, err)
	}
	_, err = c.ReadFile(context.Background(), Scope{"w1", "other"}, "s1", "/workspace/passwd")
	if err == nil {
		t.Fatal("cross-owner read permitted")
	}
	if calls != 3 {
		t.Fatalf("calls=%d", calls)
	}
}
func TestUnknownCreatePreservesOperation(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte("[]"))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/sandboxes" {
			t.Fatal("unexpected request")
		}
		var body struct {
			Metadata map[string]string `json:"metadata"`
			Timeout  int               `json:"timeout"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Metadata["operation_id"] != "op1" || body.Timeout != -1 {
			t.Fatalf("unexpected create: %+v", body)
		}
		w.WriteHeader(503)
	})
	_, err := c.Create(context.Background(), CreateRequest{Scope: Scope{"w1", "u1"}, OperationID: "op1", TemplateID: "t1"})
	var unknown *UnknownOutcomeError
	if !errors.As(err, &unknown) || unknown.OperationID != "op1" {
		t.Fatalf("expected preserved unknown operation, got %v", err)
	}
}
func TestStopRequiresPersistenceAndPausedMetricsNeverWake(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatalf("paused operation woke sandbox: %s", r.Method)
		}
		w.Write([]byte(owned("paused")))
	})
	if err := c.Stop(context.Background(), Scope{"w1", "u1"}, "s1", PersistResult{}); err == nil {
		t.Fatal("stop without persistence accepted")
	}
	p, err := c.Persist(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil || !p.Confirmed {
		t.Fatalf("paused persistence: %+v %v", p, err)
	}
	if err = c.Stop(context.Background(), Scope{"w1", "u1"}, "s1", p); err != nil {
		t.Fatal(err)
	}
	m, err := c.Metrics(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil || !m.Available || m.MemoryUsageBytes != 0 || m.Scope != "sandbox" {
		t.Fatalf("paused metrics: %+v %v", m, err)
	}
}
func TestDeletePausedUsesPublicDeleteWithoutConnect(t *testing.T) {
	deletes := 0
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte(owned("paused")))
			return
		}
		if r.Method != "DELETE" || r.URL.Path != "/sandboxes/s1" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		deletes++
		w.WriteHeader(204)
	})
	if err := c.Delete(context.Background(), Scope{"w1", "u1"}, "s1"); err != nil {
		t.Fatal(err)
	}
	if deletes != 1 {
		t.Fatalf("deletes=%d", deletes)
	}
}
func TestReconcileRejectsAmbiguousResources(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		one := strings.TrimSuffix(strings.TrimPrefix(owned("running"), "["), "]")
		w.Write([]byte("[" + one + "," + one + "]"))
	})
	if _, err := c.Reconcile(context.Background(), Scope{"w1", "u1"}, "op1"); err == nil {
		t.Fatal("ambiguous operation accepted")
	}
}
func TestGatewayCredentialsAreStableAndPrivate(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(owned("paused"))) })
	a, err := c.Observe(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := c.Observe(context.Background(), Scope{"w1", "u1"}, "s1")
	if a.GatewayToken == "" || a.GatewayToken != b.GatewayToken {
		t.Fatal("unstable gateway token")
	}
	wire, _ := json.Marshal(a)
	if strings.Contains(string(wire), a.GatewayToken) {
		t.Fatal("gateway credential leaked through JSON")
	}
	if err = c.Stop(context.Background(), Scope{"w1", "u1"}, "s1", PersistResult{Confirmed: true, SandboxID: "another", SavedAt: time.Now()}); err == nil {
		t.Fatal("foreign persistence accepted")
	}
}

func TestNamedVolumeRecoveryAndTemplateResourceFacts(t *testing.T) {
	var volumeName string
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/sandboxes":
			w.Write([]byte("[]"))
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/volumes/"):
			volumeName = strings.TrimPrefix(r.URL.Path, "/volumes/")
			if !strings.HasPrefix(volumeName, "cloud-") || strings.Contains(volumeName, "w1") {
				t.Fatal("volume name is not owner scoped")
			}
			w.Write([]byte(`{"volumeID":"` + volumeName + `","name":"` + volumeName + `"}`))
		case r.Method == "POST" && r.URL.Path == "/sandboxes":
			var body struct {
				VolumeMounts []sdk.VolumeMount `json:"volumeMounts"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body.VolumeMounts) != 1 || body.VolumeMounts[0].Name != volumeName || body.VolumeMounts[0].Path != "/root/.openclaw" {
				t.Fatalf("volume mounts %+v", body.VolumeMounts)
			}
			w.Write([]byte(`{"sandboxID":"s1","templateID":"t1","clientID":"c1","envdVersion":"1"}`))
		case r.Method == "GET" && r.URL.Path == "/sandboxes/s1":
			w.Write([]byte(`{"sandboxID":"s1","state":"running","cpuCount":4,"memoryMB":4096,"metadata":{"workspace_id":"w1","owner_id":"u1","operation_id":"op1"}}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	v, err := c.Create(context.Background(), CreateRequest{Scope: Scope{"w1", "u1"}, OperationID: "op1", TemplateID: "t1", VolumeID: "w1", CPUCount: 2, MemoryMiB: 2048})
	if err == nil || !strings.Contains(err.Error(), "resource mismatch") || v.ID != "s1" {
		t.Fatalf("resource mismatch not retained: %+v %v", v, err)
	}
}

func TestRunningObservationAndFreshMonitorNeverHydrate(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/sandboxes" {
			t.Fatalf("read-only observation attempted %s %s", r.Method, r.URL.Path)
		}
		w.Write([]byte(owned("running")))
	})
	v, err := c.Observe(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil || !v.Running {
		t.Fatalf("running observation: %+v %v", v, err)
	}
	m, err := c.Metrics(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil || m.Available {
		t.Fatalf("monitor without access handle fabricated sample: %+v %v", m, err)
	}
}
