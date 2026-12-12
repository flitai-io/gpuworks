package proxy

import (
	"log/slog"

	"gpuworks.ai/gpuworks/internal/server/routingrules"
)

// decodePlatformRules reads the stored platform rules; a stored value that
// does not read is reported and the defaults apply until it is saved again.
func decodePlatformRules(raw string, log *slog.Logger) routingrules.Rules {
	rules, err := routingrules.DecodeRules(raw)
	if err != nil {
		log.Warn("gateway routing rules cannot be read; the defaults apply", "err", err)
	}
	return rules
}

// recordRouting writes routing changes to their deployments' timelines.
func (p *Proxy) recordRouting(events []routingEvent) {
	if p.store == nil {
		return
	}
	for _, e := range events {
		if err := p.store.RecordRoutingEvent(e.instanceUUID, e.code, e.params); err != nil {
			p.log.Warn("record routing event", "instance", e.instanceUUID, "code", e.code, "err", err)
		}
	}
}

// routable is candidates less those that take no new request: the
// draining ones (drain.go) and those an administrator paused; candidates
// itself when none is, so a request with nothing left out copies nothing.
func routable(candidates []candidate, draining map[string]bool) []candidate {
	n := 0
	for _, c := range candidates {
		if !draining[c.instanceUUID] && !c.routePaused {
			n++
		}
	}
	if n == len(candidates) {
		return candidates
	}
	out := make([]candidate, 0, n)
	for _, c := range candidates {
		if !draining[c.instanceUUID] && !c.routePaused {
			out = append(out, c)
		}
	}
	return out
}
