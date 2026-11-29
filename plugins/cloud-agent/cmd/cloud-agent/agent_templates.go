package main

import (
	"context"
	"reflect"

	"gpuworks.ai/cloud-agent/internal/store"
)

// Adding a second Agent template does not move an existing sandbox. Replacing
// a template already bound to a lease requires a separate explicit migration.
// The caller still drains the old service and checks quiescence before swap.
func templateConfigurationChange(ctx context.Context, db *store.Store, old, next config, leases []store.Lease) (bool, error) {
	oldTemplate, oldHermes, oldCompatibility := old.Cube.TemplateID, old.HermesTemplateID, old.HermesCompatibilitySHA
	old.DefaultAgent = next.DefaultAgent
	old.Cube.TemplateID = next.Cube.TemplateID
	old.HermesTemplateID = next.HermesTemplateID
	old.HermesCompatibilitySHA = next.HermesCompatibilitySHA
	if !reflect.DeepEqual(old, next) {
		return false, nil
	}
	for _, lease := range leases {
		w, err := db.WorkspaceByID(ctx, lease.WorkspaceID)
		if err != nil {
			return false, err
		}
		switch w.AgentKind {
		case "openclaw":
			if oldTemplate != next.Cube.TemplateID {
				return false, nil
			}
		case "hermes":
			if oldHermes != next.HermesTemplateID || oldCompatibility != next.HermesCompatibilitySHA {
				return false, nil
			}
		default:
			return false, nil
		}
	}
	return true, nil
}
