package app

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// Regression test for GWKS-1286: end-to-end bundle collection through
// CollectDiagnosticsOffline (wired to deployment.EffectiveStatesByID) must
// display effective runtime states (failed, running, stopped) in summary.md's
// Selected Deployments table — both for crashed-instance deployments and for
// zero-instance unschedulable deployments past the pending timeout — never the
// desired state "active".
func TestDiagnosticsBundleSummaryShowsEffectiveDeploymentStates(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	node, _, err := st.CreateNodePending("gpu-01")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(node).Update("state", store.NodeStateOnline).Error; err != nil {
		t.Fatal(err)
	}

	makeDep := func(name string, desired store.DeploymentState) *store.Deployment {
		t.Helper()
		d, err := createDeployment(st, &store.Deployment{
			Name: name, ServedName: name, Engine: "vllm", Image: "gpuworks/fake-engine:test",
			State: desired, Replicas: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	depCrash := makeDep("dv26-fail", store.DeployActive)
	depUnsched := makeDep("dv27-failport", store.DeployActive)
	depOK := makeDep("dv27-ok", store.DeployActive)
	depStop := makeDep("dv27-stop", store.DeployStopped)

	now := time.Now().UTC()
	// Crashed deployment: desired=active, instance failed.
	if err := st.DB().Create(&store.Instance{
		TenantID: store.DefaultTenantID, UUID: "inst-crash", DeploymentID: depCrash.ID,
		NodeID: node.ID, State: proto.InstFailed, CreatedAt: now.Add(-10 * time.Minute),
	}).Error; err != nil {
		t.Fatal(err)
	}
	// Unschedulable deployment: desired=active, 0 instances, schedule refusal
	// older than PendingTimeout (default 5m).
	if err := st.DB().Create(&store.InstanceEvent{
		DeploymentID: depUnsched.ID, Kind: store.EventKindSchedule,
		Code: store.EventDeploymentUnschedulable, Data: `{"detail":"no_free_gpu"}`,
		CreatedAt: now.Add(-20 * time.Minute),
	}).Error; err != nil {
		t.Fatal(err)
	}
	// Healthy deployment: desired=active, running instance on online node, with
	// a real proto.InstanceDesiredState carrying a launch secret to verify real
	// store.Instance serialization and redaction.
	desiredRaw, err := json.Marshal(proto.InstanceDesiredState{
		UUID:           "inst-ok",
		DeploymentID:   depOK.ID,
		ResolvedLaunch: proto.ResolvedLaunch{Argv: []string{"serve", "--api-key", "canary-app-launch-key"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&store.Instance{
		TenantID: store.DefaultTenantID, UUID: "inst-ok", DeploymentID: depOK.ID,
		NodeID: node.ID, State: proto.InstRunning, DesiredStateJSON: string(desiredRaw),
		CreatedAt: now.Add(-10 * time.Minute),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&store.InstanceEvent{
		DeploymentID: depCrash.ID, InstanceUUID: "inst-crash", Kind: store.EventKindLifecycle,
		Code: store.EventUnitRetryExhausted, Data: `{"detail":"crash_loop"}`,
		CreatedAt: now.Add(-5 * time.Minute),
	}).Error; err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	logFile := filepath.Join(dataDir, "gpuworks-server.log")
	if err := os.WriteFile(logFile, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}

	b, archivePath, err := CollectDiagnosticsOffline(context.Background(), OfflineDiagnosticsRequest{
		DataDir: dataDir,
		Store:   st,
		LogFile: logFile,
		Request: diagnostics.BundleRequest{
			DeploymentIDs: []uint{depCrash.ID, depUnsched.ID, depOK.ID, depStop.ID},
			RequestedBy:   "admin",
		},
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("CollectDiagnosticsOffline: %v (bundle=%+v)", err, b)
	}

	summary := readArchiveEntry(t, archivePath, "summary.md")
	for _, want := range []string{
		fmt.Sprintf("| %d | `dv26-fail` | `failed` | `vllm` | `gpuworks/fake-engine:test` | false |", depCrash.ID),
		fmt.Sprintf("| %d | `dv27-failport` | `failed` | `vllm` | `gpuworks/fake-engine:test` | false |", depUnsched.ID),
		fmt.Sprintf("| %d | `dv27-ok` | `running` | `vllm` | `gpuworks/fake-engine:test` | false |", depOK.ID),
		fmt.Sprintf("| %d | `dv27-stop` | `stopped` | `vllm` | `gpuworks/fake-engine:test` | false |", depStop.ID),
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary.md missing %q:\n%s", want, summary)
		}
	}
	if strings.Contains(summary, "| `active` |") {
		t.Errorf("summary.md leaked desired state `active`:\n%s", summary)
	}
	for _, wantEvent := range []string{"`DEPLOYMENT_UNSCHEDULABLE`", "`UNIT_RETRY_EXHAUSTED`"} {
		if !strings.Contains(summary, wantEvent) {
			t.Errorf("summary.md missing serialized store.InstanceEvent %s:\n%s", wantEvent, summary)
		}
	}

	// Verify real store.Deployment / store.Instance / store.InstanceEvent JSON
	// serialization in the archive matches what summary.md and redaction read.
	var depRows []store.Deployment
	if err := json.Unmarshal([]byte(readArchiveEntry(t, archivePath, "db/deployments.json")), &depRows); err != nil {
		t.Fatalf("unmarshal db/deployments.json: %v", err)
	}
	statesByName := map[string]store.DeploymentState{}
	for _, d := range depRows {
		statesByName[d.Name] = d.State
	}
	if statesByName["dv27-ok"] != store.DeployActive || statesByName["dv27-stop"] != store.DeployStopped {
		t.Fatalf("serialized deployment desired states = %v, want dv27-ok=active and dv27-stop=stopped", statesByName)
	}

	rawInstances := readArchiveEntry(t, archivePath, "db/instances.json")
	if strings.Contains(rawInstances, "canary-app-launch-key") {
		t.Fatalf("db/instances.json leaked launch secret: %s", rawInstances)
	}
	var instRows []store.Instance
	if err := json.Unmarshal([]byte(rawInstances), &instRows); err != nil {
		t.Fatalf("unmarshal db/instances.json: %v", err)
	}
	var foundOK bool
	for _, inst := range instRows {
		if inst.UUID != "inst-ok" {
			continue
		}
		foundOK = true
		var parsed proto.InstanceDesiredState
		if err := json.Unmarshal([]byte(inst.DesiredStateJSON), &parsed); err != nil {
			t.Fatalf("unmarshal inst-ok DesiredStateJSON: %v", err)
		}
		if !slices.Contains(parsed.Argv, "--api-key") || slices.Contains(parsed.Argv, "canary-app-launch-key") {
			t.Fatalf("inst-ok redacted argv = %v", parsed.Argv)
		}
	}
	if !foundOK {
		t.Fatalf("inst-ok missing from db/instances.json: %s", rawInstances)
	}

	var eventRows []store.InstanceEvent
	if err := json.Unmarshal([]byte(readArchiveEntry(t, archivePath, "db/events.json")), &eventRows); err != nil {
		t.Fatalf("unmarshal db/events.json: %v", err)
	}
	if len(eventRows) < 2 {
		t.Fatalf("db/events.json len = %d, want >= 2", len(eventRows))
	}
}

func readArchiveEntry(t *testing.T, archivePath, entry string) string {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			t.Fatalf("entry %q not found in archive %s", entry, archivePath)
		}
		if err != nil {
			t.Fatal(err)
		}
		name := h.Name[strings.IndexByte(h.Name, '/')+1:]
		if name == entry {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
}
