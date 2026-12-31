package computecontainer

import (
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// networkSite is ccrow.NetworkSite on the wire.
const networkSite = "site"

// SetReach gives compute container id a network access of its own instead of
// the site's, or the site's again. It works on a running one.
func (s *Service) SetReach(c Caller, id string, req dto.ComputeContainerReach) (ccrow.ComputeContainer, error) {
	return s.change(c, id, ActionNetwork, func(t TenantWrites, cc ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		if req.Mode == networkSite {
			return t.SetComputeContainerReach(id, ccrow.Reach{})
		}
		reach := ccrow.Reach{Mode: req.Mode, Allow: req.AllowNetworks, Deny: req.DenyNetworks}
		if err := reach.Check(); err != nil {
			return cc, messages.WrapProductError(messages.ErrorComputeContainerPolicyInvalid, err.Error(), map[string]any{"detail": err.Error()}, err)
		}
		return t.SetComputeContainerReach(id, reach)
	})
}

func showReach(r ccrow.Reach) dto.ComputeContainerReach {
	out := dto.ComputeContainerReach{Mode: r.Mode, AllowNetworks: append([]string{}, r.Allow...), DenyNetworks: append([]string{}, r.Deny...)}
	if r.Mode == ccrow.NetworkSite {
		out.Mode = networkSite
	}
	return out
}
