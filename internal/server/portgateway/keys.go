package portgateway

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"
)

// How long a ticket may take from the console to the port, and how long a
// browser stays signed in to a port before it needs another one.
const (
	ticketLife = time.Minute
	cookieLife = 12 * time.Hour
)

// What a sealed value is for: one kind never opens as the other.
const (
	forTicket = "ticket"
	forCookie = "cookie"
)

// Keys seals the tickets that sign a browser in to a private port and the
// cookies it gets for them. Every member of a cluster derives the same key, so
// any of them opens what another sealed, and nothing is stored.
type Keys struct {
	aead cipher.AEAD
	now  func() time.Time
}

// grant is what is sealed: a login's way into one port.
type grant struct {
	Target
	Login   string `json:"l"`
	Expires int64  `json:"e"`
	// Nonce tells tickets apart, so that each is taken once.
	Nonce string `json:"n"`
}

// NewKeys derives the keys from the installation's master secret.
func NewKeys(master string) *Keys {
	// None of these fails for a 32-byte key.
	key, _ := hkdf.Key(sha256.New, []byte(master), nil, "gpuworks container port grants", 32)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCMWithRandomNonce(block)
	return &Keys{aead: aead, now: time.Now}
}

// Ticket signs login, the caller's console session, in to t once and soon.
func (k *Keys) Ticket(t Target, login string) string {
	return k.seal(forTicket, grant{Target: t, Login: login, Nonce: rand.Text()}, ticketLife)
}

func (k *Keys) seal(purpose string, g grant, life time.Duration) string {
	g.Expires = k.now().Add(life).Unix()
	plain, _ := json.Marshal(g) // strings and numbers
	return base64.RawURLEncoding.EncodeToString(k.aead.Seal(nil, nil, plain, []byte(purpose)))
}

// open reads a sealed value; false when it is not ours, is for something else
// or has expired.
func (k *Keys) open(purpose, sealed string) (g grant, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		return grant{}, false
	}
	plain, err := k.aead.Open(nil, nil, raw, []byte(purpose))
	if err != nil || json.Unmarshal(plain, &g) != nil || k.now().Unix() >= g.Expires {
		return grant{}, false
	}
	return g, true
}
