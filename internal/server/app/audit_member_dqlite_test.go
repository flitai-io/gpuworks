//go:build linux && dqlite

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

// A cluster member of a build that keeps audit events is no longer refused
// before startup: replicated dqlite storage supports audit events (ADR 0104).
// Without local enrollment materials, openClosedMember proceeds past the
// audit check and fails on enrollment materials instead.
func TestAMemberWithAuditEventsIsAllowed(t *testing.T) {
	data := t.TempDir()
	if err := os.Chmod(data, 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(data, "gpuworks.db")
	if err := os.Mkdir(db+".join", 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{DataDir: data, DBPath: db, Extensions: Extensions{Modules: []Module{auditModule{"auditing"}}}}
	a, err := openClosedMember(cfg, bus.New(), nil)
	if a != nil || err == nil || strings.Contains(err.Error(), "not supported on the replicated database") || !strings.Contains(err.Error(), "enrollment materials") {
		t.Fatalf("a member with audit events = %v, %v; want enrollment materials error (not audit refusal)", a, err)
	}
}
