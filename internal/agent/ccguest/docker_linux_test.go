//go:build linux

package ccguest

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDockerInAContainerStaysOffTheSitesAddresses(t *testing.T) {
	for name, tc := range map[string]struct{ own, bip, base string }{
		"usual":       {"100.96.3.0/24", "100.127.0.1/24", "100.127.0.0/16"},
		"overlapping": {"100.127.3.0/24", "100.126.0.1/24", "100.126.0.0/16"},
		"no room":     {"100.64.0.0/10", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "docker", "daemon.json")
			if err := configureDocker(file, "", "10.0.0.2,10.0.0.3", []netip.Prefix{netip.MustParsePrefix(tc.own)}, false); err != nil {
				t.Fatal(err)
			}
			var got struct {
				BIP   string `json:"bip"`
				Pools []struct {
					Base string `json:"base"`
					Size int    `json:"size"`
				} `json:"default-address-pools"`
				DNS      []string `json:"dns"`
				DataRoot string   `json:"data-root"`
			}
			if err := json.Unmarshal([]byte(read(t, file)), &got); err != nil {
				t.Fatal(err)
			}
			base := ""
			if len(got.Pools) > 0 {
				base = got.Pools[0].Base
			}
			if got.BIP != tc.bip || base != tc.base || got.DataRoot != "" || !slices.Equal(got.DNS, []string{"10.0.0.2", "10.0.0.3"}) {
				t.Errorf("configuration %+v, want %s in %s", got, tc.bip, tc.base)
			}
		})
	}
}

func TestTheUsersDockerConfigurationStays(t *testing.T) {
	file := write(t, filepath.Join(t.TempDir(), "daemon.json"), "{}")
	if err := configureDocker(file, "", "", nil, false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != "{}" {
		t.Errorf("configuration became %s", got)
	}
}

// An image saved from a container has the configuration it was given there.
func TestTheConfigurationFollowsTheNetworkOfTheContainer(t *testing.T) {
	file := filepath.Join(t.TempDir(), "daemon.json")
	configure := func(onHost bool) string {
		t.Helper()
		if err := configureDocker(file, "", "", nil, onHost); err != nil {
			t.Fatal(err)
		}
		return read(t, file)
	}
	alone := configure(false)
	if onHost := configure(true); onHost == alone || !strings.Contains(onHost, `"bridge": "gwcc-docker"`) || strings.Contains(onHost, "bip") {
		t.Errorf("on the node's network: %s", onHost)
	}
	if again := configure(false); again != alone {
		t.Errorf("on its own network again: %s", again)
	}
	write(t, file, `{"debug": true}`)
	if got := configure(true); got != `{"debug": true}` {
		t.Errorf("what the user changed became %s", got)
	}
}

func TestDockerStartsWithoutWhatItRanBefore(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"run/docker/containerd", "run/sshd"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(root, "run/docker.pid"), "46")
	if err := os.MkdirAll(filepath.Join(root, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../run", filepath.Join(root, "var/run")); err != nil {
		t.Fatal(err)
	}
	if err := forgetRunning(root); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(filepath.Join(root, "run"))
	if err != nil || len(left) != 1 || left[0].Name() != "sshd" {
		t.Errorf("left in /run: %v (%v)", left, err)
	}
}

func TestCgroupsAreHandedOnOnlyFromTheContainersOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		self  string
		v2    bool
		moved bool
	}{
		"own":        {"0::/\n", true, true},
		"the node's": {"0::/system.slice/docker-1.scope\n", true, false},
		"v1":         {"4:memory:/docker/1\n", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			self := write(t, filepath.Join(t.TempDir(), "cgroup"), tc.self)
			if tc.v2 {
				write(t, filepath.Join(root, "cgroup.controllers"), "cpu memory\n")
				write(t, filepath.Join(root, "cgroup.procs"), "1\n")
				write(t, filepath.Join(root, "cgroup.subtree_control"), "")
			}
			// The kernel makes the files of a new cgroup; a plain directory has none.
			if err := os.Mkdir(filepath.Join(root, ownCgroup), 0o755); err != nil {
				t.Fatal(err)
			}
			procs := write(t, filepath.Join(root, ownCgroup, "cgroup.procs"), "")
			if err := nestCgroups(root, self); err != nil {
				t.Fatal(err)
			}
			if got := read(t, procs) == "1"; got != tc.moved {
				t.Errorf("processes moved: %v, want %v", got, tc.moved)
			}
			if tc.moved && read(t, filepath.Join(root, "cgroup.subtree_control")) == "" {
				t.Error("no controller handed on")
			}
		})
	}
}
