package terminal

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestPolicyTempWindowExpiresAndKicksSessions(t *testing.T) {
	p := NewPolicy(false, false)
	defer p.Close()

	var changes atomic.Int32
	p.OnChange(func() { changes.Add(1) })

	if p.Allows(proto.TermTargetHost) || p.Allows(proto.TermTargetContainer) {
		t.Fatal("expected both host and container to start disabled")
	}
	if _, _, ok := p.Track(proto.TermTargetHost); ok {
		t.Fatal("Track should refuse disabled host target")
	}

	p.EnableTemporarily(proto.TermTargetHost, 60*time.Millisecond)
	if !p.Allows(proto.TermTargetHost) {
		t.Fatal("expected host to be temporarily allowed")
	}
	if p.Allows(proto.TermTargetContainer) {
		t.Fatal("container should remain disabled")
	}
	cancelCh, untrack, ok := p.Track(proto.TermTargetHost)
	if !ok {
		t.Fatal("Track should accept temporarily allowed host target")
	}
	defer untrack()

	select {
	case reason := <-cancelCh:
		if reason != proto.TermExitNodeWindowExpired {
			t.Fatalf("cancel reason = %q, want %q", reason, proto.TermExitNodeWindowExpired)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for temp window expiration to kick active session")
	}
	if p.Allows(proto.TermTargetHost) {
		t.Fatal("expected host to return to disabled after temp window expired")
	}
	if changes.Load() < 2 {
		t.Fatalf("expected at least 2 onChange notifications (enable + expire), got %d", changes.Load())
	}
}

func TestPolicyDisableKicksActiveAndPersists(t *testing.T) {
	p := NewPolicy(true, true)
	defer p.Close()

	hostCancel, untrackHost, ok := p.Track(proto.TermTargetHost)
	if !ok {
		t.Fatal("Track(host) failed")
	}
	defer untrackHost()
	contCancel, untrackCont, ok := p.Track(proto.TermTargetContainer)
	if !ok {
		t.Fatal("Track(container) failed")
	}
	defer untrackCont()

	var persistedHost, persistedCont *bool
	st, err := p.Apply(ControlRequest{
		Op:        "update",
		Host:      &TargetAction{Action: "disable"},
		Container: &TargetAction{Action: "enable", Forever: true},
	}, func(h, c *bool) error {
		persistedHost, persistedCont = h, c
		return nil
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !st.Persisted || st.HostEnabled || !st.ContainerEnabled || !st.ContainerBase {
		t.Fatalf("unexpected status after disable host / enable container forever: %+v", st)
	}
	if persistedHost == nil || *persistedHost || persistedCont == nil || !*persistedCont {
		t.Fatalf("unexpected persisted flags: host=%v cont=%v", persistedHost, persistedCont)
	}

	select {
	case reason := <-hostCancel:
		if reason != proto.TermExitDisabledOnNode {
			t.Fatalf("host cancel reason = %q, want %q", reason, proto.TermExitDisabledOnNode)
		}
	case <-time.After(time.Second):
		t.Fatal("host session was not kicked on disable")
	}
	select {
	case reason := <-contCancel:
		t.Fatalf("container session should not have been kicked, got %q", reason)
	default:
	}
}

func TestControlSocketPermissionsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := NewPolicy(false, true)
	defer p.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var savedHost *bool
	if err := StartControlServer(ctx, dir, p, func(h, _ *bool) error {
		savedHost = h
		return nil
	}); err != nil {
		t.Fatalf("StartControlServer: %v", err)
	}

	info, err := os.Stat(ControlSocketPath(dir))
	if err != nil {
		t.Fatalf("stat control socket: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %o, want 0600", info.Mode().Perm())
	}

	resp, err := SendControlRequest(dir, ControlRequest{Op: "status"})
	if err != nil {
		t.Fatalf("status request: %v", err)
	}
	if resp.Status.HostEnabled || !resp.Status.ContainerEnabled {
		t.Fatalf("unexpected initial status: %+v", resp.Status)
	}

	// Temporary enable host for 120s: does NOT persist.
	resp, err = SendControlRequest(dir, ControlRequest{
		Op:   "update",
		Host: &TargetAction{Action: "enable", DurationSec: 120},
	})
	if err != nil {
		t.Fatalf("temp enable host: %v", err)
	}
	if !resp.Status.HostEnabled || resp.Status.HostBase || resp.Status.HostTempRemainingSec <= 0 || resp.Status.Persisted {
		t.Fatalf("unexpected temp enable status: %+v", resp.Status)
	}
	if savedHost != nil {
		t.Fatal("temporary enable must not invoke persist")
	}

	// Permanent enable host: persists.
	resp, err = SendControlRequest(dir, ControlRequest{
		Op:   "update",
		Host: &TargetAction{Action: "enable", Forever: true},
	})
	if err != nil {
		t.Fatalf("forever enable host: %v", err)
	}
	if !resp.Status.HostEnabled || !resp.Status.HostBase || !resp.Status.Persisted || savedHost == nil || !*savedHost {
		t.Fatalf("unexpected forever enable status: %+v savedHost=%v", resp.Status, savedHost)
	}
}

func TestPolicyDisableTakesEffectBeforePersistError(t *testing.T) {
	p := NewPolicy(true, true)
	defer p.Close()

	hostCancel, unreg, ok := p.Track(proto.TermTargetHost)
	if !ok {
		t.Fatal("Track(host) failed")
	}
	defer unreg()

	changes := 0
	p.OnChange(func() { changes++ })

	st, err := p.Apply(ControlRequest{
		Op:   "update",
		Host: &TargetAction{Action: "disable"},
	}, func(_, _ *bool) error {
		return os.ErrPermission
	})
	if err == nil {
		t.Fatal("expected persistence error to be reported")
	}
	if st.HostEnabled || st.Persisted || p.Allows(proto.TermTargetHost) {
		t.Fatalf("disable must take effect in memory even on persist failure: status=%+v allows=%v", st, p.Allows(proto.TermTargetHost))
	}
	if changes != 1 {
		t.Fatalf("expected onChange callback to fire once, got %d", changes)
	}
	select {
	case reason := <-hostCancel:
		if reason != proto.TermExitDisabledOnNode {
			t.Fatalf("cancel reason = %q, want %q", reason, proto.TermExitDisabledOnNode)
		}
	case <-time.After(time.Second):
		t.Fatal("active host session must be kicked even when persist fails")
	}
}
