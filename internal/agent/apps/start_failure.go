package apps

import (
	"errors"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// startFailure is the code and message of a container the runtime would not
// create or start, for an app instance, a job run and a workspace alike: the
// cause the runtime driver marked the error with (runtime.StartOutputFailure),
// else generic, the caller's own code for a refusal it cannot name. The
// message is the error's text, the runtime's own words, bounded so that the
// end, where the runtime names the cause, survives the server's limit.
func startFailure(err error, generic string) (code, message string) {
	return startFailureCode(err, generic), boundFailureMessage(err.Error())
}

func startFailureCode(err error, generic string) string {
	switch {
	case errors.Is(err, runtime.ErrGPUDriverMismatch):
		return proto.ErrorAppGPUDriverMismatch
	case errors.Is(err, runtime.ErrGPURuntimeMissing):
		return proto.ErrorAppGPURuntimeMissing
	case errors.Is(err, runtime.ErrNoSpace), runtime.DiskFull(err):
		return proto.ErrorAppDiskFull
	case errors.Is(err, runtime.ErrPortInUse):
		return proto.ErrorAppPortInUse
	case errors.Is(err, runtime.ErrRegistryRefused):
		return proto.ErrorAppImagePull
	}
	return generic
}

// failureMessageMax is what the server keeps of a failure's message (its
// app_* message columns hold 512 bytes and keep the start).
const failureMessageMax = 512

// boundFailureMessage keeps s whole when it fits failureMessageMax, else its
// start and its end around an ellipsis, cut on rune boundaries: a runtime
// says what it was doing first and what went wrong last.
func boundFailureMessage(s string) string {
	if len(s) <= failureMessageMax {
		return s
	}
	const sep = " … "
	head := 160
	for head > 0 && s[head]&0xC0 == 0x80 {
		head--
	}
	tail := len(s) - (failureMessageMax - head - len(sep))
	for tail < len(s) && s[tail]&0xC0 == 0x80 {
		tail++
	}
	return s[:head] + sep + s[tail:]
}
