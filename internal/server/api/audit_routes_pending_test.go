package api

// auditRoutesPending are the routes that must record an audit event (ADR 0104)
// and do not yet: what they change is stored, but nobody can read who did it.
// The list only shrinks. A route leaves it with a case in auditCases; one that
// was not on it before is refused (scripts/auditroutes), and its length counts
// towards the budget audit_routes_pending.
var auditRoutesPending = []string{}
