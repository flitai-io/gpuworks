package store

import (
	"context"
	"errors"
	"testing"
)

// A dial that reached the node fills in its address only when it has none:
// an address an operator set while the dial was in flight stands.
func TestFillNodeServerDialAddress(t *testing.T) {
	s := newTestStore(t)
	n, _, err := s.CreateNodePending("dialed", "server_dial")
	if err != nil {
		t.Fatal(err)
	}
	address := func() string {
		t.Helper()
		got, err := s.NodeByUUID(n.UUID)
		if err != nil {
			t.Fatal(err)
		}
		return got.ServerDialAddress
	}
	if err := s.FillNodeServerDialAddress(n.UUID, "10.0.0.5:18800"); err != nil {
		t.Fatal(err)
	}
	if got := address(); got != "10.0.0.5:18800" {
		t.Fatalf("empty address filled with %q", got)
	}
	if err := s.SetNodeServerDialAddress(n.UUID, "10.0.0.6:18800"); err != nil {
		t.Fatal(err)
	}
	if err := s.FillNodeServerDialAddress(n.UUID, "10.0.0.5:18800"); err != nil {
		t.Fatal(err)
	}
	if got := address(); got != "10.0.0.6:18800" {
		t.Fatalf("an in-flight dial overwrote the operator's address: %q", got)
	}
	if err := s.FillNodeServerDialAddress("no-such-node", "10.0.0.5:18800"); err != nil {
		t.Fatalf("unknown node: %v", err)
	}
}

func TestServerDialEndpoint(t *testing.T) {
	s := newTestStore(t)
	n, token, err := s.CreateNodePending("dialed", "server_dial")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := s.CreateNodePending("other", "server_dial")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNodeServerDialAddress(other.UUID, "10.0.0.9:18800"); err != nil {
		t.Fatal(err)
	}
	check := func(step, wantAddr, wantSecret string) {
		t.Helper()
		addr, secret, err := s.ServerDialEndpoint(t.Context(), n.UUID)
		if err != nil || addr != wantAddr || secret != wantSecret {
			t.Fatalf("%s: addr=%q, secret as stored=%v, err=%v", step, addr, secret == wantSecret, err)
		}
	}
	check("no address yet", "", token)
	if err := s.SetNodeServerDialAddress(n.UUID, "10.0.0.5:18800"); err != nil {
		t.Fatal(err)
	}
	check("address set", "10.0.0.5:18800", token)
	_, rotated, err := s.RegenerateNodeToken(n.UUID)
	if err != nil {
		t.Fatal(err)
	}
	check("token rotated", "10.0.0.5:18800", rotated)
	// A row registered with only a token hash has no token to prove with.
	if err := s.db.Model(&Node{}).Where("uuid = ?", n.UUID).Update("token", legacyTokenPrefix+"x").Error; err != nil {
		t.Fatal(err)
	}
	check("only a hash", "10.0.0.5:18800", "")

	if _, _, err := s.ServerDialEndpoint(t.Context(), "no-such-node"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := s.ServerDialEndpoint(ctx, n.UUID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %v", err)
	}
}

func TestServerDialEndpointUsesReaderPool(t *testing.T) {
	s := openFileBackedTestStore(t)
	n, token, err := s.CreateNodePending("dialed", "server_dial")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNodeServerDialAddress(n.UUID, "10.0.0.5:18800"); err != nil {
		t.Fatal(err)
	}
	writerSQLDB, err := s.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := writerSQLDB.Close(); err != nil {
		t.Fatalf("close writer connection: %v", err)
	}
	addr, secret, err := s.ServerDialEndpoint(t.Context(), n.UUID)
	if err != nil || addr != "10.0.0.5:18800" || secret != token {
		t.Fatalf("ServerDialEndpoint after closing writer: addr=%q secret_match=%v err=%v", addr, secret == token, err)
	}
}
