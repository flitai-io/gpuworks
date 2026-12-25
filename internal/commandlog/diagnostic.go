package commandlog

import (
	"net/url"
	"regexp"
	"strings"
)

var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]+`)

// DiagnosticText removes URL credentials, query values and known inline secret formats.
func DiagnosticText(s string) string {
	if strings.Contains(s, "://") {
		s = urlInText.ReplaceAllStringFunc(s, func(raw string) string {
			u, err := url.Parse(raw)
			if err != nil {
				return Redacted
			}
			u.User = nil
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			u.RawFragment = ""
			return u.String()
		})
	}
	if strings.ContainsAny(s, " =:'\"") || strings.Contains(s, "sk-") || strings.Contains(s, "hf_") {
		if !plainDiagnosticMessage(s) {
			s = RedactScript(s)
		}
	}
	if len(s) > 8192 {
		return s[:8192] + "…"
	}
	return s
}

// Plain log titles cannot contain the punctuation of a supported credential
// form. PEM headers are the exception. Auth- or credential-looking phrases
// and all non-ASCII or punctuated input still take the normal redactor.
func plainDiagnosticMessage(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != ' ' && !(c >= 'A' && c <= 'Z') && !(c >= 'a' && c <= 'z') {
			return false
		}
	}
	lower := strings.ToLower(s)
	for _, term := range []string{"private key", "bearer", "basic", "auth", "secret", "password", "credential", "token"} {
		if strings.Contains(lower, term) {
			return false
		}
	}
	return true
}
