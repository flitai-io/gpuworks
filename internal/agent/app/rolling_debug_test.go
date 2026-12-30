package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestAgentRollingDebugPolicyChangesSubsequentCollection(t *testing.T) {
	r, err := debuglog.NewRolling(t.TempDir(), true, debuglog.AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	tee := debuglog.New(slog.DiscardHandler)
	tee.SetRolling(r)
	log := slog.New(tee)
	n := newNodeRuntime(log, nil, t.TempDir(), "none", nil, nil)
	if _, err := n.OnRPC(t.Context(), proto.RPCAgentDebugPolicy, nil); !errors.Is(err, proto.ErrRPCUnknownMethod) {
		t.Fatalf("unavailable method returned a retryable error: %v", err)
	}
	n.logWork().setSources(nil, nil, tee, r)
	call := func(raw string) (any, error) { return n.OnRPC(t.Context(), "debug.policy", json.RawMessage(raw)) }
	for _, bad := range []string{`{"enabled":"yes"}`, `{"retention_minutes":10,"max_bytes":31457280}`, `{"enabled":true,"max_bytes":31457280}`, `{"enabled":true,"retention_minutes":61,"max_bytes":31457280}`, `{"enabled":true,"retention_minutes":1,"max_bytes":1073741825}`} {
		if _, err := call(bad); !errors.Is(err, proto.ErrDebugPolicyInvalid) {
			t.Fatalf("invalid policy %s must stop retries, got %v", bad, err)
		}
	}
	since := time.Now()
	log.Debug("before disable")
	var out bytes.Buffer
	if err := r.WriteLogs(t.Context(), since, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	answer, err := call(`{"enabled":false,"retention_minutes":11,"max_bytes":4194304}`)
	if err != nil || answer.(proto.AgentDebugPolicy) != (proto.AgentDebugPolicy{Enabled: false, RetentionMinutes: 11, MaxBytes: 4 << 20}) {
		t.Fatalf("policy = %#v, %v", answer, err)
	}
	log.Debug("disabled event")
	out.Reset()
	if err := r.WriteLogs(t.Context(), since, time.Now(), &out); err != nil || !strings.Contains(out.String(), "before disable") || strings.Contains(out.String(), "disabled event") {
		t.Fatalf("history while disabled=%q, err=%v", out.String(), err)
	}
	if _, err := call(`{"enabled":true,"retention_minutes":11,"max_bytes":4194304}`); err != nil {
		t.Fatal(err)
	}
	log.Debug("after enable")
	out.Reset()
	if err := r.WriteLogs(t.Context(), since, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "before disable") || !strings.Contains(out.String(), "after enable") || strings.Contains(out.String(), "disabled event") {
		t.Fatal(out.String())
	}
}

func TestAgentRollingDebugPolicyStorageFailureCanRecover(t *testing.T) {
	dir := t.TempDir()
	r, err := debuglog.NewRolling(dir, false, debuglog.AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	l := &nodeLogs{rolling: r}
	block := filepath.Join(dir, "policy.json.new")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"enabled":true,"retention_minutes":10,"max_bytes":31457280}`)
	if _, err := l.rpcRollingDebugPolicy(t.Context(), raw); !errors.Is(err, proto.ErrDebugPolicyApplyFailed) {
		t.Fatalf("expected retryable storage refusal, got %v", err)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if _, err := l.rpcRollingDebugPolicy(t.Context(), raw); err != nil {
		t.Fatalf("replaying the same valid policy after recovery: %v", err)
	}
}
