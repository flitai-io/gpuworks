package api

// sessionClass is how a route stands toward agent sessions (ADR 0126
// decision 3, docs/adr/0126-agent-network-events-outside-control-plane-only-businesses.md):
//
//   - routeControlPlane neither reads nor calls an agent session: it answers
//     from the replicated database, the member's own memory and outside
//     services alone, so an agent's network event does not touch it;
//   - routeSessionDisplay reads session state only to show it (a node's
//     online flag, its capabilities, the progress agents report): it answers
//     through an agent's network event, with what it shows following the
//     node's state;
//   - routeSession calls a session or a node's host, and is guaranteed as
//     the agent path it takes is.
//
// scripts/sessionreach (make check-architecture) follows each route's
// handler to the members of Deps it reaches (deps_sessions.go): a
// control_plane route may reach memberNone members only, a session_display
// route memberRead ones as well. A route that reads the router itself to
// re-enter it in process (the assistant's tools) counts as calling.
type sessionClass string

const (
	routeControlPlane   sessionClass = "control_plane"
	routeSessionDisplay sessionClass = "session_display"
	routeSession        sessionClass = "session"
)
