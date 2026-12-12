package proto

const (
	// StreamDiagnosticsRead carries a node's part of a diagnostics collection:
	// the agent answers with a tar of its own log (agent.log, agent.log.1)
	// and of the debug session files header Ref names (comma-separated
	// session ids). The agent chooses the files; the server names no path.
	StreamDiagnosticsRead = "diagnostics.read"
	// StreamRollingDebugRead returns only retained DEBUG lines inside the supplied window.
	StreamRollingDebugRead = "debug.read"
)

// RPCDebugStart opens a debug session on the agent: until UntilMS, or until
// its file holds MaxBytes, every agent log record at debug and above is also
// written to <state>/debug/<SessionID>.log; the agent's own log keeps its
// level. RPCDebugStop ends the session early. An agent that predates them
// answers an unknown-RPC error, which the server records as not collected.
const (
	RPCAgentDebugPolicy = "debug.policy"
	CapRollingDebug     = "debug.rolling"
	RPCDebugStart       = "debug.start"
	RPCDebugStop        = "debug.stop"
)

type AgentDebugPolicy struct {
	Enabled          bool  `json:"enabled"`
	RetentionMinutes int   `json:"retention_minutes"`
	MaxBytes         int64 `json:"max_bytes"`
}

type DebugStartParams struct {
	SessionID string `json:"session_id"`
	UntilMS   int64  `json:"until_ms"`
	MaxBytes  int64  `json:"max_bytes"`
}

type DebugStopParams struct {
	SessionID string `json:"session_id"`
}

// DebugSessionResult is the agent's session after a start or stop.
type DebugSessionResult struct {
	SessionID    string `json:"session_id"`
	Path         string `json:"path"`
	Open         bool   `json:"open"`
	WrittenBytes int64  `json:"written_bytes"`
	Ended        string `json:"ended,omitempty"`
}
