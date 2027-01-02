package mfa

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	// RecoveryCodeCount is how many one-time recovery codes are issued when
	// a primary second factor is enrolled or when the account regenerates them.
	RecoveryCodeCount = 10
	// recoveryCodeChars is the length of one recovery code without the dash:
	// 10 symbols from a 32-character alphabet gives 50 bits of entropy per code.
	recoveryCodeChars = 10
	// crockfordAlphabet is Crockford Base32 without I/L/O/U (32 distinct
	// symbols), so each random byte's lower 5 bits maps uniformly with zero
	// modulo bias and printed codes avoid ambiguous characters.
	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// NewRecoveryCodes generates RecoveryCodeCount distinct one-time recovery codes
// formatted as XXXXX-XXXXX using crypto/rand and Crockford Base32 (50 bits of
// entropy per code).
func NewRecoveryCodes() ([]string, error) {
	return GenerateRecoveryCodes(RecoveryCodeCount)
}

// GenerateRecoveryCodes generates count distinct one-time recovery codes.
func GenerateRecoveryCodes(count int) ([]string, error) {
	if count <= 0 {
		return nil, fmt.Errorf("recovery code count must be positive, got %d", count)
	}
	seen := make(map[string]struct{}, count)
	out := make([]string, 0, count)
	var buf [recoveryCodeChars]byte
	for len(out) < count {
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, err
		}
		var raw [recoveryCodeChars]byte
		for i, b := range buf {
			raw[i] = crockfordAlphabet[b&31]
		}
		code := string(raw[:5]) + "-" + string(raw[5:])
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out, nil
}

// NormalizeRecoveryCode canonicalizes user input by trimming, uppercasing,
// and removing dashes and whitespace. Returns empty when the result is not a
// syntactically valid recovery code.
func NormalizeRecoveryCode(raw string) string {
	var b strings.Builder
	b.Grow(recoveryCodeChars)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '-' || c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if !strings.ContainsRune(crockfordAlphabet, rune(c)) {
			return ""
		}
		b.WriteByte(c)
	}
	if b.Len() != recoveryCodeChars {
		return ""
	}
	return b.String()
}

// HashRecoveryCode returns the lowercase SHA-256 hex digest of the normalized
// recovery code, or "" if raw is not a valid recovery code format.
func HashRecoveryCode(raw string) string {
	norm := NormalizeRecoveryCode(raw)
	if norm == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("gpuworks-mfa-recovery-v1:" + norm))
	return hex.EncodeToString(sum[:])
}
