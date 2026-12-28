package api

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditaccess"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func auditVocabulary() dto.AuditVocabulary {
	return auditaccess.Vocabulary(AuditRouteActions(), store.AuditObjectKinds())
}

// inVocabulary reports whether an event of action on an object of kind, empty
// for none, can be described with v.
func inVocabulary(v dto.AuditVocabulary, action, kind string) bool {
	return slices.ContainsFunc(v.Actions, func(a dto.AuditAction) bool {
		return a.Name == action && (kind == "" || slices.Contains(a.ObjectKinds, kind) && slices.Contains(v.ObjectKinds, kind))
	})
}

// Whatever a core route records, its successes and its refusals, is in the
// vocabulary a page filters by, and so is every audit-only name; each kind an
// action lists is one the store knows.
//
//	go test -tags tenantguard ./internal/server/api -run TestTheAuditVocabularyCoversWhatIsRecorded
func TestTheAuditVocabularyCoversWhatIsRecorded(t *testing.T) {
	v := auditVocabulary()
	recorded := map[string]bool{}
	for _, route := range outcomeRoutes(t) {
		method, pattern := route[0], route[1]
		action := auditRouteAction(method, pattern)
		if action == "" {
			action = auditRouteNames[method+" "+pattern]
		}
		recorded[action] = true
		kind, _, _ := auditRouteObject(pattern)
		if !inVocabulary(v, action, kind) {
			t.Errorf("%s %s: %s on %q is not in the vocabulary", method, pattern, action, kind)
		}
	}
	routes := make([]string, 0, len(auditCases))
	for route := range auditCases {
		routes = append(routes, route)
	}
	sort.Strings(routes)
	for _, route := range routes {
		method, pattern, _ := strings.Cut(route, " ")
		for _, c := range auditCases[route] {
			action := c.action
			if action == "" {
				action = auditRouteAction(method, pattern)
			}
			t.Run(strings.TrimSpace(route+" "+c.storage), func(t *testing.T) {
				if object := newAuditCaseRun(t, route, c).object; !inVocabulary(v, action, object.kind) {
					t.Errorf("%s: %s on %q is not in the vocabulary", route, action, object.kind)
				}
				for _, also := range c.also {
					if !inVocabulary(v, action, also.kind) {
						t.Errorf("%s: %s on %q is not in the vocabulary", route, action, also.kind)
					}
				}
			})
		}
	}
	for _, name := range auth.AuditOnlyActions() {
		recorded[name] = true
		if !inVocabulary(v, name, "") {
			t.Errorf("%s is not in the vocabulary", name)
		}
	}
	// The administrator routes of the enrollment listener, on another router,
	// and the /v1 batch/file routes.
	if !inVocabulary(v, auth.ActionServerConfigure.Name(), "") {
		t.Error("the action of the enrollment routes is not in the vocabulary")
	}
	recorded[auth.ActionBatchesSubmit.Name()] = true
	recorded["audit.trim_size"], recorded["audit.retention_set"] = true, true // the storage's own
	recorded["audit.read"], recorded["audit.verify"], recorded["audit.restore"] = true, true, true
	for _, a := range v.Actions {
		if !recorded[a.Name] {
			t.Errorf("%s is in the vocabulary, but no route records it", a.Name)
		}
		for _, kind := range a.ObjectKinds {
			if !slices.Contains(v.ObjectKinds, kind) {
				t.Errorf("%s lists the object kind %q, which the store does not know", a.Name, kind)
			}
		}
	}
	for _, c := range []struct{ action, kind string }{
		{"deployments.create", "deployment"}, {"deployments.create", "model"}, {"users.disable", "user"}, {"tenants.disable", "tenant"}, {"priority_classes.assign", "api_key"},
		{"batches.submit", "batch"}, {"batches.submit", "batch_file"}, {"instances.operate", "instance"}, {"benchmarks.run", "benchmark"},
		{"nodes.enroll", "node"}, {"nodes.terminal", "node"}, {"auth.sign_in", "user"}, {"audit.trim", "audit_event"},
	} {
		if !inVocabulary(v, c.action, c.kind) {
			t.Errorf("%s on %s is not in the vocabulary", c.action, c.kind)
		}
	}
	if inVocabulary(v, "nodes.read", "") {
		t.Error("a read is in the vocabulary, though it leaves no event")
	}
}
