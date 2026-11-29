package cubesandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/cloud-agent/internal/storagekind"
)

func rootfsRequest() CreateRequest {
	return CreateRequest{Scope: Scope{"w1", "u1"}, OperationID: "op1", TemplateID: "t1", VolumeID: "w1", StorageKind: storagekind.RootfsPause, Deployment: Deployment{AgentKind: "hermes", ContextWindow: 16384}}
}
func approveStorageTemplate(c *Client) {
	c.cfg.HermesCompatibilityTemplates = map[string]string{"t1": strings.Repeat("a", 64)}
}

func TestRootfsCreateHasStorageMetadataAndNoPVCOperations(t *testing.T) {
	creates := 0
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/sandboxes" {
			w.Write([]byte("[]"))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/sandboxes" {
			t.Error("rootfs accessed a PVC or unexpected endpoint")
			w.WriteHeader(500)
			return
		}
		creates++
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		var metadata map[string]string
		json.Unmarshal(body["metadata"], &metadata)
		if metadata["storage_kind"] != storagekind.RootfsPause || metadata["volume_id"] != "" || metadata["operation_id"] != "op1" {
			t.Error("rootfs storage identity missing")
		}
		for _, key := range []string{"volumeMounts", "volume_mounts"} {
			if raw := body[key]; len(raw) > 0 && string(raw) != "[]" && string(raw) != "null" {
				t.Error("rootfs mounted a PVC")
			}
		}
		w.WriteHeader(503)
	})
	approveStorageTemplate(c)
	_, err := c.Create(context.Background(), rootfsRequest())
	var unknown *UnknownOutcomeError
	if creates != 1 || !errors.As(err, &unknown) {
		t.Fatal("ambiguous create identity not retained", err)
	}
}

func TestRootfsBoundResourceLossOrMismatchNeverAllocates(t *testing.T) {
	for _, mode := range []string{"missing", "legacy-pvc", "different-sandbox", "rootfs-with-volume"} {
		t.Run(mode, func(t *testing.T) {
			mutations := 0
			c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/sandboxes" {
					mutations++
					t.Error("invalid rootfs binding was resumed or allocated")
					w.WriteHeader(500)
					return
				}
				if mode == "missing" {
					w.Write([]byte("[]"))
					return
				}
				metadata := `"operation_id":"op1","agent_kind":"hermes"`
				if mode != "legacy-pvc" {
					metadata += `,"storage_kind":"cube-rootfs-pause-v1"`
				}
				if mode == "rootfs-with-volume" {
					metadata += `,"volume_id":"legacy-volume"`
				}
				body := strings.Replace(owned("paused"), `"operation_id":"op1"`, metadata, 1)
				if mode == "different-sandbox" {
					body = strings.Replace(body, `"sandboxID":"s1"`, `"sandboxID":"other"`, 1)
				}
				w.Write([]byte(body))
			})
			approveStorageTemplate(c)
			q := rootfsRequest()
			q.ExistingSandboxID = "s1"
			if _, err := c.Create(context.Background(), q); err == nil || mutations != 0 {
				t.Fatal("bound rootfs failure created a blank replacement", err)
			}
		})
	}
}

func TestStorageMetadataMissingMeansLegacyPVC(t *testing.T) {
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(owned("paused"))) })
	s, err := c.Observe(context.Background(), Scope{"w1", "u1"}, "s1")
	if err != nil || s.StorageKind != storagekind.PVC {
		t.Fatal("untagged resource was reinterpreted", err)
	}
	if err := ValidateStorageBinding(s, "openclaw", storagekind.PVC); err != nil {
		t.Fatal("legacy OpenClaw behavior changed", err)
	}
}
