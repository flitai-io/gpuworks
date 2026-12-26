package app

import (
	"bytes"
	"testing"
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
