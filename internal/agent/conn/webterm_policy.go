package conn

import (
	"context"

	"gpuworks.ai/gpuworks/internal/agent/terminal"
	"gpuworks.ai/gpuworks/internal/proto"
)

// SetTerminalPolicy attaches the node's local web-terminal sovereignty policy.
func (c *Conn) SetTerminalPolicy(p *terminal.Policy) {
	c.termPolicy = p
}

// advertisedCaps builds the full capability list reported in Hello and
// subsequent TCapsUpdate envelopes.
func (c *Conn) advertisedCaps() []string {
	caps := helloCapabilitiesForRuntime(c.prober, runtimeName(c.handlers))
	if terminal.Supported() {
		caps = append(caps, proto.CapWebtermPolicy)
		if c.termPolicy == nil || c.termPolicy.Allows(proto.TermTargetHost) {
			caps = append(caps, proto.CapWebtermHost)
		}
		if c.termPolicy == nil || c.termPolicy.Allows(proto.TermTargetContainer) {
			caps = append(caps, proto.CapWebtermContainerAllow)
		}
	}
	if c.rollingDebug != nil {
		caps = append(caps, proto.CapRollingDebug)
	}
	if h, ok := c.handlers.(containerTerminalCapabilities); ok {
		if c.termPolicy == nil || c.termPolicy.Allows(proto.TermTargetContainer) {
			caps = append(caps, validatedContainerCaps(runtimeName(c.handlers), h.ContainerTerminalCapabilities())...)
		}
	}
	if c.retiresDataLane() {
		// This connection opens its data lane itself, so it can redial one
		// when the server retires it (ADR 0096).
		caps = append(caps, proto.CapDataLaneRetire)
	}
	if c.computeContainers != nil && c.computeContainers.Supported(context.Background()) {
		caps = append(caps, proto.CapComputeContainers, proto.CapPrivilegedComputeContainers, proto.CapHostNetworkComputeContainers)
	}
	caps = c.creds.Simulated.Capabilities(caps)
	if h, ok := c.handlers.(HelloInventory); ok {
		inventory := h.HelloInventory()
		if inventory.ManagedDirs {
			caps = append(caps, proto.CapManagedDirs)
		}
		if inventory.ResourceLimitsKnown && inventory.ResourceLimitsUnavailable == "" {
			caps = append(caps, proto.CapLaunchResourceLimits)
		}
	}
	return caps
}

func (c *Conn) sendCapsUpdate() {
	if err := c.send(proto.TCapsUpdate, 0, proto.CapsUpdate{Caps: c.advertisedCaps()}); err != nil {
		c.log.Debug("caps update send failed", "err", safeConnectionError(err))
	}
}
