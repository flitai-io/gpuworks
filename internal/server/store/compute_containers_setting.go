package store

import (
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// ComputeContainerPolicy returns the site's compute container policy; a missing or
// refused value is the default, which opens no node.
func (s *Store) ComputeContainerPolicy() ccrow.Policy {
	if raw := s.GetSetting(SettingComputeContainers); raw != "" {
		policy, _ := ccrow.DecodePolicy(raw)
		return policy
	}
	return ccrow.DefaultPolicy()
}
