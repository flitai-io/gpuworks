package sandboxapi

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// now is replaced in tests.
var now = time.Now

// status returns the last observed counts at once and, when they are older
// than statusTTL, starts one background refresh: a report never waits on the
// daemon, and a busy app costs one list (plus one stats call per running
// container) per TTL however often it is asked.
func (ep *endpoint) status() proto.AppSandboxStatus {
	ep.statusMu.Lock()
	defer ep.statusMu.Unlock()
	if !ep.refreshing && now().Sub(ep.cachedAt) >= statusTTL {
		ep.refreshing = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ep.refresh(ctx)
		}()
	}
	return ep.cached
}

// invalidateStatus makes the next status call refresh.
func (ep *endpoint) invalidateStatus() {
	ep.statusMu.Lock()
	ep.cachedAt = time.Time{}
	ep.statusMu.Unlock()
}

// refresh reads the instance's containers and their memory from the daemon.
// While the daemon cannot be read the endpoint is reported unavailable (every
// call would fail) with the last counts and the reason.
func (ep *endpoint) refresh(ctx context.Context) {
	st := proto.AppSandboxStatus{Available: true}
	list, err := ep.upstream.listSandbox(ctx, ep.id)
	if err != nil {
		st = ep.lastStatus()
		st.Available = false
		st.Reason = "docker daemon unavailable: " + err.Error()
	} else {
		st.Containers = len(list)
		for _, c := range list {
			if c.State != "running" {
				continue
			}
			if mem, err := ep.upstream.memoryUsage(ctx, c.ID); err == nil {
				st.MemoryBytes += mem
			}
		}
	}
	ep.statusMu.Lock()
	ep.cached = st
	ep.cachedAt = now()
	ep.refreshing = false
	ep.statusMu.Unlock()
}

func (ep *endpoint) lastStatus() proto.AppSandboxStatus {
	ep.statusMu.Lock()
	defer ep.statusMu.Unlock()
	return ep.cached
}
