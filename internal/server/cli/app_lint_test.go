package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runApp(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = appCommand(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestAppLintAcceptsAValidAppAndPrintsTheNotes(t *testing.T) {
	dir := filepath.Join("..", "..", "appspec", "testdata", "gpu-burn")
	code, out, errOut := runApp(t, "lint", dir)
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	file := filepath.Join(dir, "compose.yaml")
	want := file + ": app gpu-burn is valid (resident service: web; jobs: burn)\n" +
		"note: services.web.ports: accepted, ignored on the platform: the platform runs containers in the host network and opens the web entry itself; ports only publishes the web port under plain compose\n" +
		"note: services.burn.deploy: accepted, ignored on the platform: the platform's scheduler assigns the job's devices; this stanza only gives the job GPUs under plain compose\n"
	if out != want {
		t.Fatalf("stdout =\n%s\nwant\n%s", out, want)
	}
	code, out, _ = runApp(t, "lint", filepath.Join("..", "..", "appspec", "testdata", "job-only"))
	if code != 0 || !strings.Contains(out, "app dataset-tools is valid (resident service: none; jobs: convert)") || strings.Contains(out, "note:") {
		t.Fatalf("job-only: exit %d\n%s", code, out)
	}
}

func TestAppLintNotesAJobThatRunsOnTheHostNetworkWithoutAskingForIt(t *testing.T) {
	compose := func(extra string) string {
		return "name: eval\n" +
			"x-gpuworks: {schema: 2, title: {en: E, zh: E}, description: {en: E, zh: E}}\n" +
			"services:\n" +
			"  score:\n" +
			"    image: example/score:1\n" +
			"    profiles: [job]\n" +
			"    environment:\n" +
			"      - BASE=${GPUWORKS_GATEWAY_URL:-http://localhost:8000/v1}\n" +
			"    x-gpuworks:\n" +
			"      gateway: true\n" +
			"      job:\n" +
			"        title: {en: Score, zh: Score}\n" +
			"        gpus: {min: 0}\n" + extra
	}
	note := "note: services.score.x-gpuworks.job: runs on the host network on the platform: the job declares gateway, " +
		"whose node-local endpoint (http://127.0.0.1:<port>) only the node's network reaches\n"
	for _, tc := range []struct {
		name, extra string
		noted       bool
	}{
		{"bridged in the file", "", true},
		{"host in the file", "        network: host\n", false},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose(tc.extra)), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := runApp(t, "lint", dir)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: exit %d, stderr %q\n%s", tc.name, code, errOut, out)
		}
		if strings.Contains(out, note) != tc.noted {
			t.Fatalf("%s: noted = %v, want %v\n%s", tc.name, !tc.noted, tc.noted, out)
		}
	}
}

// A source of a service's image is used for it; a source in another
// repository is noted (it can only serve a workspace the app creates); a
// source in a service image's repository with another tag is a problem.
func TestAppLintChecksTheImageSources(t *testing.T) {
	compose := func(sources ...string) string {
		return "name: lab\n" +
			"x-gpuworks:\n  schema: 2\n  title: {en: L, zh: L}\n  description: {en: L, zh: L}\n" +
			"  image_sources: [" + strings.Join(sources, ", ") + "]\n" +
			"services:\n  web:\n    image: gpuworks/app-workspaces:0.1.3\n    x-gpuworks:\n      web: {health_path: /healthz}\n"
	}
	lint := func(text string) (int, string) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		code, out, errOut := runApp(t, "lint", dir)
		if errOut != "" {
			t.Fatalf("stderr %q", errOut)
		}
		return code, out
	}
	code, out := lint(compose("quay.io/gpuworks/app-workspaces:0.1.3", "quay.io/gpuworks/app-workspaces-ssh-base:0.1.3"))
	note := "note: x-gpuworks.image_sources[1]: quay.io/gpuworks/app-workspaces-ssh-base:0.1.3 names none of the services' images; " +
		"the platform uses it only for a workspace the app creates with the image it names\n"
	if code != 0 || !strings.Contains(out, note) || strings.Contains(out, "image_sources[0]") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	code, out = lint(compose("quay.io/gpuworks/app-workspaces:0.1.2"))
	if code != 1 || !strings.Contains(out, ": x-gpuworks.image_sources[0]: APP_IMAGE_SOURCE_MISMATCH: ") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestAppLintPrintsEveryProblem(t *testing.T) {
	dir := t.TempDir()
	compose := "name: Demo\n" +
		"x-gpuworks: {schema: 1, title: {en: D, zh: D}, description: {en: D, zh: D}}\n" +
		"services:\n" +
		"  web:\n" +
		"    image: example/web:1\n" +
		"    ports: [\"8080:8080\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runApp(t, "lint", dir)
	file := filepath.Join(dir, "compose.yml")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	wantPrefixes := []string{
		file + ":1:7: name: APP_NAME_INVALID: ",
		file + ":2:22: x-gpuworks.schema: APP_SCHEMA_UNSUPPORTED: ",
		file + ":6:5: services.web.ports: APP_PORTS_WITHOUT_WEB: ",
		file + ": 3 problems",
	}
	if len(lines) != len(wantPrefixes) {
		t.Fatalf("stdout =\n%s", out)
	}
	for i, prefix := range wantPrefixes {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Fatalf("line %d = %q, want prefix %q", i, lines[i], prefix)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runApp(t, "lint", dir); code != 1 || !strings.HasPrefix(out, file+": (file): APP_FILE_EMPTY: ") || !strings.HasSuffix(out, ": 1 problem\n") {
		t.Fatalf("empty file: exit %d\n%s", code, out)
	}
}

func TestAppLintRefusesWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing directory", []string{"lint", filepath.Join(dir, "nope")}, "no such file or directory"},
		{"no compose file", []string{"lint", dir}, "no compose.yaml or compose.yml in the directory"},
		{"no directory given", []string{"lint"}, "usage:"},
		{"two directories", []string{"lint", dir, dir}, "usage:"},
		{"unknown flag", []string{"lint", "--strict", dir}, "flag provided but not defined"},
		{"unknown subcommand", []string{"check", dir}, `unknown app subcommand "check"`},
		{"no subcommand", nil, "usage:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runApp(t, tc.args...)
			if code != 2 || out != "" || !strings.Contains(errOut, tc.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q; want 2 and %q", code, out, errOut, tc.want)
			}
		})
	}
	for _, args := range [][]string{{"--help"}, {"lint", "--help"}} {
		if code, _, errOut := runApp(t, args...); code != 0 || !strings.Contains(errOut, "gpuworks app lint DIR") {
			t.Fatalf("%v: exit %d, stderr %q", args, code, errOut)
		}
	}
}

// Run dispatches `app` and passes its exit code through.
func TestRunDispatchesApp(t *testing.T) {
	var stderr bytes.Buffer
	if code := Run(discardLog(), []string{"app", "lint", t.TempDir()}, &stderr, Options{}); code != 2 {
		t.Fatalf("exit %d, want 2 (%s)", code, stderr.String())
	}
	stderr.Reset()
	Run(discardLog(), nil, &stderr, Options{})
	if !strings.Contains(stderr.String(), "gpuworks app lint DIR") {
		t.Fatalf("the usage does not list app lint:\n%s", stderr.String())
	}
}
