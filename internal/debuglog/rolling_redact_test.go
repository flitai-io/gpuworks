package debuglog

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/commandlog"
)

func TestRollingRedactsCredentialFieldsAndGroupsWithoutHidingTokenCounts(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(newRollingHandler(&out))
	log.With("nodeToken", "hiddenNode").Debug("request", "bearerToken", "hiddenBearer", "credentials", "hiddenLogin",
		"clientSecret", "hiddenClient", "serviceAPIKey", "hiddenAPI", "credentialsFile", "hiddenFile",
		"tokenizer", "fast", "prompt_tokens", 23)
	log.WithGroup("registryCredentials").Debug("login", "value", "hiddenGroup")
	if got := out.String(); strings.Contains(got, "hidden") || strings.Count(got, commandlog.Redacted) != 7 ||
		!strings.Contains(got, "tokenizer=fast") || !strings.Contains(got, "prompt_tokens=23") {
		t.Fatalf("unexpected rolling output: %s", got)
	}
}

func TestRollingMasksSecretsWithoutHidingLaunchOptionsOrUsage(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(newRollingHandler(&out))
	for _, key := range []string{"nodeToken", "clientSecret", "secretKey", "dbPassword", "sessionCookie", "master_key", "ssh_key", "tls_key", "passwd", "jwt", "bearer", "credentials", "tokens", "secrets"} {
		log.Debug("connection", key, "hidden"+key)
	}
	log.Debug("launch", "argv", []string{"serve", "--api-key", "hiddenFirst", "hiddenSecond", "--port", "8000"}, "max_tokens", 512, "prompt_tokens", 42)
	got := out.String()
	if strings.Contains(got, "hidden") || !strings.Contains(got, "--port 8000") || !strings.Contains(got, "max_tokens=512") || !strings.Contains(got, "prompt_tokens=42") {
		t.Fatalf("unexpected rolling output: %s", got)
	}
}
