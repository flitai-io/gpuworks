//go:build linux || darwin

package pluginbridge

import (
	"bytes"
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pluginhost"
	"gpuworks.ai/gpuworks/internal/testenv/extsign"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

func TestMaintenanceRefusalLeavesPackageEnabled(t *testing.T) {
	world := newWorld(t, nil)
	var calls atomic.Int32
	var blocked atomic.Bool
	blocked.Store(true)
	spawner := &sdkSpawner{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != extapi.PathMaintenance {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if blocked.Load() {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	var changed atomic.Int32
	bridge := world.openHealth(spawner, callTiming(), &changed)
	id := "acme_backup"
	initial := world.pkg(id, "1.0.0", func(spec *extsign.Spec) {
		spec.Manifest.Requires = map[string]int{extapi.CapMaintenance: 1}
	})
	install(t, bridge, initial, true)
	waitState(t, bridge, id, string(pluginhost.StateRunning))
	if _, err := bridge.Disable(context.Background(), id, "admin"); !isCode(err, messages.ErrorPluginMaintenanceBlocked) {
		t.Fatalf("disable during active work = %v", err)
	}
	installed := bridge.view(id)
	if !installed.Enabled || installed.State != string(pluginhost.StateRunning) || spawner.count() != 1 {
		t.Fatalf("refused disable changed the running package: %+v", installed)
	}
	replacement := world.pkg(id, "2.0.0", nil)
	_, err := bridge.Upgrade(context.Background(), id, bytes.NewReader(replacement), UpgradeRequest{By: "admin"})
	approved := approvalOf(t, err)
	if _, err := bridge.Install(context.Background(), bytes.NewReader(replacement), InstallRequest{Approve: approved, By: "admin"}); !isCode(err, messages.ErrorPluginUpgradeRequired) {
		t.Fatalf("replacement through install = %v", err)
	}
	if in := install(t, bridge, initial, true); !in.Unchanged {
		t.Fatal("reinstall of the same build was not idempotent")
	}
	if got := bridge.view(id); got.Version != "1.0.0" || !got.Enabled || spawner.count() != 1 || calls.Load() != 1 {
		t.Fatalf("install disturbed the running plugin: %+v, maintenance calls %d", got, calls.Load())
	}
	_, err = bridge.Upgrade(context.Background(), id, bytes.NewReader(replacement), UpgradeRequest{By: "admin", Approve: approved})
	if !isCode(err, messages.ErrorPluginMaintenanceBlocked) || calls.Load() != 2 {
		t.Fatalf("upgrade preflight = %v, maintenance calls %d", err, calls.Load())
	}
	blocked.Store(false)
	if _, err := bridge.Disable(context.Background(), id, "admin"); err != nil {
		t.Fatal(err)
	}
	if bridge.view(id).Enabled {
		t.Fatal("package still enabled after maintenance was confirmed")
	}
}
