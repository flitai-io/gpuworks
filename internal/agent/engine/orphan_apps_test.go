package engine

import (
	"context"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

// App containers ("gwapp-") belong to the apps runner, which sweeps
// its own: the instance sweep must leave them alone even with no instance
// desired at all.
func TestCleanupOrphansNeverTouchesAppContainers(t *testing.T) {
	app := proto.AppContainerPrefix + "app-0123456789ab"
	orphan := "11111111-2222-3333-4444-555555555555"
	driver := &orphanDriver{listed: []string{app, containerName(orphan)}}
	e := orphanTestEngine(t, driver)
	if err := e.CleanupOrphans(context.Background(), e.driver.ListContainers); err != nil {
		t.Fatalf("CleanupOrphans: %v", err)
	}
	if slices.Contains(driver.stopped, app) || slices.Contains(driver.removed, app) {
		t.Fatalf("the instance sweep touched an app container: stopped=%v removed=%v", driver.stopped, driver.removed)
	}
	if !slices.Equal(driver.removed, []string{containerName(orphan)}) {
		t.Fatalf("removed = %v", driver.removed)
	}
}
