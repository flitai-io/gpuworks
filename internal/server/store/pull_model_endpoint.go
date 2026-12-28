package store

import (
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/sourceurl"
)

// EnsureModelEndpointRules sends every request for the model hubs sites to
// endpoint, as the server's --model-endpoint flag asks: one site rule per hub,
// for every node, that never reaches the hub itself, read by the control plane
// as well. It exists for in-process harnesses whose fake hub serves them all.
// A hub that already has a site rule is left as the operator configured it,
// and running it again adds nothing.
func (s *Store) EnsureModelEndpointRules(endpoint string, sites ...string) error {
	normalized, err := sourceurl.Normalize(endpoint)
	if err != nil {
		return fmt.Errorf("model endpoint: %w", err)
	}
	rules, err := s.PullSourceRules()
	if err != nil {
		return err
	}
	for _, site := range sites {
		configured := false
		for _, rule := range rules {
			if rule.Kind() == PullRuleURL && rule.Match == site {
				configured = true
				break
			}
		}
		if configured {
			continue
		}
		if _, err := s.CreatePullSourceRule(PullSourceRuleSpec{
			Match: site, Endpoints: []string{normalized}, AllowUpstream: false, ControlPlane: true, Note: "--model-endpoint",
		}); err != nil {
			return err
		}
	}
	return nil
}
