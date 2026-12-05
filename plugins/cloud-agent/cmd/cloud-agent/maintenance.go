package main

import (
	"context"
	"errors"
	"time"

	"gpuworks.ai/gpuworks/pkg/pluginsdk"
)

func (m *manager) prepareMaintenance(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.maintenance.Load() {
		return nil
	}
	if !m.admission.TryLock() {
		return errors.New("portal has writes in flight")
	}
	defer m.admission.Unlock()
	counts, err := m.db.RunCounts(ctx)
	if err != nil {
		return err
	}
	if counts.Queued != 0 || counts.Running != 0 || counts.Unknown != 0 {
		return errors.New("portal has pending work")
	}
	if active := m.active.Load(); active != nil {
		if err := active.service.Life.Drain(ctx); err != nil {
			return err
		}
	}
	m.maintenance.Store(true)
	return nil
}

var errMaintenance = errors.New("hosted agent is preparing for maintenance")

// Keep the standalone portal and runner inactive during the host's
// rollback window. Health probes can still observe the running process.
func waitForActivation(ctx context.Context, plugin *pluginsdk.Plugin) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		ready, err := plugin.MaintenanceReady(check)
		cancel()
		if err != nil {
			return err
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
