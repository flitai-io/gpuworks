package hub

import (
	"io"
	"net"
	"testing"
	"time"
)

// Accept the TCP connection but never send a challenge. Only cancellation
// can close this handshake before the 15 second authentication deadline.
func acceptStalledDial(t *testing.T, ln net.Listener) net.Conn {
	t.Helper()
	if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	raw, err := ln.Accept()
	if err != nil {
		t.Fatalf("did not dial %s: %v", ln.Addr(), err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return raw
}

func assertStalledDialClosed(t *testing.T, raw net.Conn) {
	t.Helper()
	if err := raw.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("stale handshake was not closed: %v", err)
	}
}

// The worker may already have listed this node when an operator moves it.
func TestServerDialReconnectIgnoresStaleDiscoveryAddress(t *testing.T) {
	h, node, token := newServerDialReconnectNode(t)
	old := listenForReconnect(t, h, node)
	stale := *node
	oldCount := serveReconnectAgent(t, old, node, token, nil, nil)
	current := listenForReconnect(t, h, node)
	newCount := serveReconnectAgent(t, current, node, token, nil, nil)
	h.ResetServerDialBackoff(node.UUID)
	if err := h.reconnectServerDialNode(t.Context(), &stale, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if oldCount.Load() != 0 || newCount.Load() != 1 || !h.Online(node.UUID) {
		t.Fatalf("ctrl accepts: old=%d new=%d online=%v", oldCount.Load(), newCount.Load(), h.Online(node.UUID))
	}
}

// The token can be rotated, and the address emptied, after the pass listed
// the node as well.
func TestServerDialReconnectUsesTheStoredTokenAndAddress(t *testing.T) {
	h, node, _ := newServerDialReconnectNode(t)
	ln := listenForReconnect(t, h, node)
	stale := *node
	_, rotated, err := h.store.RegenerateNodeToken(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	count := serveReconnectAgent(t, ln, node, rotated, nil, nil)
	if err := h.store.SetNodeServerDialAddress(node.UUID, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.reconnectServerDialNode(t.Context(), &stale, true, time.Time{}); err == nil || count.Load() != 0 {
		t.Fatalf("emptied address: err=%v, dials to the listed address=%d", err, count.Load())
	}
	if err := h.store.SetNodeServerDialAddress(node.UUID, ln.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if err := h.reconnectServerDialNode(t.Context(), &stale, true, time.Time{}); err != nil || !h.Online(node.UUID) {
		t.Fatalf("rotated token: err=%v online=%v", err, h.Online(node.UUID))
	}
}
