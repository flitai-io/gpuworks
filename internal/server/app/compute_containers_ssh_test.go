package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A server with the compute containers section answers SSH with keys accounts
// registered, and lets go of the port when it stops.
func TestServerRunsTheSSHGatewayItsConfigurationNames(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	a, err := New(Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminUser: "admin", AdminPassword: "gpuworks-test-password-2026",
		ComputeContainers: serverconfig.ComputeContainers{SSHListen: []string{addr}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	dial := func() (*ssh.Client, error) {
		return ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "gw", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
	}
	// Up, it refuses a key nobody registered.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		_, err := dial()
		if err != nil && strings.Contains(err.Error(), "unable to authenticate") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gateway does not answer: %v", err)
		}
	}
	admin, err := a.store.UserByID(1)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sshkeys.Parse(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if err != nil {
		t.Fatal(err)
	}
	key.UserID, key.Name = admin.ID, "laptop"
	if _, err := a.store.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).InTenant(store.DefaultTenantID).AddSSHKey(key); err != nil {
		t.Fatal(err)
	}
	client, err := dial()
	if err != nil {
		t.Fatalf("a registered key: %v", err)
	}
	if _, err := client.Dial("tcp", "cc-0123456789ab:22"); err == nil || !strings.Contains(err.Error(), "no such container") {
		t.Fatalf("a container that does not exist: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the server does not stop with an SSH connection open")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the port is still taken: %v", err)
	}
	_ = l.Close()
}
