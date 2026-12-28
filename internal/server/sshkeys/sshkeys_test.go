package sshkeys

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func reasonOf(t *testing.T, err error) string {
	t.Helper()
	var p *messages.ProductError
	if !errors.As(err, &p) {
		t.Fatalf("not a coded refusal: %v", err)
	}
	return p.Params()["reason"].(string)
}

func TestParse(t *testing.T) {
	line := func(public any) string {
		k, err := ssh.NewPublicKey(public)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	}
	ed, _, _ := ed25519.GenerateKey(rand.Reader)
	good := line(ed)
	key, err := Parse(good + " me@laptop\n")
	if err != nil || key.Name != "me@laptop" || key.PublicKey != good || !strings.HasPrefix(key.Fingerprint, "SHA256:") {
		t.Fatalf("%+v %v", key, err)
	}
	weak, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for raw, reason := range map[string]string{
		"": "format", "ssh-ed25519 AAAA": "format", good + "\n" + good: "format",
		`from="10.0.0.1" ` + good: "options", line(&weak.PublicKey): "weak",
		"-----BEGIN OPENSSH PRIVATE KEY-----": "format",
	} {
		if _, err := Parse(raw); err == nil || reasonOf(t, err) != reason {
			t.Errorf("%.40q: %v, want %s", raw, err, reason)
		}
	}
}
