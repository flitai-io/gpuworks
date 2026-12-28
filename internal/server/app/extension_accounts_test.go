package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/accounts"
)

// The redeemer's keys are derived from the master key, each under its own
// purpose: neither is empty, they differ, so a refusal cookie is not signed
// with the key the binding handles are made with, and the same master gives
// the same keys, as every member of a cluster must.
func TestTheRedeemerKeysAreDerivedApartFromTheMasterKey(t *testing.T) {
	a, err := newSignInRedeemer(nil, "master-key-one")
	if err != nil {
		t.Fatal(err)
	}
	if len(a.BindingKey()) != 32 || len(a.RefusalKey()) != 32 {
		t.Fatalf("key lengths %d %d, want 32", len(a.BindingKey()), len(a.RefusalKey()))
	}
	if bytes.Equal(a.BindingKey(), a.RefusalKey()) {
		t.Fatal("the binding key signs refusals too")
	}
	again, err := newSignInRedeemer(nil, "master-key-one")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.BindingKey(), again.BindingKey()) || !bytes.Equal(a.RefusalKey(), again.RefusalKey()) {
		t.Fatal("the same master key derived other keys")
	}
	other, err := newSignInRedeemer(nil, "master-key-two")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a.BindingKey(), other.BindingKey()) || bytes.Equal(a.RefusalKey(), other.RefusalKey()) {
		t.Fatal("another master key derived the same keys")
	}
}

func TestHostDynamicSignInAndAccessAddress(t *testing.T) {
	a, _ := newTestApp(t, "gpuworks-test-password-2026")
	reg := accounts.NewRegistry(a.store.AccountsStore(), "", nil)
	set := &extensionSet{accounts: reg}
	h := &Host{name: "sso", st: a.store, reg: set}
	other := &Host{name: "other_mod", st: a.store, reg: set}

	// SyncSignInSources is refused before EnableDynamicSignIn is called.
	if err := h.SyncSignInSources([]string{"dingtalk_hq"}, nil, nil); err == nil {
		t.Fatal("SyncSignInSources succeeded without EnableDynamicSignIn")
	}

	h.EnableDynamicSignIn()
	if !reg.DynamicSignInEnabled() || !reg.SignInEnabled() {
		t.Fatal("EnableDynamicSignIn did not enable dynamic sign-in")
	}
	set.closed = true

	// Another module that did not opt in is still refused.
	if err := other.SyncSignInSources([]string{"beta"}, nil, nil); err == nil {
		t.Fatal("SyncSignInSources succeeded for a module that did not call EnableDynamicSignIn")
	}

	// EnableDynamicSignIn after Init panics with ErrHostClosed.
	var panicked string
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = r.(string)
			}
		}()
		h.EnableDynamicSignIn()
	}()
	if !strings.Contains(panicked, ErrHostClosed.Error()) {
		t.Fatalf("EnableDynamicSignIn after Init panic = %q", panicked)
	}

	// SyncSignInSources works after Init.
	err := h.SyncSignInSources([]string{"dingtalk_hq"}, []SignInEntry{{
		Source:       "dingtalk_hq",
		Label:        "DingTalk HQ",
		Start:        "/x/sso/dingtalk_hq/start",
		StartPattern: "/x/sso/{source}/start",
	}}, map[string][]string{"dingtalk_hq": {"branch"}})
	if err != nil {
		t.Fatalf("SyncSignInSources after Init = %v", err)
	}
	if !reg.Owns("sso", "dingtalk_hq") || !reg.OnPage("dingtalk_hq", "branch") || reg.OnPage("dingtalk_hq", "default") {
		t.Fatal("SyncSignInSources did not update registry")
	}

	// AccessAddress reads configured access address and respects cancelled context.
	ctx := context.Background()
	if got, err := h.AccessAddress(ctx); err != nil || got != "" {
		t.Fatalf("unset AccessAddress = %q %v", got, err)
	}
	if err := a.store.SetAccessAddress(ctx, "https://gpu.example.com", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := h.AccessAddress(ctx); err != nil || got != "https://gpu.example.com" {
		t.Fatalf("set AccessAddress = %q %v", got, err)
	}
	if err := a.store.ClearAccessAddress(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := h.AccessAddress(ctx); err != nil || got != "" {
		t.Fatalf("cleared AccessAddress = %q %v", got, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.AccessAddress(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled AccessAddress err = %v, want context.Canceled", err)
	}
}
