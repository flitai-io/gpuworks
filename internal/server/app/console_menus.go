package app

import (
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/consolemenu"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// consoleMenus is menu management over the store (ADR 0111): the menu in
// the console manifest and the administrators' editor.
func consoleMenus(st *store.Store) api.ConsoleMenus { return consolemenu.New(st) }
