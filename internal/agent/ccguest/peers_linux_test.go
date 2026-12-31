//go:build linux

package ccguest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSSHInAContainerKnowsItsPeers(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ssh_config.d", "gpuworks.conf")
	if err := introducePeers(file); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != "Include /etc/gpuworks/access/ssh_config\n" {
		t.Errorf("configuration %q", got)
	}
	if err := os.WriteFile(file, []byte("the user's"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := introducePeers(file); err != nil || read(t, file) != "the user's" {
		t.Errorf("the user's file: %q, %v", read(t, file), err)
	}
}

func TestDockerOnTheNodesNetworkLeavesItAlone(t *testing.T) {
	file := filepath.Join(t.TempDir(), "docker", "daemon.json")
	if err := configureDocker(file, "", "", nil, true); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(read(t, file)), &got); err != nil {
		t.Fatal(err)
	}
	// Docker removes docker0, which is the node's, when told "none", and without
	// live-restore from its second start on.
	pools, _ := json.Marshal(got["default-address-pools"])
	if len(got) != 6 || got["live-restore"] != true || got["bridge"] != "gwcc-docker" || got["iptables"] != false || got["ip6tables"] != false || got["ip-forward"] != false ||
		string(pools) != `[{"base":"100.127.0.0/16","size":24},{"base":"100.126.0.0/16","size":24}]` {
		t.Errorf("configuration %v", got)
	}
}
