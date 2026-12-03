package app

import (
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The store is the workspaces' store: the apps service reaches it through
// its Store (apps.Service.workspaceStore), so a method that drifts from the
// interface would leave workspaces unavailable without a compile error.
var _ apps.WorkspaceStore = (*store.Store)(nil)
