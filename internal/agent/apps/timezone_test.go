package apps

import (
	"errors"
	"io/fs"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestHostTimezone(t *testing.T) {
	missing := func(string) ([]byte, error) { return nil, fs.ErrNotExist }
	noLink := func(string) (string, error) { return "", errors.New("readlink /etc/localtime: invalid argument") }
	file := func(content string) func(string) ([]byte, error) {
		return func(name string) ([]byte, error) {
			if name != "/etc/timezone" {
				t.Fatalf("read %s", name)
			}
			return []byte(content), nil
		}
	}
	link := func(target string) func(string) (string, error) {
		return func(name string) (string, error) {
			if name != "/etc/localtime" {
				t.Fatalf("readlink %s", name)
			}
			return target, nil
		}
	}
	for _, tc := range []struct {
		name     string
		readFile func(string) ([]byte, error)
		readlink func(string) (string, error)
		want     string
	}{
		{"debian /etc/timezone", file("Asia/Shanghai\n"), noLink, "Asia/Shanghai"},
		{"timezone file wins over the link", file("Europe/Berlin"), link("/usr/share/zoneinfo/Asia/Tokyo"), "Europe/Berlin"},
		{"link on linux", missing, link("/usr/share/zoneinfo/America/Chicago"), "America/Chicago"},
		{"relative link", missing, link("../usr/share/zoneinfo/Asia/Shanghai"), "Asia/Shanghai"},
		{"link on macos", missing, link("/var/db/timezone/zoneinfo/Asia/Shanghai"), "Asia/Shanghai"},
		{"posix variant", missing, link("/usr/share/zoneinfo/posix/Etc/GMT+8"), "Etc/GMT+8"},
		{"utc", missing, link("/usr/share/zoneinfo/UTC"), "UTC"},
		{"garbage file falls back to the link", file("not a zone; echo x"), link("/usr/share/zoneinfo/Asia/Shanghai"), "Asia/Shanghai"},
		{"empty file, regular localtime", file("  \n"), noLink, ""},
		{"link outside zoneinfo", missing, link("/etc/localtime.real"), ""},
		{"link to zoneinfo itself", missing, link("/usr/share/zoneinfo/"), ""},
		{"nothing", missing, noLink, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hostTimezone(tc.readFile, tc.readlink); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildWorkloadTimezone(t *testing.T) {
	ws := buildWorkload(proto.AppDesiredState{ID: testID}, "img", nil, proto.NetworkConfig{}, "", "Asia/Shanghai")
	if ws.Env["TZ"] != "Asia/Shanghai" {
		t.Fatalf("TZ = %q", ws.Env["TZ"])
	}
	// The app's own TZ wins.
	ws = buildWorkload(proto.AppDesiredState{ID: testID, Env: map[string]string{"TZ": "UTC"}}, "img", nil, proto.NetworkConfig{}, "", "Asia/Shanghai")
	if ws.Env["TZ"] != "UTC" {
		t.Fatalf("TZ = %q", ws.Env["TZ"])
	}
	// No zone known: none set.
	ws = buildWorkload(proto.AppDesiredState{ID: testID}, "img", nil, proto.NetworkConfig{}, "", "")
	if _, ok := ws.Env["TZ"]; ok {
		t.Fatalf("TZ set without a zone: %v", ws.Env)
	}
}

// The manager gives a container the node's zone as its Config reads it.
func TestManagerPassesTheNodeTimezone(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Timezone = func() string { return "Europe/Berlin" } })
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppRunning, "")
	if got := h.driver.lastRun().Env["TZ"]; got != "Europe/Berlin" {
		t.Fatalf("TZ = %q", got)
	}
}
