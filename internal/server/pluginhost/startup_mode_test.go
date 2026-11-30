package pluginhost

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/pkg/extapi"
	"gpuworks.ai/gpuworks/pkg/pluginsdk"
)

func TestMaintenanceStartupMode(t *testing.T) {
	const forged = extapi.EnvStartupMode + "=forged"
	for _, tc := range []struct {
		name               string
		maintenance, ready bool
		want               string
	}{
		{"installed", true, true, extapi.StartupInstalled},
		{"candidate", true, false, extapi.StartupUpgrade},
		{"without maintenance", false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "acme_backup"
			sp := &fakeSpawner{config: func(int) pluginsdk.Config { return sdkConfig(id) }}
			h, _ := newTestHost(t, sp, nil, fastTiming())
			h.cfg.Environ = []string{forged}
			h.cfg.MaintenanceReady = func(string) (bool, error) { return tc.ready, nil }
			spec := testSpec(t, id)
			if tc.maintenance {
				spec.Approved[extapi.CapMaintenance] = 1
			}
			if err := h.Start(spec); err != nil {
				t.Fatal(err)
			}
			waitStatus(t, h, id, inState(StateRunning))
			sp.mu.Lock()
			env := sp.reqs[0].Env
			sp.mu.Unlock()
			if slices.Contains(env, forged) {
				t.Fatal("startup mode inherited the parent value")
			}
			if tc.want != "" && !slices.Contains(env, extapi.EnvStartupMode+"="+tc.want) {
				t.Fatalf("startup mode %q was not passed", tc.want)
			}
			if tc.want == "" && (slices.Contains(env, extapi.EnvStartupMode+"="+extapi.StartupInstalled) ||
				slices.Contains(env, extapi.EnvStartupMode+"="+extapi.StartupUpgrade)) {
				t.Fatal("startup mode passed without the maintenance grant")
			}
		})
	}
}
