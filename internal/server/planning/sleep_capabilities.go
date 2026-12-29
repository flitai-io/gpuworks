package planning

import (
	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/sleep"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// SleepEligibility answers whether a stored deployment may be ordered to sleep
// or wake, as the sleep policy's stable refusal code (empty when it may). It
// pairs the deployment with its engine's declared capability so callers that
// hold the entity need not assemble the policy input themselves.
func SleepEligibility(dep *store.Deployment) string {
	return sleep.Eligible(sleepTarget(dep.Sleepable, dep.Engine, dep.Image))
}

func sleepTarget(enabled bool, engine, image string) sleep.Deployment {
	caps := deploy.SleepCapsForEngine(engine)
	if enabled && engines.SleepAllocatorMissing(image) {
		caps = deploy.SleepCaps{}
	}
	return sleep.Deployment{Sleepable: enabled, Caps: caps}
}

// CheckSleepRunner checks the selected image once catalog resolution is complete.
func CheckSleepRunner(enabled bool, engine, image string) *messages.ProductError {
	if code := sleep.Declarable(sleepTarget(enabled, engine, image)); code != "" {
		return messages.NewProductError(code, messages.SleepRefusalFallback(code), map[string]any{"engine": engine})
	}
	return nil
}

// SleepDeclarable answers whether a deployment request may declare itself
// sleepable on the engine it names; a request that does not ask to sleep is
// always fine.
func SleepDeclarable(sleepable bool, engine, vendor string) error {
	if !sleepable {
		return nil
	}
	if err := CheckSleepRunner(sleepable, engine, ""); err != nil {
		return err
	}
	if !accelerator.Supports(vendor, accelerator.FeatureEngineSleep) {
		return messages.NewProductError(messages.ErrorAcceleratorFeatureUnsupported, "target does not support engine sleep", map[string]any{"vendor": accelerator.VendorBrand(vendor), "feature": string(accelerator.FeatureEngineSleep)})
	}
	return nil
}
