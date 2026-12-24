package deployment

import (
	"errors"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// IsOmniGlobalSleepRefusal reports the vLLM-Omni launch refusal for global
// sleep. Evaluate and edit use it to give this incompatibility precedence over
// host-backing checks, which may also reject the same sleepable draft.
func IsOmniGlobalSleepRefusal(err error) bool {
	var productErr *messages.ProductError
	return errors.As(err, &productErr) && productErr.Code() == messages.ErrorVLLMOmniGlobalSleep
}
