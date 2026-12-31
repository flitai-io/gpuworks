package proto

// Granular web-terminal capability bits and dynamic capability updates.
const (
	// CapWebtermPolicy signals that this agent enforces local web-terminal
	// sovereignty and reports per-target capabilities explicitly:
	// CapWebtermHost for host shells and CapWebtermContainer /
	// CapWebtermContainerUdocker for container shells. Older agents that
	// declare CapWebterm without CapWebtermPolicy remain allowed for host
	// terminals by default.
	CapWebtermPolicy = "webterm.policy"
	// CapWebtermHost is advertised alongside CapWebtermPolicy only while this
	// node locally allows opening host terminals.
	CapWebtermHost = "webterm.host"
	// CapWebtermContainerAllow is advertised alongside CapWebtermPolicy only
	// while this node locally allows opening container terminals (distinct from
	// whether the node's container runtime supports container exec/attach).
	CapWebtermContainerAllow = "webterm.container.allow"

	// TCapsUpdate is sent by the agent on the ctrl stream when its advertised
	// capabilities change at runtime (for example, after `gpuworks-agent
	// web-terminal` updates the local policy or a temporary window expires).
	TCapsUpdate = "caps.update"
)

// CapsUpdate carries the agent's current full capability set.
type CapsUpdate struct {
	Caps []string `json:"caps"`
}
