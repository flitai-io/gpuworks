package cubesandbox

import (
	"errors"

	"gpuworks.ai/cloud-agent/internal/storagekind"
)

// ValidateStorageBinding runs before a lifecycle can hydrate/resume a runtime.
// A missing runtime tag is always legacy PVC, even when today's default is
// rootfs. It must never be used to infer or migrate an existing home.
func ValidateStorageBinding(s Sandbox, agent, kind string) error {
	if agent == "" {
		agent = "openclaw"
	}
	expected, err := storagekind.Normalize(agent, kind)
	if err != nil {
		return err
	}
	observedAgent := s.AgentKind
	if observedAgent == "" {
		observedAgent = "openclaw"
	}
	if observedAgent != agent || storagekind.Observed(s.StorageKind) != expected {
		return errors.New("sandbox Agent or storage identity mismatch; original workspace retained")
	}
	if expected == storagekind.RootfsPause && s.VolumeID != "" {
		return errors.New("rootfs sandbox unexpectedly references a PVC; original workspace retained")
	}
	return nil
}
