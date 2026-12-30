package ccentry

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"slices"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshgateway"
)

// Containers is the compute container service (*compute container.Service).
type Containers interface {
	Allow(c computecontainer.Caller, id string, a computecontainer.Action) (computecontainer.Row, error)
	PortGuard(id string, port int) (public bool, passwordHash string, err error)
	OpenTCPPort(id string, port int) error
	Dial(ctx context.Context, id string, port int) (net.Conn, error)
}

// Accounts finds who is signed in, and what is behind a port (*store.Store).
type Accounts interface {
	// SSHLoginsByFingerprintAcrossTenants are the accounts that registered
	// the key and may sign in now.
	SSHLoginsByFingerprintAcrossTenants(fingerprint string) ([]auth.Claims, error)
	// ConsoleLoginAcrossTenants is the account signed in with a console
	// session, false once it is not.
	ConsoleLoginAcrossTenants(ctx context.Context, session string) (auth.Claims, bool, error)
	// ComputeContainerBehindEntryPortAcrossTenants is the container and its port
	// that hold a port of the entry pool, or ccrow.ErrNotFound.
	ComputeContainerBehindEntryPortAcrossTenants(entry int) (id string, port int, err error)
}

// SSHAccess answers the SSH gateway.
type SSHAccess struct {
	Containers Containers
	Accounts   Accounts
	// Record notes who connects to what, before a byte goes through; ended
	// is told the bytes once it is over.
	Record func(ctx context.Context, login auth.Claims, sess sshgateway.Session) (ended func(in, out int64), err error)
}

var _ sshgateway.Access = SSHAccess{}

// KeyKnown reports whether an account that may sign in registered the key.
func (a SSHAccess) KeyKnown(_ context.Context, fingerprint string) (bool, error) {
	logins, err := a.Accounts.SSHLoginsByFingerprintAcrossTenants(fingerprint)
	return len(logins) > 0, err
}

// Authorize lets the key into container on behalf of an account that may
// connect to it and gave it the key. The owner is preferred to an administrator with the same key.
func (a SSHAccess) Authorize(_ context.Context, fingerprint, container string) (sshgateway.Grant, error) {
	logins, err := a.Accounts.SSHLoginsByFingerprintAcrossTenants(fingerprint)
	if err != nil {
		return sshgateway.Grant{}, err
	}
	var grants []uint
	var owner uint
	refused := sshgateway.ErrDenied
	for _, login := range logins {
		cc, err := a.Containers.Allow(computecontainer.CallerOf(login), container, computecontainer.ActionConnect)
		switch {
		case err == nil && !computecontainer.Opens(cc, login.UserID, fingerprint):
			refused = sshgateway.ErrKeyNotGiven
		case err == nil:
			grants, owner = append(grants, login.UserID), cc.UserID
		case errors.Is(err, ccrow.ErrState):
			refused = sshgateway.ErrNotRunning
		case !errors.Is(err, ccrow.ErrNotFound):
			return sshgateway.Grant{}, err
		}
	}
	if len(grants) == 0 {
		return sshgateway.Grant{}, refused
	}
	if slices.Contains(grants, owner) {
		return sshgateway.Grant{UserID: owner}, nil
	}
	return sshgateway.Grant{UserID: slices.MinFunc(grants, cmp.Compare[uint])}, nil
}

// Open connects to the platform's SSH server in the container.
func (a SSHAccess) Open(ctx context.Context, container string) (net.Conn, error) {
	return a.Containers.Dial(ctx, container, proto.ComputeContainerSSHPort)
}

// begin records a forwarded connection.
func (a SSHAccess) begin(ctx context.Context, sess sshgateway.Session) (func(in, out int64), error) {
	logins, err := a.Accounts.SSHLoginsByFingerprintAcrossTenants(sess.Fingerprint)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(logins, func(l auth.Claims) bool { return l.UserID == sess.UserID })
	if i < 0 {
		return nil, sshgateway.ErrDenied
	}
	ended, err := a.Record(ctx, logins[i], sess)
	if err != nil {
		return nil, err
	}
	return ended, nil
}

// HostKey is the gateway's host key. It is derived from the installation's
// master secret, so every member of a cluster answers with the same key and a
// restored backup keeps it.
func HostKey(master string) (ssh.Signer, error) {
	key, err := derivedKey(master, "gpuworks ssh gateway host key")
	if err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(key)
}

// ContainerHostKey is the private host key of a container's own SSH server, in
// PEM. Derived like the gateway's, it needs no storing, and stays the same
// when the container gets other cards or is made anew, so that a client never
// takes the container for another machine.
func ContainerHostKey(master, container string) (string, error) {
	key, err := derivedKey(master, "gpuworks compute container host key "+container)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

func derivedKey(master, purpose string) (ed25519.PrivateKey, error) {
	seed, err := hkdf.Key(sha256.New, []byte(master), nil, purpose, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
