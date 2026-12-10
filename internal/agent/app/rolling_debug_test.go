package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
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
	if n.RollingDebugAvailable() {
		t.Fatal("agent reported storage before it was attached")
	}
	if _, err := n.OnRPC(t.Context(), proto.RPCAgentDebugPolicy, nil); !errors.Is(err, proto.ErrRPCUnknownMethod) {
		t.Fatalf("unavailable method returned a retryable error: %v", err)
	}
	n.debugWork().attach(nil, r, "")
	if !n.RollingDebugAvailable() {
		t.Fatal("agent cannot advertise its attached storage")
	}
	call := func(raw string) (any, error) { return n.OnRPC(t.Context(), "debug.policy", json.RawMessage(raw)) }
	for _, bad := range []string{`{"retention_minutes":10,"max_bytes":31457280}`, `{"enabled":true,"max_bytes":31457280}`, `{"enabled":true,"retention_minutes":61,"max_bytes":31457280}`, `{"enabled":true,"retention_minutes":1,"max_bytes":1073741825}`} {
		if _, err := call(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	since := time.Now()
	log.Debug("before disable")
	var out bytes.Buffer
	if err := n.StreamRollingDebug(t.Context(), since, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	answer, err := call(`{"enabled":false,"retention_minutes":11,"max_bytes":4194304}`)
	if err != nil || answer.(proto.AgentDebugPolicy) != (proto.AgentDebugPolicy{Enabled: false, RetentionMinutes: 11, MaxBytes: 4 << 20}) {
		t.Fatalf("policy = %#v, %v", answer, err)
	}
	log.Debug("disabled event")
	out.Reset()
	if err := n.StreamRollingDebug(t.Context(), since, time.Now(), &out); err != nil || !strings.Contains(out.String(), "before disable") || strings.Contains(out.String(), "disabled event") {
		t.Fatalf("history while disabled=%q, err=%v", out.String(), err)
	}
	if _, err := call(`{"enabled":true,"retention_minutes":11,"max_bytes":4194304}`); err != nil {
		t.Fatal(err)
	}
	log.Debug("after enable")
	out.Reset()
	if err := n.StreamRollingDebug(t.Context(), since, time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "before disable") || !strings.Contains(out.String(), "after enable") || strings.Contains(out.String(), "disabled event") {
		t.Fatal(out.String())
	}
}
