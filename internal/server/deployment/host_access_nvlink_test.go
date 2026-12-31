package deployment

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestNVLinkImpliedHostAccessRefusedOutsideDefaultTenant(t *testing.T) {
	pd := &planning.PDPlacement{Mode: "sglang-nvidia-mooncake-nvlink"}
	var s Service
	for _, args := range [][]string{nil, {"--ipc=host"}} {
		overrides := deploy.ContainerOverrides{DockerArgs: args}
		refused, warnings, err := s.ContainerHostAccess(store.DefaultTenantID+1, overrides, pd, nil)
		if err != nil || len(warnings) != 0 || len(refused) != 2 {
			t.Fatalf("args %v: refusals=%v warnings=%v err=%v, want one refusal each for IPC and PID", args, refused, warnings, err)
		}
		for _, refusal := range refused {
			if !containsProductCode(refusal, messages.ErrorDockerArgHostAccessTenantRefused) {
				t.Fatalf("expected tenant host access refusal, got %v", refusal)
			}
		}
	}
}

func TestNVLinkCloneRejectsShmBesideImpliedHostIPC(t *testing.T) {
	var s Service
	original := &store.Deployment{Placement: `{"pd":{"mode":"sglang-nvidia-mooncake-nvlink"}}`, ContainerOverrides: `{"shm_bytes":1073741824}`}
	if err := s.CheckClonedHostAccess(store.DefaultTenantID+1, original); !containsProductCode(err, deploy.ErrorShmSizeWithHostIPC) {
		t.Fatalf("cloning a stored shared-memory override must reject the launch conflict: %v", err)
	}
}
