package deployment

import (
	"errors"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// CheckEditOmniSleep judges the edited command independently of placement.
// A pool with no eligible nodes cannot trial a launch, and a single-rank
// trial cannot represent a distributed or PD command.
func CheckEditOmniSleep(engine deploy.Engine, catalogVersion string, next *store.Deployment, launch deploy.Materialized, overrides deploy.ContainerOverrides, entrypoint []string) error {
	return deploy.ValidateOmniSleep(deploy.ResolveLaunchInput{
		Engine: engine, Image: next.Image, ContainerOverrides: overrides, Entrypoint: entrypoint,
		Params: deploy.Params{
			TemplateArgs: launch.TemplateResidual, ExtraArgs: launch.UserResidual, Sleepable: next.Sleepable,
			ImageCapabilities: deploy.ImageCapabilities{EngineVersion: catalogVersion},
		},
	})
}

// isOmniGlobalSleepRefusal gives this incompatibility precedence over host
// backing in an evaluation, just as CheckEditOmniSleep does for an edit.
func isOmniGlobalSleepRefusal(err error) bool {
	var productErr *messages.ProductError
	return errors.As(err, &productErr) && productErr.Code() == messages.ErrorVLLMOmniGlobalSleep
}
