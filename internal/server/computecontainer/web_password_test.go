package computecontainer

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// JupyterLab and code-server both read an encoded argon2id hash; the official
// images hand them the file as it is.
func TestWebPasswordIsAHashTheWebInterfacesRead(t *testing.T) {
	hash, err := passwordHash("web_password", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") || len(hash) > 192 {
		t.Fatalf("hash %q: not an encoded argon2id hash that fits its column", hash)
	}
	if !auth.VerifyPassword("correct horse", hash) || auth.VerifyPassword("correct horsf", hash) {
		t.Fatal("the hash does not tell the password from another")
	}
	if hash, err := passwordHash("web_password", ""); err != nil || hash != "" {
		t.Fatalf("no password: %q, %v", hash, err)
	}
	for _, bad := range []string{"1234567", strings.Repeat("a", 129)} {
		if _, err := passwordHash("web_password", bad); err == nil {
			t.Errorf("a password of %d bytes was accepted", len(bad))
		}
	}
}
