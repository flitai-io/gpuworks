package serverconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAppsAddrsExpandsRangesAndSinglePorts(t *testing.T) {
	got, err := AppsAddrs([]string{"192.0.2.10:28801-28803", " [fd00::1]:30000 "})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.0.2.10:28801", "192.0.2.10:28802", "192.0.2.10:28803", "[fd00::1]:30000"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("addrs = %v", got)
	}
	ports, err := AppsPorts([]string{"0.0.0.0:28801-28802"})
	if err != nil || !reflect.DeepEqual(ports, []int{28801, 28802}) {
		t.Fatalf("ports = %v, %v", ports, err)
	}
	if got, err := AppsAddrs(nil); err != nil || got != nil {
		t.Fatalf("empty = %v, %v", got, err)
	}
}

func TestAppsAddrsRejectsInvalidEntries(t *testing.T) {
	for entry, want := range map[string]string{
		"example.com:28801":          "not an IP",
		"28801":                      "not IP:port",
		"192.0.2.10:80":              "1024",
		"192.0.2.10:1023-1030":       "1024",
		"192.0.2.10:28810-28801":     "start ≤ end",
		"192.0.2.10:65535-65536":     "65535",
		"192.0.2.10:abc":             "invalid port",
		"192.0.2.10:28801-x":         "invalid port",
		"192.0.2.10:20000-20100":     "more than 100",
		"192.0.2.10:28801,28802":     "invalid port",
		"192.0.2.10:28801-28802-3":   "invalid port",
		"http://192.0.2.10:28801-10": "not IP:port",
	} {
		if _, err := AppsAddrs([]string{entry}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", entry, err, want)
		}
	}
	// Exactly the limit is fine; one more across entries is not.
	if _, err := AppsAddrs([]string{"192.0.2.10:20000-20099"}); err != nil {
		t.Fatalf("100 ports rejected: %v", err)
	}
	if _, err := AppsAddrs([]string{"192.0.2.10:20000-20099", "192.0.2.11:30000"}); err == nil {
		t.Fatal("101 ports accepted")
	}
	// A port is an instance's identity: the same port on two addresses
	// would be one instance twice.
	if _, err := AppsAddrs([]string{"192.0.2.10:28801-28805", "198.51.100.1:28805"}); err == nil || !strings.Contains(err.Error(), "28805") {
		t.Fatalf("duplicate port accepted: %v", err)
	}
}

func TestValidateAppsRejectsListenPorts(t *testing.T) {
	l := Listen{Console: []string{"192.0.2.10:8800"}, Gateway: []string{"203.0.113.5:28805"}}
	if err := ValidateApps([]string{"192.0.2.10:28801-28810"}, l); err == nil || !strings.Contains(err.Error(), "28805") {
		t.Fatalf("listen port shared with apps: %v", err)
	}
	// Listen binds 127.0.0.1 on every port it uses, so a different IP does
	// not avoid the clash either.
	if err := ValidateApps([]string{"198.51.100.1:8800"}, l); err == nil {
		t.Fatal("console port reused on another address")
	}
	if err := ValidateApps([]string{"192.0.2.10:28806-28810"}, l); err != nil {
		t.Fatal(err)
	}
	// Nothing to compare against before the first start detects listen.
	if err := ValidateApps([]string{"192.0.2.10:8800"}, Listen{}); err != nil {
		t.Fatal(err)
	}
}

func TestLoadValidatesAppsListenAndRenderRoundTrips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o664); err != nil {
			t.Fatal(err)
		}
	}
	write("listen:\n  console: [192.0.2.10:8800]\napps_listen: [\"192.0.2.10:28801-28810\"]\n")
	f, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.AppsListen, []string{"192.0.2.10:28801-28810"}) {
		t.Fatalf("apps_listen = %v", f.AppsListen)
	}
	raw, err := Render(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o664); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil || !reflect.DeepEqual(again, f) {
		t.Fatalf("round trip = %+v, %v\n%s", again, err, raw)
	}
	// Absent stays absent when rendered.
	raw, err = Render(File{Listen: Listen{Console: []string{"192.0.2.10:8800"}}})
	if err != nil || strings.Contains(string(raw), "apps_listen") {
		t.Fatalf("empty apps_listen rendered: %s %v", raw, err)
	}

	for content, want := range map[string]string{
		"listen:\n  console: [192.0.2.10:8800]\napps_listen: [\"192.0.2.10:8800\"]\n":      "already used",
		"listen:\n  console: [192.0.2.10:8800]\napps_listen: [\"host:28801\"]\n":           "not an IP",
		"listen:\n  console: [192.0.2.10:8800]\napps_listen: [\"192.0.2.10:443\"]\n":       "1024",
		"listen:\n  console: [192.0.2.10:8800]\napps_listn: [\"192.0.2.10:28801\"]\n":      "apps_listn",
		"listen:\n  console: [192.0.2.10:8800]\napps_listen: \"192.0.2.10:28801-28810\"\n": "cannot unmarshal",
	} {
		write(content)
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", content, err, want)
		}
	}
}
