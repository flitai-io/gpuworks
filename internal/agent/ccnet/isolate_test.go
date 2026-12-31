package ccnet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bridgeTree is a host with the bridge's ports; a port without a flag is one
// of a kernel that cannot isolate.
func bridgeTree(t *testing.T, filtered string, ports map[string]string) string {
	t.Helper()
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for port, flag := range ports {
		file := "isolated"
		if flag == "" {
			file = "state"
		}
		write(filepath.Join(root, "sys/class/net", Bridge, "brif", port, file), flag)
	}
	if filtered != "" {
		write(filepath.Join(root, "proc/sys/net/bridge/bridge-nf-call-iptables"), filtered)
	}
	return root
}

func TestEveryPortOfTheBridgeIsIsolated(t *testing.T) {
	root := bridgeTree(t, "0\n", map[string]string{"veth1": "0\n", "veth2": "1\n"})
	if err := IsolatePorts(root); err != nil {
		t.Fatal(err)
	}
	for _, port := range []string{"veth1", "veth2"} {
		flag, err := os.ReadFile(filepath.Join(root, "sys/class/net", Bridge, "brif", port, "isolated"))
		if err != nil || !strings.HasPrefix(string(flag), "1") {
			t.Errorf("%s isolated = %q, %v", port, flag, err)
		}
	}
}

func TestPortsThatCannotBeIsolatedAreReported(t *testing.T) {
	ports := map[string]string{"veth1": "0\n", "veth2": ""}
	for filtered, fails := range map[string]bool{"": true, "0\n": true, "1\n": false} {
		err := IsolatePorts(bridgeTree(t, filtered, ports))
		if (err != nil) != fails {
			t.Errorf("bridge-nf-call-iptables %q: err = %v", filtered, err)
		}
		if err != nil && !strings.Contains(err.Error(), "veth2") {
			t.Errorf("err does not name the port: %v", err)
		}
	}
	if err := IsolatePorts(t.TempDir()); err != nil {
		t.Errorf("no bridge yet: %v", err)
	}
}
