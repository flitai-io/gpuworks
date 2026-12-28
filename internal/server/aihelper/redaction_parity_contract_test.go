package aihelper

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRedactionCanaryParity mirrors api.TestCrossSurfaceRedactionCanaryParity
// for aihelper's context redactor across multi-value flags, key=value flags,
// URL userinfo, non-sensitive env keys carrying Bearer headers, and HF tokens.
func TestRedactionCanaryParity(t *testing.T) {
	const (
		keyPrimary   = "sk-canary-primary-secret-1111"
		keySecondary = "canary-secondary-secret-2222"
		keyEquals    = "canary-equals-secret-3333"
		hfSecret     = "hf_CanaryTokenSecret444455556666"
		urlSecret    = "canary-url-pass-5555"
		bearerSecret = "canary-bearer-secret-6666"
	)
	canaries := []string{keyPrimary, keySecondary, keyEquals, hfSecret, urlSecret, bearerSecret}

	payload := map[string]any{
		"model": "org/model",
		"argv": []any{
			"vllm", "serve", "org/model",
			"--api-key", keyPrimary, keySecondary,
			"--hf-token=" + keyEquals,
			"--proxy-url", "https://alice:" + urlSecret + "@proxy.example.invalid:8443/v1",
		},
		"script": "curl -H 'Authorization: Bearer " + bearerSecret + "' https://alice:" + urlSecret + "@proxy.example.invalid/v1\n" +
			"vllm serve org/model --api-key " + keyPrimary + " " + keySecondary + " --hf-token=" + keyEquals,
		"env": map[string]any{
			"HF_TOKEN":     hfSecret,
			"PROXY_URL":    "https://alice:" + urlSecret + "@proxy.example.invalid:8443/v1",
			"EXTRA_HEADER": "Authorization: Bearer " + bearerSecret,
		},
	}

	got := redact(payload)
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal redacted payload: %v", err)
	}
	out := string(raw)
	for _, secret := range canaries {
		if strings.Contains(out, secret) {
			t.Errorf("aihelper.redact leaked canary secret %q in output:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "[redacted]") && !strings.Contains(out, "<redacted>") {
		t.Errorf("aihelper.redact output lacks any redaction marker:\n%s", out)
	}
	for _, keep := range []string{"org/model", "--api-key", "PROXY_URL", "EXTRA_HEADER"} {
		if !strings.Contains(out, keep) {
			t.Errorf("aihelper.redact dropped expected non-secret marker %q in output:\n%s", keep, out)
		}
	}
}
