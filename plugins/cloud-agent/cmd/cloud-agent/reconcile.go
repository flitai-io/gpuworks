package main

import (
	"context"
	"log"
)

// Only the main reconciliation loop owns recoveryAfter. HTTP entry/reconcile
// calls target their authenticated workspace and do not mutate this cursor.
func (m *manager) reconcilePending(ctx context.Context) {
	active := m.active.Load()
	if active == nil {
		return
	}
	workspaces, err := m.db.RecoveryWorkspaces(ctx, m.recoveryAfter)
	if err != nil {
		log.Printf("list pending agent workspaces: %v", err)
		return
	}
	if len(workspaces) == 0 {
		m.recoveryAfter = ""
		return
	}
	for _, workspace := range workspaces {
		if ctx.Err() != nil {
			return
		}
		if err = active.service.ReconcileWorkspace(ctx, workspace); err != nil {
			log.Printf("reconcile workspace %s: %v", workspace.ID, err)
		}
		m.recoveryAfter = workspace.ID
	}
}
