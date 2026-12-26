package app

// memberRoutesPending are the member and local routes that must record an audit
// event (ADR 0104, 2026-12-20 revision, item 5) and do not yet. The list only
// shrinks: it counts towards the budget audit_routes_pending, and a route that
// was not on it before is refused (scripts/auditroutes).
var memberRoutesPending = []string{}
