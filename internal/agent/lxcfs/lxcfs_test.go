package lxcfs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const table = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw
90 22 0:52 / /var/lib/lxcfs rw,nosuid,nodev,relatime shared:44 master:2 - fuse.lxcfs lxcfs rw,user_id=0,group_id=0,allow_other
91 22 0:53 / /mnt/x\040y rw - fuse.sshfs host:/ rw
`

func TestReadMounts(t *testing.T) {
	got, err := readMounts(strings.NewReader(table))
	if want := []mount{{device: "0:52", path: "/var/lib/lxcfs"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts = %+v, %v", got, err)
	}
}

func TestChangeFor(t *testing.T) {
	offered := []string{"/proc/meminfo", "/proc/stat"}
	on := func(device string, paths ...string) []mount {
		var out []mount
		for _, p := range paths {
			out = append(out, mount{device, p})
		}
		return out
	}
	for name, c := range map[string]struct {
		device    string
		offered   []string
		container []mount
		want      change
	}{
		"a new container":                 {"0:52", offered, nil, change{mount: offered}},
		"up to date":                      {"0:52", offered, on("0:52", "/proc/stat", "/proc/meminfo"), change{}},
		"no lxcfs and none before":        {"", nil, nil, change{}},
		"lxcfs was restarted":             {"0:60", offered, on("0:52", "/proc/meminfo", "/proc/stat"), change{mount: offered, unmount: offered}},
		"lxcfs is gone":                   {"", nil, on("0:52", "/proc/meminfo"), change{unmount: offered[:1]}},
		"cut short the last time":         {"0:52", offered, on("0:52", "/proc/meminfo"), change{mount: offered, unmount: offered[:1]}},
		"the old one is under the new":    {"0:60", offered, append(on("0:52", "/proc/stat"), on("0:60", offered...)...), change{mount: offered, unmount: []string{"/proc/stat", "/proc/meminfo", "/proc/stat"}}},
		"mounted twice of the same lxcfs": {"0:52", offered[:1], on("0:52", "/proc/meminfo", "/proc/meminfo"), change{mount: offered[:1], unmount: []string{"/proc/meminfo", "/proc/meminfo"}}},
	} {
		if got := changeFor(c.device, c.offered, c.container); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestHidesCPU(t *testing.T) {
	for name, c := range map[string]struct {
		comm, cmdline string
		want          bool
	}{
		"no option":       {"lxcfs", "/usr/bin/lxcfs\x00/var/lib/lxcfs\x00", true},
		"with the option": {"lxcfs", "/usr/bin/lxcfs\x00--enable-cfs\x00-l\x00/var/lib/lxcfs\x00", false},
		"another program": {"bash", "bash\x00lxcfs\x00", false},
	} {
		proc := t.TempDir()
		dir := filepath.Join(proc, "812")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for file, content := range map[string]string{"comm": c.comm + "\n", "cmdline": c.cmdline} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := hidesCPU(proc); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestShownFollowsTheLXCFSThatRuns(t *testing.T) {
	reads, hides := 0, true
	v := &Viewer{readHides: func() bool { reads++; return hides }}
	if got := v.shown("", nil); got != (Shown{}) || reads != 0 {
		t.Fatalf("no lxcfs: %+v after %d reads", got, reads)
	}
	for range 2 {
		if got := v.shown("0:52", files); got != (Shown{Memory: true}) || reads != 1 {
			t.Fatalf("without --enable-cfs: %+v after %d reads", got, reads)
		}
	}
	hides = false // restarted with the option: another device
	if got := v.shown("0:60", files); got != (Shown{Memory: true, CPU: true}) || reads != 2 {
		t.Fatalf("with --enable-cfs: %+v after %d reads", got, reads)
	}
}
