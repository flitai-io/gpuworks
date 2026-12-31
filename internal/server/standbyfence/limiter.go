package standbyfence

import (
	"log/slog"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/replicated"
)

// Wire constructs a standbyfence Controller backed by group and rows and
// attaches it to the API health hooks and platform limiter in one call.
func Wire(group *replicated.Group, rows replicated.Rows, standbyKey, freezeKey string, log *slog.Logger, deps *api.Deps, onActivate func()) (*Controller, error) {
	c, err := New(group, rows, standbyKey, freezeKey, log)
	if err != nil {
		return nil, err
	}
	c.SetOnActivate(onActivate)
	deps.Health.Standby = c
	deps.Extensions.Platform = WrapPlatformLimiter(deps.Extensions.Platform, c)
	return c, nil
}

// composedLimiter enforces standby fencing and maintenance write-freeze ahead
// of any underlying platform limiter (such as licensing). Both checks are pure
// atomic loads with no locks, I/O, or allocations.
type composedLimiter struct {
	base    api.PlatformLimiter
	control *Controller
}

// WrapPlatformLimiter returns a PlatformLimiter that applies standby fencing
// (Locked) and write-freeze (ReadOnly) before delegating to base. When control
// is nil, base is returned unchanged.
func WrapPlatformLimiter(base api.PlatformLimiter, control *Controller) api.PlatformLimiter {
	if control == nil {
		return base
	}
	return composedLimiter{base: base, control: control}
}

func (l composedLimiter) PlatformLimit() api.PlatformLimit {
	if l.control.Fenced() {
		return api.PlatformLimit{
			Access: featuregate.Locked,
			Notice: standbyFencedNotice,
		}
	}
	if l.control.Frozen() {
		// If the underlying limiter is already Locked, keep the stricter Locked
		// limit rather than relaxing it to ReadOnly.
		if l.base != nil {
			if under := l.base.PlatformLimit(); under.Access != featuregate.Full && under.Access != featuregate.ReadOnly {
				return under
			}
		}
		return api.PlatformLimit{
			Access: featuregate.ReadOnly,
			Notice: writeFrozenNotice,
		}
	}
	if l.base != nil {
		return l.base.PlatformLimit()
	}
	return api.PlatformLimit{Access: featuregate.Full}
}
