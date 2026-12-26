package cli

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// reset-password leaves one event in a build with audit and none (nor an
// audit_events table) in a build without.
func TestResetPasswordAuditWithAndWithoutAudit(t *testing.T) {
	t.Run("with audit", func(t *testing.T) {
		const newPass = "audited-Reset-Password-2026"
		data := t.TempDir()
		db := seedAdmin(t, data)
		keepAuditEvents(t, data)
		if err := auditBuild.resetPassword(discardLog(), []string{"--data", data, "--password", newPass}); err != nil {
			t.Fatalf("reset-password: %v", err)
		}
		st, err := store.OpenWith(db, bus.New(), store.OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var rows []map[string]any
		if err := st.DB().Table("audit_events").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("audit_events = %+v, want one row", rows)
		}
		if rows[0]["actor_kind"] != auditlog.ActorSystem || rows[0]["actor_name"] != store.AuditSourceResetPassword ||
			rows[0]["action"] != auth.AuditPassword || rows[0]["object_kind"] != "user" || rows[0]["object_name"] != "admin" || rows[0]["result"] != auditlog.ResultOK {
			t.Errorf("row = %+v", rows[0])
		}
		u, err := st.InTenant(store.DefaultTenantID).UserByUsernameContext(t.Context(), "admin")
		if err != nil {
			t.Fatal(err)
		}
		for col, val := range rows[0] {
			text := fmt.Sprint(val)
			if b, ok := val.([]byte); ok {
				text = string(b)
			}
			for _, secret := range []string{newPass, u.PasswordHash} {
				if strings.Contains(text, secret) {
					t.Errorf("column %s leaked secret", col)
				}
			}
		}
	})

	t.Run("without audit", func(t *testing.T) {
		data := t.TempDir()
		db := seedAdmin(t, data)
		if err := (Options{}).resetPassword(discardLog(), []string{"--data", data, "--password", "unaudited-Reset-Password-2026"}); err != nil {
			t.Fatalf("reset-password: %v", err)
		}
		st, err := store.Open(db, bus.New())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var tables int64
		if err := st.DB().Raw(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'audit_events'`).Scan(&tables).Error; err != nil {
			t.Fatal(err)
		}
		if tables != 0 {
			t.Errorf("audit_events table exists in build without audit")
		}
	})
}

// When the audit event cannot be stored: on the main storage neither password
// nor event changes and reset-password fails; on a separate storage the
// password changes, a warning is logged and the command succeeds.
func TestResetPasswordWhenAuditEventCannotBeStored(t *testing.T) {
	t.Run("main storage", func(t *testing.T) {
		const newPass = "rolled-Back-Password-2026"
		data := t.TempDir()
		db := seedAdmin(t, data)
		keepAuditEvents(t, data)
		st, err := store.OpenWith(db, bus.New(), store.OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			_ = st.Close()
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := auditBuild.resetPassword(discardLog(), []string{"--data", data, "--password", newPass}); err == nil {
			t.Fatal("reset-password succeeded although main audit_events insert failed")
		}
		st, err = store.OpenWith(db, bus.New(), store.OpenOptions{Audit: true})
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if _, err := st.AuthenticateUser("admin", newPass); err == nil {
			t.Error("new password works although reset-password failed")
		}
		var n int64
		if err := st.DB().Raw(`SELECT count(*) FROM audit_events`).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("audit_events has %d rows after rollback, want 0", n)
		}
	})

	for _, tc := range []struct {
		name   string
		breaks func(*testing.T, *auditlogtest.Memory)
		reason string
	}{
		{"separate storage failing", func(_ *testing.T, m *auditlogtest.Memory) { m.Fail(auditlogtest.OpAppend, errors.New("down")) }, store.AuditDropFailed},
		{"separate storage blocked", func(t *testing.T, m *auditlogtest.Memory) { t.Cleanup(m.Block(auditlogtest.OpAppend)) }, store.AuditDropTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const newPass = "separate-Storage-Password-2026"
			data := t.TempDir()
			db := seedAdmin(t, data)
			keepAuditEvents(t, data)
			memory := &auditlogtest.Memory{}
			tc.breaks(t, memory)
			opts := Options{Extensions: app.Extensions{Modules: []app.Module{auditModule{}}, AuditStorage: memory}}
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			if err := opts.resetPassword(log, []string{"--data", data, "--password", newPass}); err != nil {
				t.Fatalf("reset-password with broken separate storage = %v, want success", err)
			}
			out := logs.String()
			if !strings.Contains(out, "level=WARN") || !strings.Contains(out, tc.reason) {
				t.Errorf("expected WARN with reason=%s in logs:\n%s", tc.reason, out)
			}
			if strings.Contains(out, newPass) {
				t.Errorf("logs leaked the new password:\n%s", out)
			}
			st, err := store.OpenWith(db, bus.New(), store.OpenOptions{Audit: true, AuditStorage: memory})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if _, err := st.AuthenticateUser("admin", newPass); err != nil {
				t.Errorf("new password did not take effect: %v", err)
			}
		})
	}
}
