package portal

import (
	"errors"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
)

func (s *Server) defaultAgent() string {
	s.policyMu.RLock()
	defer s.policyMu.RUnlock()
	if s.DefaultAgent == "" {
		return "openclaw"
	}
	return s.DefaultAgent
}

func (s *Server) SetDefaultAgent(kind string) {
	s.policyMu.Lock()
	s.DefaultAgent = kind
	s.policyMu.Unlock()
}

func (s *Server) agentModelAvailability(kind string, model store.ModelSnapshot) (bool, string) {
	if kind == "openclaw" {
		return openclaw.ModelAvailability(model)
	}
	if kind != "hermes" {
		return false, "unsupported Agent kind"
	}
	if !model.Ready {
		return false, model.UnavailableReason
	}
	minimum := 64000
	if s.HermesSmallContext {
		minimum = 16384
	}
	if model.ContextWindow < minimum {
		return false, "Hermes requires a deployed context window of 64000 tokens, or at least 16384 with an explicitly verified compatibility template"
	}
	if model.MaxOutputTokens <= 0 {
		return false, "deployed context and output limits must be known"
	}
	return true, ""
}

func (s *Server) availableModels(models []store.ModelSnapshot) []store.ModelSnapshot {
	result := append([]store.ModelSnapshot(nil), models...)
	kind := s.defaultAgent()
	for i := range result {
		result[i].Ready, result[i].UnavailableReason = s.agentModelAvailability(kind, result[i])
	}
	return result
}

func (s *Server) workspaceModel(kind string, models []store.ModelSnapshot, deployment, instance, epoch string) (store.ModelSnapshot, error) {
	reason := "selected model replica is unavailable"
	for _, model := range models {
		if model.DeploymentID != deployment || instance != "" && (model.ID != instance || model.InstanceEpoch != epoch) {
			continue
		}
		if ready, why := s.agentModelAvailability(kind, model); ready {
			return model, nil
		} else if why != "" {
			reason = why
		}
	}
	return store.ModelSnapshot{}, errors.New(reason)
}
