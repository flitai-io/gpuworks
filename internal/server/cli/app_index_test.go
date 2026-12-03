package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// app index build writes the index of every app below a directory, a
// second build over the first keeps its versions, and verify checks the
// directory and the bundle; a tampered file fails verify with its code.
func TestAppIndexBuildAndVerify(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	write := func(version string) {
		t.Helper()
		compose := "name: hello\n" +
			"x-gpuworks:\n  schema: 2\n  version: \"" + version + "\"\n  requires: {platform: \">=26.12\"}\n" +
			"  title: {en: Hello, zh: 你好}\n  description: {en: Hello, zh: 你好}\n" +
			"services:\n  web:\n    image: example/hello:" + version + "\n    x-gpuworks:\n      web: {health_path: /healthz}\n"
		if err := os.MkdirAll(filepath.Join(src, "hello"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "hello", "compose.yaml"), []byte(compose), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("0.2.0")
	t.Setenv("SOURCE_DATE_EPOCH", "1796126400")
	code, stdout, stderr := runApp(t, "index", "build", src, "--out", out)
	if code != 0 || stdout != "hello: 0.2.0\n"+out+": serial 1, 1 app\n" {
		t.Fatalf("build: %d %q %q", code, stdout, stderr)
	}
	code, stdout, _ = runApp(t, "lint", filepath.Join(src, "hello"))
	if code != 0 || !strings.Contains(stdout, "version: 0.2.0; requires platform: >=26.12\n") {
		t.Fatalf("lint: %d %q", code, stdout)
	}
	write("0.3.0")
	out2, bundle := t.TempDir(), filepath.Join(t.TempDir(), "apps-index.tar.gz")
	code, stdout, stderr = runApp(t, "index", "build", src, "--out", out2, "--base", out, "--bundle", bundle)
	if code != 0 || !strings.HasPrefix(stdout, "hello: 0.3.0, 0.2.0\n") || !strings.Contains(stdout, "serial 2") {
		t.Fatalf("second build: %d %q %q", code, stdout, stderr)
	}
	for _, target := range []string{out2, bundle} {
		code, stdout, stderr = runApp(t, "index", "verify", target)
		if code != 0 || !strings.Contains(stdout, "index serial 2 verifies (1 app, 2 versions)") {
			t.Fatalf("verify %s: %d %q %q", target, code, stdout, stderr)
		}
	}
	if err := os.WriteFile(filepath.Join(out2, "hello", "0.2.0", "compose.yaml"), []byte("# tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runApp(t, "index", "verify", out2)
	if code != 1 || !strings.Contains(stderr, "APP_INDEX_CHECKSUM") {
		t.Fatalf("tampered: %d %q", code, stderr)
	}
	if code, _, _ = runApp(t, "index", "verify", filepath.Join(out2, "missing")); code != 2 {
		t.Fatalf("missing: %d", code)
	}
	if code, _, _ = runApp(t, "index", "build", src); code != 2 {
		t.Fatalf("no --out: %d", code)
	}
}
