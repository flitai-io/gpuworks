package app

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestMembersApplyBackgroundPolicyToTheirOwnAgents(t *testing.T) {
	dsn := memdb.DSN(t, "follow-debug")
	a, b := followMemberStore(t, dsn), followMemberStore(t, dsn)
	log := slog.New(slog.DiscardHandler)
	first := diagnostics.NewManager(t.TempDir(), nil, nil, nil, log)
	second := diagnostics.NewManager(t.TempDir(), nil, nil, nil, log)
	ga, gb := replicated.NewGroup(log), replicated.NewGroup(log)
	gb.SetFollowEvery(15 * time.Millisecond)
	const key = string(store.SettingBackgroundDebugPolicy)
	if err := first.AttachBackground(nil, ga, a, key, nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rolling, err := debuglog.NewRolling(dir, false, debuglog.ServerMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rolling.Close)
	sent := make(chan proto.AgentDebugPolicy, 4)
	if err := second.AttachBackground(rolling, gb, b, key, func() {
		p, _ := second.AgentDebugPolicy()
		sent <- p
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		gb.Follow(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	expect := func(want proto.AgentDebugPolicy, known bool) {
		if !known {
			t.Fatal("missing confirmed declaration")
		}
		t.Helper()
		select {
		case got := <-sent:
			if got != want {
				t.Fatalf("published agent policy = %+v, want %+v", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("agents on this member did not receive the persisted change")
		}
	}
	expect(first.AgentDebugPolicy())
	p, _ := first.BackgroundPolicy()
	p.Enabled = false
	by := store.SystemAudit(store.AuditSourceSeed, "tests.prepare")
	if _, err := first.UpdateBackgroundPolicy(t.Context(), p, a.SettingRowWriter(by)); err != nil {
		t.Fatal(err)
	}
	expect(first.AgentDebugPolicy())
	block := filepath.Join(dir, "policy.json.new")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	p.Enabled = true
	p.AgentMaxMiB = 77
	if _, err := second.UpdateBackgroundPolicy(t.Context(), p, b.SettingRowWriter(by)); err != nil {
		t.Fatal(err)
	}
	expect(second.AgentDebugPolicy())
	if rolling.Enabled() {
		t.Fatal("local recorder enabled despite failed persistence")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !rolling.Enabled() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !rolling.Enabled() {
		t.Fatal("periodic reconciliation did not repair the local recorder")
	}
}

func TestCorruptDebugPolicyDoesNotBlockServerStartup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "gpuworks.db")
	st := followMemberStore(t, dbPath)
	if err := st.SetBusinessSetting(t.Context(), store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), store.SettingBackgroundDebugPolicy, "{"); err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Addr: "127.0.0.1:0", DataDir: dir, DBPath: dbPath, AdminUser: "admin", AdminPassword: "gpuworks-test-password-2026", DebugLog: debuglog.New(slog.DiscardHandler)}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("optional diagnostics policy prevented startup: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if !slices.Contains(a.replicated.Keys(), string(store.SettingBackgroundDebugPolicy)) {
		t.Fatal("unreadable initial policy was not registered for recovery on this member")
	}
}
