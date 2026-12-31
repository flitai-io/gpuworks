package computecontainer

import (
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// A privileged compute container runs Docker or mounts file systems, and whoever
// logs in to it is root on its node. So only the site's administrators make and
// use one, only while the security settings let containers reach the host, only on
// the nodes the policy names for it, and each has its node to itself.

// mayPrivilege refuses a caller who may not make a privileged compute container.
// A tenant besides the default one never reaches the host (ADR 0129).
func (s *Service) mayPrivilege(c Caller) error {
	if !c.PlatformAdmin || c.TenantID != auth.DefaultTenantID {
		return messages.NewProductError(messages.ErrorComputeContainerPrivilegedAdminOnly, "only platform administrators create privileged containers", nil)
	}
	return s.hostOpen(true)
}

// hostOpen refuses to start a privileged compute container while the site's
// security settings keep containers from the host. Those that run go on.
func (s *Service) hostOpen(privileged bool) error {
	if !privileged || s.HostAccess() {
		return nil
	}
	return messages.NewProductError(messages.ErrorComputeContainerPrivilegedOff,
		"the platform's security settings keep containers from the host, so privileged containers do not start", nil)
}

// everyCard is want for all cards of n, of the model it names or else the node's
// first one.
func everyCard(want ccrow.Want, n Node) ccrow.Want {
	want.Count = len(n.Cards)
	if want.Model == "" && want.Count > 0 {
		want.Vendor, want.Model = n.Cards[0].Vendor, n.Cards[0].Model
	}
	return want
}

// wholeMachine makes want everything of one node: the one it names, else the first
// that has all its cards free, else the first that can be waited for. A node with
// more cards than left, what the owner's quota still allows, comes after all
// others, for the claim to refuse. A node whose cards are not all of one model is
// refused: a request asks for one.
func wholeMachine(p ccrow.Policy, nodes []Node, want ccrow.Want, files Files, left int) ccrow.Want {
	var out, over *ccrow.Want
	for _, n := range nodes {
		all := everyCard(want, n)
		if refuse(p, n, all, files) != "" {
			continue
		}
		all.NodeID = n.ID
		if all.Count > left {
			if over == nil || all.Count < over.Count {
				over = &all
			}
			continue
		}
		if freeCards(n, all) == all.Count {
			return all
		}
		if out == nil {
			out = &all
		}
	}
	if out == nil {
		out = over
	}
	if out == nil {
		return want // no node will do; Candidates says why
	}
	return *out
}
