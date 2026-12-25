//go:build !linux || !dqlite

package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/securefile"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Serve and the offline maintenance commands share both the audit toggle and
// the audit storage through app.BaseStoreOptions, so a first start and a
// reset-password write to the same storage, and a second start leaves no event.
func TestServeAndMaintenanceShareTheAuditStorage(t *testing.T) {
	const (
		bootstrapPassword = "bootstrap-Password-2026-a"
		resetPasswordVal  = "reset-Password-2026-b"
	)
	memory := &auditlogtest.Memory{}
	ext := app.Extensions{Modules: []app.Module{auditModule{}}, AuditStorage: memory}
	opts := Options{Extensions: ext}

	shared := app.BaseStoreOptions(ext, securefile.Policy{})
	maint := opts.maintenanceOptions(securefile.Policy{})
	if !shared.Audit || !maint.Audit || shared.AuditStorage != memory || maint.AuditStorage != memory {
		t.Fatalf("shared=%+v maint=%+v, want Audit=true and shared AuditStorage", shared, maint)
	}

	data := t.TempDir()
	db := filepath.Join(data, "gpuworks.db")
	start := func() {
		t.Helper()
		a, err := app.New(app.Config{
			Addr: "127.0.0.1:0", DataDir: data, DBPath: db,
			AdminUser: "admin", AdminPassword: bootstrapPassword, Extensions: ext,
		}, discardLog())
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Store().Close(); err != nil {
			t.Fatal(err)
		}
	}
	start()
	start() // second start creates no account and leaves no event

	if err := opts.resetPassword(discardLog(), []string{"--data", data, "--password", resetPasswordVal}); err != nil {
		t.Fatalf("reset-password: %v", err)
	}

	got := memory.Events()
	if len(got) != 2 {
		t.Fatalf("memory events = %+v, want two (seed + reset-password)", got)
	}
	want := []auditlog.Event{
		{TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: store.AuditSourceSeed, Action: auth.AuditUserCreate, ObjectKind: "user", ObjectID: "1", ObjectName: "admin", Result: auditlog.ResultOK},
		{TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: store.AuditSourceResetPassword, Action: auth.AuditPassword, ObjectKind: "user", ObjectID: "1", ObjectName: "admin", Result: auditlog.ResultOK},
	}
	for i, w := range want {
		e := got[i]
		e.At = 0
		if e != w {
			t.Errorf("event %d = %+v, want %+v", i, e, w)
		}
		for _, field := range []string{e.ActorName, e.Action, e.ObjectKind, e.ObjectID, e.ObjectName, e.Code, e.RequestID, e.ClientAddr, e.PeerAddr, e.CredentialRef} {
			for _, secret := range []string{bootstrapPassword, resetPasswordVal} {
				if strings.Contains(field, secret) {
					t.Errorf("event %d leaked password into %q", i, field)
				}
			}
		}
	}

	// Neither serve nor reset-password wrote to the main database's audit_events table.
	st, err := store.OpenWith(db, bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int64
	if err := st.DB().Raw(`SELECT count(*) FROM audit_events`).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("main database audit_events has %d rows, want 0 when separate storage is configured", n)
	}
}
