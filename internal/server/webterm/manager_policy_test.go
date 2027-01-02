package webterm

import (
	"errors"
	"sync"
	"testing"
)

type policyTestRepo struct {
	mu       sync.Mutex
	settings Settings
	nextID   uint
}

func (r *policyTestRepo) TerminalSettings() Settings {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settings
}

func (r *policyTestRepo) set(s Settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settings = s
}

func (r *policyTestRepo) CreateTerminalSession(rec *SessionRecord) (*SessionRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	rec.ID = r.nextID
	return rec, nil
}

func (r *policyTestRepo) CloseTerminalSession(uint, int64, int64, string) error { return nil }

func TestManagerPolicyAdmissionAndDisconnectWhere(t *testing.T) {
	repo := &policyTestRepo{
		settings: Settings{
			Enabled:          true,
			HostEnabled:      true,
			ContainerEnabled: true,
			AllowedCIDRs:     []string{"10.20.0.0/16"},
			IdleTimeoutMin:   15,
			GraceSec:         5,
			MaxPerNode:       4,
			MaxGlobal:        16,
		},
	}
	mgr := New(repo)

	base := Request{UserID: 1, Username: "admin", NodeUUID: "n1", Target: "host", ClientIP: "10.20.1.2", ClientAddr: "10.20.1.2"}

	// Source outside CIDR fails both Admits and Begin with ErrSourceNotAllowed.
	outside := base
	outside.ClientAddr = "203.0.113.5"
	if err := mgr.Admits(outside); !errors.Is(err, ErrSourceNotAllowed) {
		t.Fatalf("Admits(outside) = %v, want ErrSourceNotAllowed", err)
	}
	if _, err := mgr.Begin(outside); !errors.Is(err, ErrSourceNotAllowed) {
		t.Fatalf("Begin(outside) = %v, want ErrSourceNotAllowed", err)
	}

	// Unknown target is refused.
	unknown := base
	unknown.Target = "sidecar"
	if err := mgr.Admits(unknown); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Admits(unknown target) = %v, want ErrDisabled", err)
	}

	// Host disabled refuses host but admits container.
	repo.set(Settings{
		Enabled: true, HostEnabled: false, ContainerEnabled: true,
		AllowedCIDRs: []string{"10.20.0.0/16"}, IdleTimeoutMin: 15, GraceSec: 5, MaxPerNode: 4, MaxGlobal: 16,
	})
	if err := mgr.Admits(base); !errors.Is(err, ErrHostDisabled) {
		t.Fatalf("Admits(host disabled) = %v, want ErrHostDisabled", err)
	}
	ctrReq := base
	ctrReq.Target = "container"
	ctrReq.Ref = "ctr-1"
	if err := mgr.Admits(ctrReq); err != nil {
		t.Fatalf("Admits(container while host disabled) = %v", err)
	}

	// Container disabled refuses container but admits host.
	repo.set(Settings{
		Enabled: true, HostEnabled: true, ContainerEnabled: false,
		AllowedCIDRs: []string{"10.20.0.0/16"}, IdleTimeoutMin: 15, GraceSec: 5, MaxPerNode: 4, MaxGlobal: 16,
	})
	if err := mgr.Admits(ctrReq); !errors.Is(err, ErrContainerDisabled) {
		t.Fatalf("Admits(container disabled) = %v, want ErrContainerDisabled", err)
	}
	if err := mgr.Admits(base); err != nil {
		t.Fatalf("Admits(host while container disabled) = %v", err)
	}

	// Re-enable both and verify DisconnectWhere kicks only sessions matching predicate.
	repo.set(Settings{
		Enabled: true, HostEnabled: true, ContainerEnabled: true,
		AllowedCIDRs: []string{"10.20.0.0/16"}, IdleTimeoutMin: 15, GraceSec: 5, MaxPerNode: 4, MaxGlobal: 16,
	})
	sHost, err := mgr.Begin(base)
	if err != nil {
		t.Fatalf("Begin host: %v", err)
	}
	defer sHost.Close(ReasonClientClosed)
	sCtr, err := mgr.Begin(ctrReq)
	if err != nil {
		t.Fatalf("Begin container: %v", err)
	}
	defer sCtr.Close(ReasonClientClosed)

	kicked := mgr.DisconnectWhere(func(s *Session) bool { return s.Target == "host" }, ReasonPolicyClosed)
	if kicked != 1 {
		t.Fatalf("DisconnectWhere kicked = %d, want 1", kicked)
	}
	select {
	case <-sHost.Kicked():
	default:
		t.Fatal("host session should be kicked")
	}
	if sHost.KickReason() != ReasonPolicyClosed {
		t.Fatalf("host kick reason = %q, want %q", sHost.KickReason(), ReasonPolicyClosed)
	}
	select {
	case <-sCtr.Kicked():
		t.Fatal("container session should remain alive")
	default:
	}
}
