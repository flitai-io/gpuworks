// Package sshkeys is the SSH public keys accounts register: what a usable key
// is and how it is identified. The store keeps them, the API takes them, the
// SSH gateway looks a login's key up by fingerprint; all three use this
// package, so a key has one text form and one fingerprint. It does no I/O.
package sshkeys

import (
	"crypto/rsa"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Key is a public key an account registered.
type Key struct {
	ID       uint
	TenantID uint
	UserID   uint
	Name     string
	// PublicKey is the authorized_keys line without options or comment.
	PublicKey   string
	Fingerprint string // Fingerprint of the key
	CreatedAt   time.Time
}

// MaxPerAccount is how many keys an account may have.
const MaxPerAccount = 50

var (
	// ErrTooMany: the account has MaxPerAccount keys.
	ErrTooMany = errors.New("the account has as many keys as it may")
	// ErrTaken: the account registered this key already.
	ErrTaken = errors.New("the account has this key")
	// ErrMissing: the account has no such key.
	ErrMissing = errors.New("the account has no such key")
)

// Fingerprint identifies a key wherever one is looked up: "SHA256:...".
func Fingerprint(key ssh.PublicKey) string { return ssh.FingerprintSHA256(key) }

// Reasons of SSH_KEY_INVALID.
const (
	ReasonFormat  = "format"
	ReasonOptions = "options"
	ReasonType    = "type"
	ReasonWeak    = "weak"
)

const (
	minRSABits  = 2048
	maxKeyBytes = 16 << 10
)

func refuse(reason string) error {
	return messages.NewProductError(messages.ErrorSSHKeyInvalid, "the SSH public key is not usable ("+reason+")",
		map[string]any{"reason": reason})
}

// Parse reads one line of an authorized_keys or .pub file into a Key without
// an owner, named by the line's comment. Options are refused rather than
// dropped: whoever wrote from="..." expects it to hold.
func Parse(line string) (Key, error) {
	line = strings.TrimSpace(line)
	if len(line) > maxKeyBytes || strings.ContainsAny(line, "\r\n") {
		return Key{}, refuse(ReasonFormat)
	}
	key, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return Key{}, refuse(ReasonFormat)
	}
	if len(options) > 0 {
		return Key{}, refuse(ReasonOptions)
	}
	if reason := unusable(key); reason != "" {
		return Key{}, refuse(reason)
	}
	return Key{
		Name:        comment,
		PublicKey:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
		Fingerprint: Fingerprint(key),
	}, nil
}

// unusable says why a well-formed key is not accepted, "" when it is.
func unusable(key ssh.PublicKey) string {
	switch key.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256:
		return ""
	case ssh.KeyAlgoRSA:
		public, ok := key.(ssh.CryptoPublicKey)
		if !ok {
			return ReasonType
		}
		if r, ok := public.CryptoPublicKey().(*rsa.PublicKey); !ok || r.N.BitLen() < minRSABits {
			return ReasonWeak
		}
		return ""
	}
	return ReasonType
}

// Topic is the bus topic of changed keys: an event's key is the account's ID,
// its tenant the account's.
const Topic = "ssh_key"
