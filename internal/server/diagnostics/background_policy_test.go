package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/replicated"
)

type memoryDebugPolicy struct {
	replicated.Rows
	raw     string
	saveErr error
	loadErr error
}

func (s *memoryDebugPolicy) LookupSettingRow(string) (string, bool, error) {
	return s.raw, s.raw != "", s.loadErr
}
func (s *memoryDebugPolicy) write(_ context.Context, _, raw string, committed func()) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.raw = raw
	committed()
	return nil
}

func TestBackgroundPolicyDeclaresDefaultsWithoutRecordingRequests(t *testing.T) {
	m, _, _ := newManager(t)
	g := replicated.NewGroup(m.log)
	st := &memoryDebugPolicy{}
	if err := m.AttachBackground(nil, g, st, "background_debug_policy", nil); err != nil {
		t.Fatal(err)
	}
	p, ok := m.BackgroundPolicy()
	if !ok || p != DefaultBackgroundPolicy() || !p.Enabled || !m.BackgroundPolicyApplyFailed() {
		t.Fatalf("fresh install: %+v, known=%v", p, ok)
	}
	st.raw = `{"enabled":true,"retention_minutes":22,"server_max_mib":12,"agent_max_mib":7,"record_request_bodies":true,"deployment_ids":[7]}`
	if err := g.Refresh(); err != nil {
		t.Fatal(err)
	}
	if m.Begin(7, "after-upgrade") != nil {
		t.Fatal("legacy policy started collecting a request outside a timed session")
	}
	p, ok = m.BackgroundPolicy()
	if !ok || p.RetentionMinutes != 22 {
		t.Fatalf("legacy retention setting lost: %+v", p)
	}
	if _, err := m.UpdateBackgroundPolicy(t.Context(), p, st.write); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(st.raw), &fields); err != nil {
		t.Fatal(err)
	}
	p.Enabled = false
	if _, err := m.UpdateBackgroundPolicy(t.Context(), p, st.write); err != nil || m.BackgroundPolicyApplyFailed() {
		t.Fatalf("disabled policy requires no local writer: %v", err)
	}
	if len(fields) != 4 {
		t.Fatalf("unexpected persisted policy fields %v", fields)
	}
}

func TestBackgroundPolicyReadFailuresCannotInventAgentSettings(t *testing.T) {
	m, _, _ := newManager(t)
	g := replicated.NewGroup(m.log)
	st := &memoryDebugPolicy{loadErr: errors.New("database unavailable")}
	if err := m.AttachBackground(nil, g, st, "background_debug_policy", nil); !errors.Is(err, st.loadErr) {
		t.Fatal(err)
	}
	if m.BackgroundPolicyNeedsRepair() {
		t.Fatal("an unavailable database must not prompt an administrator to replace a policy")
	}
	st.loadErr = nil
	for _, raw := range []string{"{", `{"retention_minutes":6,"server_max_mib":8,"agent_max_mib":4}`, `{"enabled":false,"retention_minutes":99,"server_max_mib":8,"agent_max_mib":4}`} {
		st.raw = raw
		if err := g.Refresh(); err != nil {
			t.Fatal(err)
		}
		if _, ok := m.BackgroundPolicy(); ok || m.BackgroundPolicyApplyFailed() {
			t.Fatal("settings looked valid before first successful read")
		}
		if !m.BackgroundPolicyNeedsRepair() {
			t.Fatal("a stored policy that never decoded must be repairable")
		}
		if _, ok := m.AgentDebugPolicy(); ok {
			t.Fatal("invalid settings produced an agent policy")
		}
	}
	st.raw = ""
	if err := g.Refresh(); err != nil {
		t.Fatal(err)
	}
	if m.BackgroundPolicyNeedsRepair() {
		t.Fatal("a missing row should use the defaults without requesting repair")
	}
	st.loadErr = errors.New("transient read failure")
	if err := g.Refresh(); !errors.Is(err, st.loadErr) {
		t.Fatal(err)
	}
	if p, ok := m.AgentDebugPolicy(); !ok || !p.Enabled {
		t.Fatal("read error revoked the last valid declaration")
	}
}

func TestCommittedBackgroundPolicySurvivesLocalPersistenceFailure(t *testing.T) {
	m, _, _ := newManager(t)
	dir := t.TempDir()
	r, err := debuglog.NewRolling(dir, false, debuglog.ServerMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	g := replicated.NewGroup(m.log)
	st := &memoryDebugPolicy{}
	if err := m.AttachBackground(r, g, st, "background_debug_policy", nil); err != nil {
		t.Fatal(err)
	}
	p, _ := m.BackgroundPolicy()
	for _, mutate := range []func(*BackgroundPolicy){func(p *BackgroundPolicy) { p.RetentionMinutes = 61 }, func(p *BackgroundPolicy) { p.ServerMaxMiB = 4097 }, func(p *BackgroundPolicy) { p.AgentMaxMiB = 1025 }} {
		bad := p
		mutate(&bad)
		if _, err := m.UpdateBackgroundPolicy(t.Context(), bad, st.write); productCode(err) != messages.ErrorBackgroundDebugPolicyInvalid {
			t.Fatalf("invalid %+v: %v", bad, err)
		}
	}
	p.AgentMaxMiB = 47
	p.RetentionMinutes = 33
	st.saveErr = errors.New("database unavailable")
	if _, err := m.UpdateBackgroundPolicy(t.Context(), p, st.write); !errors.Is(err, st.saveErr) {
		t.Fatal(err)
	}
	if prev, _ := m.BackgroundPolicy(); prev != DefaultBackgroundPolicy() {
		t.Fatalf("failed commit took effect: %+v", prev)
	}
	st.saveErr = nil
	block := filepath.Join(dir, "policy.json.new")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UpdateBackgroundPolicy(t.Context(), p, st.write); err != nil {
		t.Fatalf("committed update reported failure: %v", err)
	}
	if got, ok := m.BackgroundPolicy(); !ok || got != p || !m.BackgroundPolicyApplyFailed() {
		t.Fatalf("local fault changed declaration: %+v", got)
	}
	if agent, ok := m.AgentDebugPolicy(); !ok || !agent.Enabled || agent.MaxBytes != 47<<20 || agent.RetentionMinutes != 33 {
		t.Fatalf("wrong agent policy on local disk failure: %+v", agent)
	}
	if err := g.Refresh(); err != nil || !m.BackgroundPolicyApplyFailed() {
		t.Fatalf("local failure was lost between reconciliation attempts: %v", err)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := g.Refresh(); err != nil {
		t.Fatal(err)
	}
	if m.BackgroundPolicyApplyFailed() {
		t.Fatal("local error shown after successful retry")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var local struct {
		Retention int64 `json:"retention_ns"`
	}
	if err := json.Unmarshal(raw, &local); err != nil || local.Retention != 33*int64(time.Minute) {
		t.Fatalf("local retry persisted %s, %v", raw, err)
	}
}
