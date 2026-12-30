package docker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPushImageLogsInForThatCommandOnly(t *testing.T) {
	for _, exit := range []string{"0", "1"} {
		log := t.TempDir()
		t.Setenv("LOG", log)
		installFakeDocker(t, `echo "$DOCKER_CONFIG" > "$LOG/dir"; cat "$DOCKER_CONFIG/config.json" > "$LOG/json"; echo "$*" > "$LOG/args"
echo "The push refers to repository [registry.example/saved]"
echo "denied: requested access to the resource is denied" >&2; exit `+exit)
		err := New().PushImage(authCtx(), "registry.example/saved:v1")
		if failed := exit == "1"; failed != (err != nil) || (failed && !strings.HasSuffix(err.Error(), ": denied: requested access to the resource is denied")) {
			t.Fatalf("exit %s: %v", exit, err)
		}
		read := func(name string) string {
			raw, _ := os.ReadFile(filepath.Join(log, name))
			return strings.TrimSpace(string(raw))
		}
		if read("args") != "push registry.example/saved:v1" || !strings.Contains(read("json"), `"registry.example":{"auth":`) {
			t.Fatalf("ran %q with %s", read("args"), read("json"))
		}
		if _, err := os.Stat(read("dir")); !os.IsNotExist(err) {
			t.Fatalf("the login is left behind: %v", err)
		}
	}
}
