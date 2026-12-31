package commandlog

import (
	"net/url"
	"strings"
	"testing"
)

// Reference for the diagnostic formatter before the plain-title fast path.
func fullDiagnosticText(s string) string {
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
	s = redactDiagnostic(s)
	if len(s) > 8192 {
		return s[:8192] + "…"
	}
	return s
}

func TestPlainDiagnosticTitlesMatchFullRedaction(t *testing.T) {
	forms := []string{
		"proxy response body copied", "closing local engine", "含空格的 日志",
		"Authorization: Bearer private-value", "Authorization: Basic dXNlcjpwdw==", "Bearer opaque", "Basic opaque",
		"--token value", "--PASSWORD=value", "--api-key 'with spaces'", "export CLIENT_SECRET=\"sensitive\"",
		"BEGIN PRIVATE KEY", "begin rsa private key", "-----BEGIN PRIVATE KEY-----\nprivate\n-----END PRIVATE KEY-----",
		"https://user:pw@mirror/file?signature=private#fragment", "ssh://user:pw@node?private=query",
		"safe text hf_12345678901234567890123456", "sk-12345678901234567890123456",
		`{"access_key":"private","model":"name"}`, "args(password='private')", "name TOKEN = private",
		"inline shell --token=value", "internal: authorization: bearer privateToken", strings.Repeat("a", 8193),
	}
	for _, first := range forms {
		for _, second := range forms {
			for _, join := range []string{"", " ", "\n", "; ", "=", "\t"} {
				input := first + join + second
				if got, want := DiagnosticText(input), fullDiagnosticText(input); got != want {
					t.Fatalf("redaction differs for %q", input)
				}
			}
		}
	}
	for _, phrase := range []string{"Authorization Bearer opaque", "basic opaque", "BEGIN PRIVATE KEY", "begin rsa private key", "passWord phrase", "bearer credential", "--token value", "含空格的 日志"} {
		if plainDiagnosticMessage(phrase) {
			t.Fatalf("ambiguous input used the title fast path: %q", phrase)
		}
	}
}

func TestDiagnosticTextMasksPrivateKeysHeadersAndPlatformTokens(t *testing.T) {
	for _, input := range []string{
		"gwp_hidden" + strings.Repeat("a", 37), "header gwp_hidden-1234567890ABCDEFG",
		"Bearer hidden", "Basic hidden", "basic\thidden", "bearer\thidden",
		"Cookie: session=hidden; other=hidden", "Set-Cookie: session=hidden; HttpOnly",
		"x-aPi-kEy: hidden", "nodeToken=hidden", "sessionCookie=hidden", "master_key=hidden",
		`{"clientSecret":"hidden","tokens":["hidden"]}`,
	} {
		if got := DiagnosticText(input); strings.Contains(got, "hidden") {
			t.Errorf("credential in %q survived: %q", input, got)
		}
	}
	for _, kind := range []string{"OPENSSH", "EC", "ENCRYPTED", "DSA", "RSA"} {
		input := "-----BEGIN " + kind + " PRIVATE KEY-----\nhidden\n-----END " + kind + " PRIVATE KEY-----"
		if got := DiagnosticText(input); strings.Contains(got, "hidden") {
			t.Errorf("%s private key survived: %q", kind, got)
		}
	}
	const usage = "max_tokens=512 prompt_tokens=23 tokenizer=fast"
	if got := DiagnosticText(usage); got != usage {
		t.Fatalf("token usage lost: %q", got)
	}
}
