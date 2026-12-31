package ccnet

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testPool = netip.MustParsePrefix("100.96.0.0/16")

// nerdctlCLI answers as nerdctl 2.4 does: inspect of an unknown network
// fails, and create writes a CNI configuration with a bridge name of its own.
func nerdctlCLI(t *testing.T, dir string, created *int) Runner {
	path := filepath.Join(dir, "nerdctl-"+Network+".conflist")
	return func(_ context.Context, _, name string, args ...string) (string, error) {
		switch {
		case name == "ip":
			return "", nil
		case args[1] == "inspect":
			if _, err := os.Stat(path); err != nil {
				return `level=fatal msg="no network found matching: ` + Network + `"`, errors.New("exit status 1")
			}
			return "[{}]", nil
		case strings.Contains(strings.Join(args, " "), "--opt"):
			return `level=fatal msg="unsupported \"bridge\" network option"`, errors.New("exit status 1")
		}
		*created++
		conf := `{"cniVersion":"1.0.0","name":"` + Network + `","nerdctlID":"c84c","plugins":[` +
			`{"type":"bridge","bridge":"br-c84c7f1415cd","isGateway":true,"ipam":{"type":"host-local"}},{"type":"firewall"}]}`
		return "c84c\n", os.WriteFile(path, []byte(conf), 0o644)
	}
}

// configIn is a driver that finds the configuration in dir.
func configIn(dir string) func(context.Context, string) (string, error) {
	return func(_ context.Context, network string) (string, error) {
		return filepath.Join(dir, "nerdctl-"+network+".conflist"), nil
	}
}

func TestCNINetworkGetsOurBridgeAndKeepsContainersApart(t *testing.T) {
	dir, created := t.TempDir(), 0
	for range 2 {
		if err := EnsureCNINetwork(t.Context(), nerdctlCLI(t, dir, &created), "nerdctl", configIn(dir), testPool); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "nerdctl-"+Network+".conflist"))
	if err != nil || created != 1 {
		t.Fatalf("created %d, %v", created, err)
	}
	var conf struct {
		ID      string `json:"nerdctlID"`
		Plugins []struct {
			Type, Bridge  string
			PortIsolation bool `json:"portIsolation"`
			IsGateway     bool `json:"isGateway"`
		}
	}
	if err := json.Unmarshal(data, &conf); err != nil {
		t.Fatal(err)
	}
	if conf.ID != "c84c" || len(conf.Plugins) != 2 || conf.Plugins[0].Bridge != Bridge || !conf.Plugins[0].PortIsolation ||
		!conf.Plugins[0].IsGateway {
		t.Fatalf("configuration = %s", data)
	}
}

func TestCNINetworkFailures(t *testing.T) {
	refused := func(context.Context, string, string, ...string) (string, error) {
		return "permission denied", errors.New("exit status 1")
	}
	if err := EnsureCNINetwork(t.Context(), refused, "nerdctl", configIn(t.TempDir()), testPool); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("err = %v", err)
	}
	// The CLI keeps its configuration elsewhere: not usable unisolated.
	created := 0
	if err := EnsureCNINetwork(t.Context(), nerdctlCLI(t, t.TempDir(), &created), "nerdctl", configIn(t.TempDir()), testPool); err == nil {
		t.Fatal("a network whose configuration was not found was accepted")
	}
	unknown := func(context.Context, string) (string, error) { return "", errors.New("not listed") }
	if err := EnsureCNINetwork(t.Context(), nerdctlCLI(t, t.TempDir(), &created), "nerdctl", unknown, testPool); err == nil || !strings.Contains(err.Error(), "not listed") {
		t.Fatalf("err = %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nerdctl-"+Network+".conflist"), []byte(`{"plugins":[{"type":"macvlan"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCNINetwork(t.Context(), nerdctlCLI(t, dir, &created), "nerdctl", configIn(dir), testPool); err == nil {
		t.Fatal("a network without a bridge was accepted")
	}
}
