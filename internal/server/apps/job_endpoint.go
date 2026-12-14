package apps

import (
	"errors"
	"slices"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A job run's node-local endpoint (ADR 0153): a job that declares gateway,
// calls or a platform API gets, on every rank's node, an endpoint of its
// own, on a port of the apps' range held by the run while the rank has not
// ended. The agent carries each connection to the server on a gateway
// stream whose Ref is the run's ID; the server admits a request only with
// one of the run's tokens, only while the run has not ended, and only from
// a node one of its ranks is on. Requests act as the run's instance: models
// are called with the instance's gateway key (usage is the instance's, as
// ADR 0144 says), platform API calls are scoped to the instance.

// RunTokens are the secrets a run reaches its endpoint with, each derived
// from the server's master secret and the run's ID (none is stored): the
// gateway key (${GPUWORKS_GATEWAY_KEY}), the apps token
// (${GPUWORKS_APPS_TOKEN}) and the platform token
// (${GPUWORKS_PLATFORM_TOKEN}). They stop working when the run ends.
type RunTokens struct {
	Gateway  string
	Apps     string
	Platform string
}

// runTokens are run id's tokens; empty without a deriver.
func (s *Service) runTokens(id string) RunTokens {
	if s.runTokenFn == nil {
		return RunTokens{}
	}
	return s.runTokenFn(id)
}

// RunGatewayKey is run id's gateway key, for the gateway's check.
func (s *Service) RunGatewayKey(id string) string { return s.runTokens(id).Gateway }

// RunParty is the instance a run's endpoint acts as, for a request a node
// carried on a gateway stream of run runID: the run's instance with the
// run's ID, its capabilities those its job declares and its app was
// granted. It is false when the run does not exist, waits or has ended, or
// has no rank that has not ended on node nodeUUID.
func (s *Service) RunParty(runID, nodeUUID string) (CallParty, bool) {
	if !proto.ValidAppJobRunID(runID) {
		return CallParty{}, false
	}
	js, err := s.jobStore()
	if err != nil {
		return CallParty{}, false
	}
	run, err := js.AppJobRunByID(runID)
	if err != nil {
		if !errors.Is(err, approw.ErrNotFound) {
			s.log.Warn("read a job run for its endpoint", "run", runID, "err", err)
		}
		return CallParty{}, false
	}
	if proto.AppJobRunFinal(run.State) || run.Waiting() {
		return CallParty{}, false
	}
	node, err := s.store.AppNodeByUUID(nodeUUID)
	if err != nil {
		return CallParty{}, false
	}
	rank, ok := run.RankOn(node.ID)
	if !ok || proto.AppJobRunFinal(rank.State) {
		return CallParty{}, false
	}
	party, ok := s.CallPartyByID(run.InstanceID)
	if !ok {
		return CallParty{}, false
	}
	app, spec, err := s.ofJobRun(run)
	if err != nil {
		return CallParty{}, false
	}
	svc, ok := spec.Service(run.Job)
	if !ok {
		return CallParty{}, false
	}
	granted := func(declared bool, capability string) bool { return declared && app.Granted(capability) }
	party.RunID, party.NodeUUID = run.ID, nodeUUID
	party.Gateway = granted(svc.Gateway, appspec.CapGateway)
	party.Calls = granted(svc.Calls, appspec.CapCalls)
	party.Platform = granted(svc.PlatformJobs(), appspec.CapPlatformJobs)
	party.PlatformModels = granted(svc.PlatformModels(), appspec.CapPlatformModels)
	party.PlatformWorkspaces = granted(svc.PlatformWorkspaces(), appspec.CapPlatformWorkspaces)
	party.PlatformInference = inferenceMembers(svc, app.Granted)
	party.DeclaresGateway, party.DeclaresCalls = svc.Gateway, svc.Calls
	party.DeclaresPlatform = slices.Clone(svc.Platform)
	return party, true
}

// endpointValues are what a rank's endpoint gives its job: the gateway's
// address and key, the address and token it calls apps with and those of
// the platform API, each when the job declares it, and the environment the
// OpenAI SDKs read for the gateway.
func endpointValues(svc *appspec.Service, port int, tokens RunTokens, values *appspec.Values) map[string]string {
	if port <= 0 || !svc.Endpoint() {
		return nil
	}
	env := map[string]string{}
	if svc.Gateway {
		values.GatewayPort, values.GatewayURL, values.GatewayKey = port, GatewayURL(port), tokens.Gateway
		env["OPENAI_BASE_URL"], env["OPENAI_API_KEY"] = values.GatewayURL, tokens.Gateway
	}
	if svc.Calls {
		values.AppsURL, values.AppsToken = OtherAppsURL(port), tokens.Apps
	}
	if len(svc.Platform) > 0 {
		values.PlatformURL, values.PlatformToken = PlatformURL(port), tokens.Platform
	}
	return env
}
