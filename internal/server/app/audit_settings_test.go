package app

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// Changing auth_policy or session_policy on a single server leaves one event
// each, after server.yaml has the change. A change that is refused or cannot
// be written leaves none, and one whose event cannot be stored stands.
func TestSettingsInServerYAMLAreRecorded(t *testing.T) {
	memory := &auditlogtest.Memory{}
	st, err := store.OpenWith(memdb.DSN(t, ""), bus.New(), store.OpenOptions{Audit: true, AuditStorage: memory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServerSettings(Config{ConfigPath: path}, nil, nil)
	s.store = st
	mark := &store.AuditMark{}
	by := store.SystemAudit(store.AuditSourceSeed, "settings.manage")
	by.Mark = mark
	policy := func(localPassword string) error {
		return s.SetAuthPolicy(t.Context(), by, localPassword, serverconfig.ProvisionExisting)
	}
	durations := func(idle time.Duration) error { return s.SetSessionPolicy(t.Context(), by, idle, 48*time.Hour) }

	if err := errors.Join(policy(serverconfig.LocalPasswordLocalAdmin), durations(45*time.Minute)); err != nil {
		t.Fatal(err)
	}
	saved, err := serverconfig.Load(path)
	if err != nil || saved.Auth.LocalPassword != serverconfig.LocalPasswordLocalAdmin || saved.SessionIdleTimeout != "45m0s" {
		t.Fatalf("server.yaml = %+v, %v", saved, err)
	}
	events := memory.Events()
	if len(events) != 2 || !mark.Recorded() {
		t.Fatalf("events = %+v (recorded %v), want two", events, mark.Recorded())
	}
	for i, key := range []string{"auth_policy", "session_policy"} {
		events[i].At = 0
		if want := (auditlog.Event{TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: store.AuditSourceSeed, Action: "settings.manage",
			ObjectKind: "setting", ObjectID: key, ObjectName: key, Result: auditlog.ResultOK}); events[i] != want {
			t.Errorf("event %d = %+v, want %+v", i, events[i], want)
		}
	}

	if policy("nonsense") == nil || durations(-1) == nil {
		t.Error("an invalid policy was saved")
	}
	s.cfg.ConfigPath = filepath.Join(t.TempDir(), "gone", "server.yaml")
	if policy(serverconfig.LocalPasswordAll) == nil || durations(time.Hour) == nil {
		t.Error("a file that cannot be written took a change")
	}
	s.cfg.ConfigPath = path
	if idle, _ := s.SessionDurations(); s.AuthLocalPassword() != serverconfig.LocalPasswordLocalAdmin || idle != 45*time.Minute || len(memory.Events()) != 2 {
		t.Errorf("a change that failed left %q, %v and the events %+v", s.AuthLocalPassword(), idle, memory.Events())
	}

	memory.Fail(auditlogtest.OpAppend, errors.New("injected"))
	if err := errors.Join(policy(serverconfig.LocalPasswordAll), durations(time.Hour)); err != nil {
		t.Fatalf("a lost event failed the change: %v", err)
	}
	saved, err = serverconfig.Load(path)
	if idle, _ := s.SessionDurations(); err != nil || saved.SessionIdleTimeout != "1h0m0s" || idle != time.Hour || s.AuthLocalPassword() != serverconfig.LocalPasswordAll {
		t.Errorf("server.yaml = %+v, %v; in effect %q, %v", saved, err, s.AuthLocalPassword(), idle)
	}
	if c, _ := st.AuditCounters(); !maps.Equal(c.Dropped, map[string]uint64{store.AuditDropFailed: 2, store.AuditDropTimeout: 0, store.AuditDropInvalid: 0,
		store.AuditDropRateLimited: 0, store.AuditDropBufferFull: 0, store.AuditDropShutdown: 0}) {
		t.Errorf("dropped = %v, want two failed appends", c.Dropped)
	}
}

// Platform settings kept in server.yaml (update_channel, auto_check_updates,
// outbound_policy, usage_report) record one audit event each on a real change,
// mark unchanged on a no-op repeat, and keep the file change with drop-counter
// accounting when the event cannot be stored.
func TestPlatformSettingsInServerYAMLAreRecorded(t *testing.T) {
	memory := &auditlogtest.Memory{}
	st, err := store.OpenWith(memdb.DSN(t, "platform-yaml"), bus.New(), store.OpenOptions{Audit: true, AuditStorage: memory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	path := filepath.Join(t.TempDir(), "server.yaml")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newServerSettings(Config{ConfigPath: path}, nil, nil)
	s.store = st
	reporter := &usageReporter{store: st, settings: s}
	by := store.SystemAudit(store.AuditSourceSeed, "server.configure")
	restrict := true

	// SetUpdateChannel
	if err := s.SetUpdateChannel(t.Context(), by, "nightly"); err != nil {
		t.Fatal(err)
	}
	// SetAutoCheckUpdates (default is true, so switch to false)
	if err := s.SetAutoCheckUpdates(t.Context(), by, false); err != nil {
		t.Fatal(err)
	}
	// UpdateOutboundPolicy
	cur, err := s.OutboundPolicy()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateOutboundPolicy(t.Context(), by, dto.ServerOutboundPolicyUpdate{
		RestrictPrivateHosts: &restrict, AllowPrivateHosts: []string{"10.0.0.1"}, Revision: cur.Revision,
	}); err != nil {
		t.Fatal(err)
	}
	// usageReport SetEnabled (default is true, so switch to false)
	if err := reporter.SetEnabled(t.Context(), by, false); err != nil {
		t.Fatal(err)
	}

	wantKeys := []string{"update_channel", "auto_check_updates", "outbound_policy", "usage_report"}
	events := memory.Events()
	if len(events) != len(wantKeys) {
		t.Fatalf("events = %d (%+v), want %d", len(events), events, len(wantKeys))
	}
	for i, key := range wantKeys {
		events[i].At = 0
		want := auditlog.Event{
			TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: store.AuditSourceSeed,
			Action: "server.configure", ObjectKind: "setting", ObjectID: key, ObjectName: key,
			Result: auditlog.ResultOK,
		}
		if events[i] != want {
			t.Errorf("event %d = %+v, want %+v", i, events[i], want)
		}
	}

	// No-op repeats mark unchanged and leave no new audit event.
	for _, repeat := range []struct {
		name string
		fn   func(store.Audit) error
	}{
		{"update_channel", func(a store.Audit) error { return s.SetUpdateChannel(t.Context(), a, "nightly") }},
		{"auto_check_updates", func(a store.Audit) error { return s.SetAutoCheckUpdates(t.Context(), a, false) }},
		{"usage_report", func(a store.Audit) error { return reporter.SetEnabled(t.Context(), a, false) }},
	} {
		mark := &store.AuditMark{}
		a := by
		a.Mark = mark
		if err := repeat.fn(a); err != nil {
			t.Fatalf("repeat %s: %v", repeat.name, err)
		}
		if !mark.Unchanged() || mark.Recorded() {
			t.Errorf("repeat %s: unchanged=%v recorded=%v, want true/false", repeat.name, mark.Unchanged(), mark.Recorded())
		}
	}
	if len(memory.Events()) != len(wantKeys) {
		t.Errorf("no-op repeats added events: got %d, want %d", len(memory.Events()), len(wantKeys))
	}

	// Lost event stands and increments dropped counter.
	memory.Fail(auditlogtest.OpAppend, errors.New("injected"))
	if err := s.SetUpdateChannel(t.Context(), by, "release"); err != nil {
		t.Fatalf("lost event failed update_channel change: %v", err)
	}
	if c, _ := st.AuditCounters(); c.Dropped[store.AuditDropFailed] != 1 {
		t.Errorf("dropped = %v, want 1 failed append", c.Dropped)
	}
}
